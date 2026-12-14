// Package migrate moves a ModelVault 0.3 archive to the hash store: finished files are renamed
// into store/ab/<sha256> (same filesystem, no copying), get their names back as hardlinks in
// library/, partial downloads move to .partial/ under the hash they should have, and the old
// items become picks in the new catalog. It runs with the service stopped, and can be run
// again after an interruption.
package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/OptoCloud/ModelVault/internal/catalog"
	"github.com/OptoCloud/ModelVault/internal/fetch"
	"github.com/OptoCloud/ModelVault/internal/safepath"
	"github.com/OptoCloud/ModelVault/internal/store"
)

// Resolver describes a revision fresh from upstream; nil, or an error, falls back to what the
// old item recorded.
type Resolver func(ctx context.Context, it store.LegacyItem) (store.RevisionInput, error)

type Report struct {
	Items    int
	Moved    int   // files renamed into the store
	Already  int   // bytes that were in the store already (a duplicate)
	Missing  int   // finished in 0.3 but not on disk: fetched again
	Partials int   // .part files carried over
	Bytes    int64 // bytes moved
}

func Run(ctx context.Context, st *store.Store, w *fetch.Worker, resolve Resolver, log *slog.Logger) (Report, error) {
	var rep Report
	items, err := st.LegacyItems(ctx)
	if err != nil {
		return rep, err
	}
	for _, d := range []string{w.StoreDir(), w.LibraryDir(), w.PartialDir()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return rep, err
		}
	}
	if !fetch.SameDevice(w.Root, w.StoreDir()) {
		return rep, errors.New("store/ is not on the archive's filesystem; hardlinks would fail")
	}
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		log := log.With("item", it.ID, "repo", it.Repo)
		in, err := resolveOrRecorded(ctx, it, resolve)
		if err != nil {
			log.Warn("using what 0.3 recorded", "why", err)
		}
		revID, err := st.SaveRevision(ctx, in)
		if err != nil {
			return rep, fmt.Errorf("item %d: %w", it.ID, err)
		}
		oldDir, err := legacyDir(w.Root, it.Dest)
		if err != nil {
			return rep, fmt.Errorf("item %d: %w", it.ID, err)
		}
		done := map[string]string{}
		sizes := map[string]int64{}
		for _, f := range it.Files {
			sizes[f.Path] = f.Size
			old, err := safepath.Under(oldDir, f.Path)
			if err != nil {
				return rep, err
			}
			if f.Status == "done" && len(f.GotSHA256) == 64 {
				blob, err := w.BlobPath(f.GotSHA256)
				if err != nil {
					return rep, err
				}
				switch _, oerr := os.Stat(old); {
				case oerr == nil:
					if _, berr := os.Stat(blob); berr == nil {
						rep.Already++
					} else {
						rep.Moved++
						rep.Bytes += f.Size
					}
					if err := w.Put(old, f.GotSHA256); err != nil {
						return rep, fmt.Errorf("item %d %s: %w", it.ID, f.Path, err)
					}
					done[f.Path] = f.GotSHA256
				default:
					if _, berr := os.Stat(blob); berr == nil { // moved by an earlier, interrupted run
						done[f.Path] = f.GotSHA256
					} else {
						rep.Missing++
						log.Warn("finished file not on disk; it will be fetched again", "path", f.Path)
					}
				}
				continue
			}
			oldPart, err := safepath.Under(filepath.Join(oldDir, ".partial"), f.Path+".part")
			if err != nil {
				return rep, err
			}
			if _, err := os.Stat(oldPart); err == nil {
				np := w.PartPath(store.PickFile{SHA256: strings.ToLower(f.SHA256), GitOID: f.GitOID, URL: f.URL})
				if st2, err := os.Stat(np); err == nil {
					if st1, _ := os.Stat(oldPart); st1 != nil && st1.Size() <= st2.Size() {
						_ = os.Remove(oldPart)
						continue
					}
				}
				if err := os.Rename(oldPart, np); err != nil {
					return rep, err
				}
				rep.Partials++
			}
		}
		pid, err := st.ImportPick(ctx, revID, it, it.Dest, done, sizes)
		if err != nil {
			return rep, fmt.Errorf("item %d: %w", it.ID, err)
		}
		if it.Follow {
			p, err := st.GetPick(ctx, pid)
			if err == nil {
				err = st.SetFollow(ctx, p.RepoID, true, it.Ref)
			}
			if err == nil && it.LatestRevision != "" {
				err = st.SetLatest(ctx, p.RepoID, it.LatestRevision)
			}
			if err != nil {
				return rep, fmt.Errorf("item %d follow: %w", it.ID, err)
			}
		}
		// What is left of the old directory: the manifest (catalog.json replaces it) and empty dirs.
		_ = os.Remove(filepath.Join(oldDir, "MANIFEST.json"))
		pruneEmpty(oldDir, w.Root)
		rep.Items++
		log.Info("migrated", "files", len(it.Files), "done", len(done))
	}
	if err := st.RetireLegacy(ctx); err != nil {
		return rep, err
	}
	if _, err := w.Relink(ctx); err != nil {
		return rep, err
	}
	w.Export(ctx)
	return rep, nil
}

