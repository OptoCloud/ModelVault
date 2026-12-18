// ModelVault: pick AI model files on Hugging Face and Civitai in a web UI, and archive exactly
// those, verified, as plain files.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/OptoCloud/ModelVault/internal/api"
	"github.com/OptoCloud/ModelVault/internal/civitai"
	"github.com/OptoCloud/ModelVault/internal/config"
	"github.com/OptoCloud/ModelVault/internal/fetch"
	"github.com/OptoCloud/ModelVault/internal/hf"
	"github.com/OptoCloud/ModelVault/internal/migrate"
	"github.com/OptoCloud/ModelVault/internal/store"
	"github.com/OptoCloud/ModelVault/web"
)

var version = "dev"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "version":
		os.Stdout.WriteString(version + "\n")
		return
	case "", "serve":
		err = serve(log)
	case "migrate":
		err = migrateCmd(log)
	case "relink":
		err = relinkCmd(log)
	case "migrate-db":
		err = migrateDBCmd(log, os.Args[2:])
	default:
		err = errors.New("usage: modelvault [serve|migrate|migrate-db FROM TO|relink|version]")
	}
	if err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

type app struct {
	cfg    *config.Config
	store  *store.Store
	worker *fetch.Worker
	srv    *api.Server
}

func setup(log *slog.Logger, open func(string) (*store.Store, error)) (*app, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(cfg.Root); err != nil || !st.IsDir() {
		return nil, errors.New("archive root " + cfg.Root + " is not a directory (is the mount there?)")
	}
	st, err := open(cfg.DB)
	if err != nil {
		return nil, err
	}

	// No overall timeout: a 50 GB file takes hours. Stalls are caught by the worker's watchdog.
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   20 * time.Second,
		ResponseHeaderTimeout: 90 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   4,
	}
	client := &http.Client{Transport: &uaTransport{next: transport, ua: "ModelVault/" + version}}

	hfc := &hf.Client{Endpoint: cfg.HFEndpoint, Token: cfg.HFToken, HTTP: client}
	cvc := &civitai.Client{Endpoint: cfg.CivitaiAPI, Token: cfg.CivitaiToken, HTTP: client}
	worker := fetch.NewWorker(&fetch.Worker{
		Store: st, Root: cfg.Root, Torrents: cfg.Torrents, Witnesses: cfg.Witnesses, HF: hfc, Civitai: cvc, HTTP: client, Log: log,
		Space: fetch.Space{Root: cfg.Root, PoolBytes: cfg.PoolBytes, MaxFill: cfg.MaxFill},
	})
	srv := &api.Server{Cfg: cfg, Store: st, Worker: worker, HF: hfc, Civitai: cvc, UI: web.FS(), Log: log, Version: version}
	return &app{cfg, st, worker, srv}, nil
}

func serve(log *slog.Logger) error {
	a, err := setup(log, store.Open)
	if err != nil {
		return err
	}
	defer a.store.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	done := make(chan struct{})
	if a.cfg.Torrents {
		go a.srv.Seeds.Run(ctx)
	}
	go func() { a.worker.Run(ctx); close(done) }()
	go func() {
		a.worker.Export(ctx)
		if err := a.worker.SyncSums(ctx); err != nil {
			log.Warn("SHA256SUMS", "err", err)
		}
	}()

	hs := &http.Server{Addr: a.cfg.Addr, Handler: a.srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	log.Info("listening", "addr", a.cfg.Addr, "root", a.cfg.Root, "db", store.Redact(a.cfg.DB), "version", version,
		"max_fill", a.cfg.MaxFill, "no_auth", a.cfg.NoAuth)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-done
	return nil
}

// migrateCmd moves a 0.3 archive to the hash store. Run it with the service stopped.
func migrateCmd(log *slog.Logger) error {
	legacy := false
	a, err := setup(log, func(p string) (*store.Store, error) {
		st, l, err := store.OpenAny(p)
		legacy = l
		return st, err
	})
	if err != nil {
		return err
	}
	defer a.store.Close()
	if !legacy {
		log.Info("nothing to migrate: the catalog is already 0.4")
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	rep, err := migrate.Run(ctx, a.store, a.worker, a.srv.DescribeLegacy, log)
	log.Info("migrate", "items", rep.Items, "moved", rep.Moved, "moved_gib", rep.Bytes>>30,
		"already_stored", rep.Already, "missing", rep.Missing, "partials", rep.Partials)
	return err
}

// migrateDBCmd copies the database to another one, SQLite or Postgres either way, and compares
// them. Run it with the service stopped; the source is only read.
func migrateDBCmd(log *slog.Logger, args []string) error {
	if len(args) != 2 {
		return errors.New("usage: modelvault migrate-db FROM TO (each a SQLite path or a postgres:// URL; TO must be empty)")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	counts, err := store.Copy(ctx, args[0], args[1])
	if err != nil {
		return err
	}
	bad := 0
	for _, c := range counts {
		log.Info("table", "name", c.Table, "from", c.From, "to", c.To, "same", c.Same)
		if !c.Same {
			bad++
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d tables differ after the copy; do not switch over", bad)
	}
	log.Info("migrate-db done: every table matches", "from", store.Redact(args[0]), "to", store.Redact(args[1]))
	return nil
}

// relinkCmd rebuilds library/ from the catalog.
func relinkCmd(log *slog.Logger) error {
	a, err := setup(log, store.Open)
	if err != nil {
		return err
	}
	defer a.store.Close()
	n, err := a.worker.Relink(context.Background())
	log.Info("relink", "links", n)
	return err
}

type uaTransport struct {
	next http.RoundTripper
	ua   string
}

func (t *uaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", t.ua)
	return t.next.RoundTrip(r)
}
