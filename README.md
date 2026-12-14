# ModelVault

A self-hosted web app for archiving AI model files you choose: search Hugging Face (models and
datasets) and Civitai, pick what to download, and ModelVault fetches it as plain files you can
point llama.cpp, ComfyUI or anything else at directly.

- **One choice.** A model page offers its sizes in plain words (Balanced, High quality, ...) with
  the usual one that runs on your budget already picked: Q4_K_M for GGUF, the single-file
  checkpoint for diffusers repos, safetensors without duplicate formats otherwise. Single files,
  the folder, updates and the revision sit under Advanced.

- **Verified.** Every file is checked against the SHA-256 (or git blob id) its source publishes
  before it takes its final name. A **Verify** button re-reads the archive later.
- **Self-describing.** Each item directory gets a `MANIFEST.json`: source, pinned revision, every
  file's hash and URL. The archive is readable without the app.
- **Pinned.** Hugging Face picks are fetched at a resolved commit, stored as
  `<kind>/hf/<owner>/<name>@<commit>/`; Civitai picks per model version.
- **Resumable.** Interrupted downloads continue from their `.part` file; stalls are retried.
- **Realistic to run.** A memory budget (default 96 GiB) flags picks whose weights will not fit;
  mixture-of-experts models that fit with experts in system RAM are marked separately. Over-budget
  picks need an explicit override.
- **One entry per pick.** The same repo at the same revision is one item: **Edit files** changes
  its pick (downloaded files stay), and cancelled items can be removed, which clears their
  partial files. Finished downloads are only ever removed by hand.
- **Space guard.** Refuses downloads that would take the pool past a fill limit (default 70%).
- **Follow.** Followed items are checked upstream every 6 h. A newer revision is offered, never
  fetched or deleted on its own.

## Running

One static binary, the UI embedded. Configuration is environment only:

| Variable | Default | |
|---|---|---|
| `MODELVAULT_ADDR` | `:8080` | listen address |
| `MODELVAULT_ROOT` | `/srv/ai` | archive root |
| `MODELVAULT_DB` | `/var/lib/modelvault/modelvault.db` | SQLite: queue and library |
| `MODELVAULT_HF_TOKEN_FILE` | | file holding a Hugging Face token (read-only is enough) |
| `MODELVAULT_CIVITAI_TOKEN_FILE` | | file holding a Civitai API key |
| `MODELVAULT_POOL_BYTES` | filesystem size | usable size of the pool under the root (ZFS datasets report only their own size) |
| `MODELVAULT_MAX_FILL` | `0.70` | refuse downloads past this pool fill |
| `MODELVAULT_MEMORY_BUDGET_GB` | `96` | "realistic to run" ceiling |
| `MODELVAULT_TRUSTED_PROXIES` | | addresses or CIDRs whose user header is believed |
| `MODELVAULT_USER_HEADER` | `X-authentik-username` | header set by the SSO proxy |
| `MODELVAULT_INSECURE_NO_AUTH` | | `1` for local development only |

ModelVault has no login of its own: put it behind a forward-auth proxy (authentik, Authelia,
oauth2-proxy) and list only that proxy in `MODELVAULT_TRUSTED_PROXIES`. Requests from anywhere
else are refused.

## Building

Go 1.27, Node 22.17+ and pnpm:

```sh
make test build VERSION=v0.1.0   # dist/modelvault-linux-amd64
```

For UI work, run the binary with `MODELVAULT_INSECURE_NO_AUTH=1` and `cd web && pnpm vite dev`;
the dev server proxies `/api` to `127.0.0.1:8080`.

## License

GPL-3.0-only. See [LICENSE](LICENSE).
