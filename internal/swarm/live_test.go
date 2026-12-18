package swarm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/OptoCloud/ModelVault/internal/store"
	"golang.org/x/time/rate"
)

func TestPublicSeed(t *testing.T) {
	if os.Getenv("MODELVAULT_TEST_PUBLIC_SEED") != "1" {
		t.Skip("public DHT test disabled")
	}
	data := bytes.Repeat([]byte("ModelVault public test fixture\n"), 4096)
	f, err := os.CreateTemp(t.TempDir(), "seed")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = f.Write(data); err != nil {
		t.Fatal(err)
	}
	mi, err := Publish(t.Context(), f, "fixture.txt", fmt.Sprintf("%x", sha256.Sum256(data)), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var seeds Seeds
	if err = seeds.Start(mi, f); err != nil {
		t.Fatal(err)
	}
	id := mi.HashInfoBytes().HexString()
	defer seeds.Stop(id)
	if !seeds.active[id].t.Complete().Bool() || len(seeds.client.DhtServers()) == 0 {
		t.Fatal("seed unavailable")
	}
	time.Sleep(15 * time.Second)
	for _, d := range seeds.client.DhtServers() {
		t.Logf("DHT %+v", d.Stats())
	}
}
func TestLiveOpenFace(t *testing.T) {
	mode := os.Getenv("MODELVAULT_TEST_OPENFACE")
	if mode != "metadata" && mode != "LICENSE" {
		t.Skip("live catalog test disabled")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	p := &store.Pick{Source: "hf", RepoType: "model", Repo: "Qwen/Qwen3-0.6B", Revision: "c1899de289a04d12100db370d81485cdf75e47ca"}
	f := store.PickFile{Path: "LICENSE", Size: 11343, SHA256: "832dd9e00a68dd83b3c3fb9f5588dad7dcf337a0db50f7d9483f310cd292e92e"}
	if mode == "metadata" {
		if _, _, err := lookup(ctx, p, f, nil); err != nil {
			t.Fatal(err)
		}
		return
	}
	root := t.TempDir()
	if err := Download(ctx, "openface", p, f, nil, root, filepath.Join(root, "LICENSE"), func(int64) {}, rate.NewLimiter(rate.Inf, 256<<10)); err != nil {
		t.Fatal(err)
	}
}
