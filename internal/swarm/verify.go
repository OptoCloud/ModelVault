package swarm

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// A failed transfer is evidence only. Never use it as a resumable HTTP partial.
func Verify(ctx context.Context, file, root, expected, source, witness string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(h, &ctxReader{ctx, f})
	f.Close()
	if err != nil {
		return err
	}
	got := fmt.Sprintf("%x", h.Sum(nil))
	if got == expected {
		return nil
	}
	dir := filepath.Join(root, "quarantine")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err = os.Rename(file, filepath.Join(dir, got)); err != nil {
		return err
	}
	return &Mismatch{got, expected, source, witness}
}

type Mismatch struct{ Actual, Expected, Transport, Witness string }

func (m *Mismatch) Error() string {
	return fmt.Sprintf("quarantined %s from %s (witness %s), expected %s", m.Actual, m.Transport, m.Witness, m.Expected)
}
