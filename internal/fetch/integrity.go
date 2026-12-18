package fetch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"golang.org/x/time/rate"
)

type Policy struct {
	DownloadMiB int `json:"download_mib"`
	ScanDays    int `json:"scan_days"`
}
type Scan struct {
	Policy
	Running  bool   `json:"running"`
	Done     int    `json:"done"`
	Total    int    `json:"total"`
	Bad      int    `json:"bad"`
	Error    string `json:"error,omitempty"`
	Finished string `json:"finished,omitempty"`
}
type scanReader struct {
	ctx context.Context
	r   io.Reader
}

func (r scanReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}
func (w *Worker) ScanState() Scan { w.scanMu.Lock(); defer w.scanMu.Unlock(); return w.scan }
func (w *Worker) loadPolicy() {
	ctx := context.Background()
	raw, _ := w.Store.Setting(ctx, "policy")
	var p Policy
	if json.Unmarshal([]byte(raw), &p) == nil {
		w.apply(p)
	}
	w.scan.Finished, _ = w.Store.Setting(ctx, "last_scan")
}
func (w *Worker) apply(p Policy) {
	limit := rate.Inf
	if p.DownloadMiB > 0 {
		limit = rate.Limit(p.DownloadMiB) * (1 << 20)
	}
	w.limiter.SetLimit(limit)
	w.scan.Policy = p
}
func (w *Worker) Configure(ctx context.Context, p Policy) error {
	if p.DownloadMiB < 0 || p.DownloadMiB > 10000 || p.ScanDays < 0 || p.ScanDays > 365 {
		return errors.New("choose 0 to 10000 MiB/s and 0 to 365 days")
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	w.scanMu.Lock()
	defer w.scanMu.Unlock()
	if err = w.Store.SetSetting(ctx, "policy", string(b)); err != nil {
		return err
	}
	w.apply(p)
	return nil
}
func (w *Worker) RequestScan() bool {
	w.scanMu.Lock()
	defer w.scanMu.Unlock()
	if w.scan.Running {
		return false
	}
	w.scan.Running = true
	w.scanNow <- struct{}{}
	return true
}
func (w *Worker) scanLoop(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for ctx.Err() == nil {
		s := w.ScanState()
		last, _ := time.Parse(time.RFC3339, s.Finished)
		if s.ScanDays > 0 && time.Since(last) >= time.Duration(s.ScanDays)*24*time.Hour {
			w.RequestScan()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-w.scanNow:
			err := w.scanAll(ctx)
			w.scanMu.Lock()
			w.scan.Running = false
			if err != nil {
				w.scan.Error = err.Error()
			}
			w.scanMu.Unlock()
			if err != nil {
				select {
				case <-tick.C:
				case <-ctx.Done():
					return
				}
			}
		}
	}
}
func (w *Worker) scanAll(ctx context.Context) error {
	blobs, err := w.Store.Blobs(ctx)
	if err != nil {
		return err
	}
	w.scanMu.Lock()
	w.scan = Scan{Policy: w.scan.Policy, Finished: w.scan.Finished, Running: true, Total: len(blobs)}
	w.scanMu.Unlock()
	for _, b := range blobs {
		ok := w.checkBlob(ctx, b.SHA256)
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := w.Store.AddCheck(ctx, b.SHA256, ok); err != nil {
			return err
		}
		w.scanMu.Lock()
		w.scan.Done++
		if !ok {
			w.scan.Bad++
		}
		w.scanMu.Unlock()
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if err := w.Store.SetSetting(ctx, "last_scan", now); err != nil {
		return err
	}
	w.scanMu.Lock()
	w.scan.Finished = now
	w.scanMu.Unlock()
	return nil
}
