# ModelVault

Pick AI model files on Hugging Face and Civitai in a web UI; archive exactly those as plain,
verified files.

- Go backend in `internal/`, SvelteKit 3 (adapter-static) UI in `web/`, embedded into one binary.
  SvelteKit 3 has no `svelte.config.js` (options go to `sveltekit({...})` in `vite.config.js`)
  and no `$lib` (imports use `#lib/...`, mapped in `web/package.json`).
- Nothing is downloaded that the user did not pick, no stored blob is ever deleted by the app
  (dropping a file removes its library name; removing an item clears only its partial files),
  and updates are only offered. Bytes whose hash does not match the published one never enter
  `store/`.
- Layout under the root: `store/<first two hex>/<sha256>` (bare hash, read-only, nothing else
  there), `library/` (hardlinks with upstream names plus a `SHA256SUMS` per pick, rebuildable),
  `.partial/`, `catalog.json`.
- The archive explains itself without the database: `catalog.json` maps every stored hash to its
  model, repo, revision and path. The database schema is relational (model, family, repo,
  revision, file, component, blob, pick, download); keep it that way, no god table.
- Comments say why, in one or two lines. The story goes in the commit message.
- No em-dashes. Commits: subject plus body, no AI attribution trailer.
- The store speaks one SQL to SQLite and PostgreSQL: `?` placeholders (rewritten to `$n`),
  `ON CONFLICT` instead of `INSERT OR ...`, `TRUE`/`FALSE` for flags, `CAST(... AS BIGINT)` around
  `SUM` and around integer literals a parameter is compared with, times as RFC 3339 text, and no
  `ORDER BY` on text the caller depends on (collations differ; sort in Go). Run `make test-pg`
  as well as `make test` for any change under `internal/store`.
