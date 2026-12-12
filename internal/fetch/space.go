package fetch

import (
	"fmt"
	"syscall"
)

// Space is the pool the archive sits on, as statfs sees it from inside the container. On ZFS a
// dataset without a quota reports the pool's free space as its own, but its own size as total,
// so the pool's usable size comes from configuration.
type Space struct {
	Root      string
	PoolBytes int64
	MaxFill   float64
}

type Usage struct {
	Total   int64   `json:"total"`
	Avail   int64   `json:"avail"`
	Fill    float64 `json:"fill"`
	MaxFill float64 `json:"max_fill"`
	// Room is how much more may be written before the pool passes MaxFill.
	Room int64 `json:"room"`
}

func (s Space) Usage() (Usage, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.Root, &st); err != nil {
		return Usage{}, fmt.Errorf("statfs %s: %w", s.Root, err)
	}
	avail := int64(st.Bavail) * int64(st.Bsize)
	total := s.PoolBytes
	if total <= 0 {
		total = int64(st.Blocks) * int64(st.Bsize)
	}
	u := Usage{Total: total, Avail: avail, MaxFill: s.MaxFill}
	if total > 0 {
		u.Fill = float64(total-avail) / float64(total)
		// written so far = total-avail; allowed = MaxFill*total
		u.Room = max(int64(s.MaxFill*float64(total))-(total-avail), 0)
	}
	return u, nil
}

// Allow reports whether need more bytes keep the pool under MaxFill.
func (s Space) Allow(need int64) (bool, Usage, error) {
	u, err := s.Usage()
	if err != nil {
		return false, u, err
	}
	return need <= u.Room, u, nil
}
