package swarm

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"golang.org/x/time/rate"
)

// Build from the verified descriptor so the published name never exposes a local path.
func Publish(ctx context.Context, f *os.File, name, hash string, size int64) (*metainfo.MetaInfo, error) {
	if size <= 0 {
		return nil, errors.New("empty file")
	}
	info := metainfo.Info{Name: name, Length: size, PieceLength: 4 << 20}
	if strings.Contains(name, "/") {
		info.Name = "ModelVault"
		info.Length = 0
		info.Files = []metainfo.FileInfo{{Length: size, Path: strings.Split(name, "/")}}
	}
	h := sha256.New()
	layers, err := info.GenerateHybrid(func(metainfo.FileInfo) (io.ReadCloser, error) {
		return io.NopCloser(io.TeeReader(&ctxReader{ctx, io.NewSectionReader(f, 0, size)}, h)), nil
	})
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != hash {
		return nil, errors.New("stored file failed verification")
	}
	raw, err := bencode.Marshal(&info)
	return &metainfo.MetaInfo{InfoBytes: raw, PieceLayers: layers}, err
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *ctxReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

type Seed struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Uploaded int64     `json:"uploaded"`
	Started  time.Time `json:"started"`
}
type activeSeed struct {
	Seed
	t *torrent.Torrent
	f *os.File
}
type Seeds struct {
	mu      sync.Mutex
	client  *torrent.Client
	limiter *rate.Limiter
	active  map[string]*activeSeed
}

func limit(now time.Time) rate.Limit {
	if now.Hour() >= 1 && now.Hour() < 7 {
		return rate.Inf
	}
	return 20_000_000
}

func (s *Seeds) Start(mi *metainfo.MetaInfo, f *os.File) error {
	cfg := config()
	cfg.ListenPort = 52731
	return s.start(mi, f, cfg)
}
func (s *Seeds) start(mi *metainfo.MetaInfo, f *os.File, cfg *torrent.ClientConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.active) >= 5 {
		return errors.New("five seeds already active")
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		return err
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return err
	}
	id := spec.InfoHash.HexString()
	if s.active[id] != nil {
		return errors.New("already seeding")
	}
	if s.client == nil {
		cfg.Seed = true
		cfg.NoUpload = false

		s.limiter = rate.NewLimiter(limit(time.Now()), 1<<20)
		cfg.UploadRateLimiter = s.limiter
		s.client, err = torrent.NewClient(cfg)
		if err != nil {
			return err
		}
		s.active = make(map[string]*activeSeed)
	}
	spec.DisallowDataDownload = true
	spec.Storage = &selected{file: f, size: info.TotalLength(), seed: true}
	t, fresh, err := s.client.AddTorrentSpec(spec)
	if err != nil {
		return err
	}
	if !fresh {
		return errors.New("duplicate torrent")
	}
	s.active[id] = &activeSeed{Seed: Seed{ID: id, Name: info.UpvertedFiles()[0].DisplayPath(&info), Started: time.Now(), Size: info.TotalLength()}, t: t, f: f}
	return nil
}
func (s *Seeds) List() []Seed {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Seed{}
	for _, a := range s.active {
		out = append(out, a.Seed)
	}
	return out
}
func (s *Seeds) stop(id string) {
	if a := s.active[id]; a != nil {
		a.t.Drop()
		a.f.Close()
		delete(s.active, id)
	}
	if len(s.active) == 0 && s.client != nil {
		s.client.Close()
		s.client = nil
	}
}
func (s *Seeds) Stop(id string) { s.mu.Lock(); defer s.mu.Unlock(); s.stop(id) }
func (s *Seeds) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			for id := range s.active {
				s.stop(id)
			}
			s.mu.Unlock()
			return
		case now := <-tick.C:
			s.mu.Lock()
			if s.client != nil {
				s.limiter.SetLimit(limit(now))
			}
			for id, a := range s.active {
				stats := a.t.Stats()
				a.Uploaded = stats.BytesWrittenData.Int64()
				if a.Uploaded >= 3*a.Size || now.Sub(a.Started) >= 30*24*time.Hour {
					s.stop(id)
				}
			}
			s.mu.Unlock()
		}
	}
}