func legacyDir(root, dest string) (string, error) {
	rel, err := safepath.Rel(dest)
	if err != nil {
		return "", err
	}
	return safepath.Under(root, rel)
}

// pruneEmpty removes dir and its empty parents up to (not including) root, and any empty
// directories inside it, bottom up. Anything with a file left in it stays.
func pruneEmpty(dir, root string) {
	var dirs []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i])
	}
	for p := filepath.Dir(dir); p != root && strings.HasPrefix(p, root+string(filepath.Separator)); p = filepath.Dir(p) {
		if os.Remove(p) != nil {
			return
		}
	}
}

// resolveOrRecorded prefers a fresh description from upstream (model card, parameter counts),
// and falls back to what 0.3 stored. The error only explains a fallback.
func resolveOrRecorded(ctx context.Context, it store.LegacyItem, resolve Resolver) (store.RevisionInput, error) {
	if resolve == nil {
		return Recorded(it), nil
	}
	in, err := resolve(ctx, it)
	if err != nil {
		return Recorded(it), err
	}
	if in.Ref != it.Revision {
		return Recorded(it), fmt.Errorf("upstream described %s, not the pinned %s", in.Ref, it.Revision)
	}
	// Upstream's file list is the whole revision; keep every file 0.3 knew too.
	have := map[string]bool{}
	for _, f := range in.Files {
		have[f.Path] = true
	}
	for _, f := range Recorded(it).Files {
		if !have[f.Path] {
			in.Files = append(in.Files, f)
		}
	}
	return in, nil
}

// Recorded rebuilds catalog input from what a 0.3 item stored: its files and its meta.
func Recorded(it store.LegacyItem) store.RevisionInput {
	var meta struct {
		MoE     bool            `json:"moe"`
		Tags    []string        `json:"tags"`
		Gated   any             `json:"gated"`
		Card    json.RawMessage `json:"card"`
		Page    string          `json:"page"`
		Creator *struct {
			Username string `json:"username"`
		} `json:"creator"`
		BaseModel string `json:"base_model"`
	}
	_ = json.Unmarshal(it.Meta, &meta)
	in := store.RevisionInput{Source: it.Source, ExtID: it.Repo, Title: it.Title, RepoType: it.RepoType,
		Tags: meta.Tags, Ref: it.Revision, Page: meta.Page, Gated: meta.Gated != nil && meta.Gated != false}
	if in.RepoType == "" {
		in.RepoType = "model"
	}
	switch it.Source {
	case "hf":
		in.Owner, _, _ = strings.Cut(it.Repo, "/")
		var c struct {
			BaseModel    any    `json:"base_model"`
			BaseRelation string `json:"base_model_relation"`
		}
		_ = json.Unmarshal(meta.Card, &c)
		var bases []string
		switch v := c.BaseModel.(type) {
		case string:
			bases = []string{v}
		case []any:
			for _, x := range v {
				if s, ok := x.(string); ok {
					bases = append(bases, s)
				}
			}
		}
		in.Guess = catalog.GuessModel(it.Repo, bases, c.BaseRelation, meta.Tags)
		in.Guess.MoE = in.Guess.MoE || meta.MoE
		in.RepoQuant = catalog.RepoQuant(it.Repo)
	case "civitai":
		in.Owner = "civitai"
		if meta.Creator != nil && meta.Creator.Username != "" {
			in.Owner = meta.Creator.Username
		}
		in.Guess = catalog.Guess{ModelOrg: in.Owner, ModelName: in.Owner + "/" + it.Title, Family: meta.BaseModel, Relation: "original"}
	}
	for _, f := range it.Files {
		in.Files = append(in.Files, store.RevFile{Path: f.Path, Size: f.Size, SHA256: f.SHA256, GitOID: f.GitOID, URL: f.URL})
	}
	return in
}
