// Package swarm maps a single selected torrent file onto one archive file descriptor.
package swarm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

type selected struct {
	file        *os.File
	start, size int64
	resume      int64
	seed        bool
	complete    sync.Map
}
type piece struct {
	owner          *selected
	offset, length int64
}

func (s *selected) OpenTorrent(context.Context, *metainfo.Info, metainfo.Hash) (storage.TorrentImpl, error) {
	return storage.TorrentImpl{Close: func() error { return nil }, Piece: func(p metainfo.Piece) storage.PieceImpl {
		return piece{s, p.Offset() - s.start, p.Length()}
	}}, nil
}
func (p piece) valid() bool {
	return p.offset >= 0 && p.length > 0 && p.offset <= p.owner.size-p.length
}
func (p piece) ReadAt(b []byte, off int64) (int, error) {
	if !p.valid() || off < 0 || off > p.length-int64(len(b)) {
		return 0, os.ErrInvalid
	}
	return p.owner.file.ReadAt(b, p.offset+off)
}
func (p piece) WriteAt(b []byte, off int64) (int, error) {
	if p.owner.seed || !p.valid() || off < 0 || off > p.length-int64(len(b)) {
		return 0, os.ErrPermission
	}
	return p.owner.file.WriteAt(b, p.offset+off)
}
func (p piece) Completion() storage.Completion {
	done, known := p.owner.complete.Load(p.offset)
	// Unknown forces a hash check, including sparse holes in interrupted files.
	check := p.valid() && p.offset+p.length <= p.owner.resume && !known && !p.owner.seed
	return storage.Completion{Ok: !check, Complete: p.valid() && (done == true || p.owner.seed)}
}
func (p piece) MarkComplete() error    { p.owner.complete.Store(p.offset, true); return nil }
func (p piece) MarkNotComplete() error { p.owner.complete.Store(p.offset, false); return nil }

func config() *torrent.ClientConfig {
	c := torrent.NewDefaultClientConfig()
	c.DefaultStorage = &selected{}
	c.NoUpload = true
	c.ListenPort = 0
	c.DisableTrackers = true
	c.EstablishedConnsPerTorrent = 32
	c.TotalHalfOpenConns = 16
	return c
}

func receive(ctx context.Context, c *torrent.Client, spec *torrent.TorrentSpec, path string, size int64, out *os.File, progress func(int64)) error {
	spec.DeferStorageOpen = true
	spec.DisallowDataUpload = true
	if size <= 0 {
		return errors.New("empty torrent selection")
	}
	stat, err := out.Stat()
	if err != nil {
		return err
	}
	if stat.Size() > size {
		if err = out.Truncate(size); err != nil {
			return err
		}
	}
	spec.DisableInitialPieceCheck = stat.Size() == 0
	t, fresh, err := c.AddTorrentSpec(spec)
	if err != nil {
		return err
	}
	if !fresh {
		return errors.New("torrent already active")
	}
	defer t.Drop()
	metadata := time.NewTimer(2 * time.Minute)
	defer metadata.Stop()
	select {
	case <-metadata.C:
		return errors.New("torrent metadata timed out")
	case <-ctx.Done():
		return ctx.Err()
	case <-t.GotInfo():
	}
	info := t.Info()
	var pick *torrent.File
	for _, f := range t.Files() {
		if f.DisplayPath() == path && f.Length() == size {
			if pick != nil {
				return errors.New("ambiguous torrent path")
			}
			pick = f
		}
	}
	if pick == nil || size <= 0 {
		return fmt.Errorf("missing exact torrent file %q (%d bytes)", path, size)
	}
	// A v1 piece shared with an unpicked file would fetch extra bytes.
	if pick.Offset()%info.PieceLength != 0 || (!info.HasV2() && size%info.PieceLength != 0 && pick.Offset()+size != info.TotalLength()) {
		return errors.New("torrent shares boundary pieces with unselected files")
	}
	if err = t.OpenStorage(ctx, &selected{file: out, start: pick.Offset(), size: size, resume: min(stat.Size(), size)}); err != nil {
		return err
	}
	pick.Download()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	lastProgress := time.Now()
	var previous int64
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		n := pick.BytesCompleted()
		if n > previous {
			lastProgress = time.Now()
			previous = n
		}
		if time.Since(lastProgress) > 5*time.Minute {
			return errors.New("torrent stalled for five minutes")
		}
		progress(n)
		if n == size {
			done := true
			for _, state := range pick.State() {
				if !state.Complete {
					done = false
					break
				}
			}
			if done {
				return out.Sync()
			}
		}
	}
}
