// ModelVault: pick AI model files on Hugging Face and Civitai in a web UI, and archive exactly
// those, verified, as plain files.
package main

import (
	"context"
	"errors"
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
	"github.com/OptoCloud/ModelVault/internal/store"
	"github.com/OptoCloud/ModelVault/web"
)

var version = "dev"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if len(os.Args) > 1 && os.Args[1] == "version" {
		os.Stdout.WriteString(version + "\n")
		return
	}
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if st, err := os.Stat(cfg.Root); err != nil || !st.IsDir() {
		return errors.New("archive root " + cfg.Root + " is not a directory (is the mount there?)")
	}
	st, err := store.Open(cfg.DB)
	if err != nil {
		return err
	}
	defer st.Close()

	// No overall timeout: a 50 GB file takes hours. Stalls are caught by the worker's watchdog.
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   20 * time.Second,
		ResponseHeaderTimeout: 90 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   4,
	}
	client := &http.Client{Transport: transport}
	ua := &uaTransport{next: transport, ua: "ModelVault/" + version}
	client.Transport = ua

	hfc := &hf.Client{Endpoint: cfg.HFEndpoint, Token: cfg.HFToken, HTTP: client}
	cvc := &civitai.Client{Endpoint: cfg.CivitaiAPI, Token: cfg.CivitaiToken, HTTP: client}
	worker := fetch.NewWorker(&fetch.Worker{
		Store: st, Root: cfg.Root, HF: hfc, Civitai: cvc, HTTP: client, Log: log,
		Space: fetch.Space{Root: cfg.Root, PoolBytes: cfg.PoolBytes, MaxFill: cfg.MaxFill},
	})
	srv := &api.Server{Cfg: cfg, Store: st, Worker: worker, HF: hfc, Civitai: cvc, UI: web.FS(), Log: log}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	done := make(chan struct{})
	go func() { worker.Run(ctx); close(done) }()

	hs := &http.Server{Addr: cfg.Addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	log.Info("listening", "addr", cfg.Addr, "root", cfg.Root, "version", version,
		"budget_gib", cfg.BudgetBytes>>30, "max_fill", cfg.MaxFill, "no_auth", cfg.NoAuth)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-done
	return nil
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
