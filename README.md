# ModelVault

A self-hosted web app for archiving AI model files you choose: search Hugging Face (models and
datasets) and Civitai, pick what to download, and ModelVault fetches it as plain files you can
point llama.cpp, ComfyUI or anything else at directly, with a catalog of what each file is.

- **One choice.** A model page offers its sizes in plain words (Balanced, High quality, ...) with
  the usual one that runs on your main machine already picked: Q4_K_M for GGUF, the single-file
  checkpoint for diffusers repos, safetensors without duplicate formats otherwise. Single files,
  the folder, updates and the revision sit under Advanced.

- **Verified.** Every file is checked against the SHA-256 (or git blob id) its source publishes
  before it enters the store. A **Verify** button re-reads the archive later.
- **Stored once, by hash.** The bytes live in `store/ab/abcdef…`, named by their SHA-256 with no
  extension, read-only. The same file in two repos is fetched and stored once.
- **Normal names too.** `library/<kind>/hf/<owner>/<name>@<commit>/` holds hardlinks with the
  upstream names, for loaders, and a `SHA256SUMS` for `sha256sum -c` without the app; it takes no
  extra space and ### Optional delivery and sharing

**Mirror.** Set `HF_ENDPOINT=https://your-host/mirror` on a client authenticated by the same
proxy as the UI. This read-only subset serves model and dataset metadata, recursive file lists
and resolve URLs with HEAD and range support. Only completed local picks are visible. Pin the
full commit for reproducibility. Here `main` means the newest completed pick by ID. A missing
file returns 404 without fetching anything. The mirror shares the library’s access boundary,
including gated files. Keep it behind the gate.

**Downloading.** For a new public Hub pick, choose OpenFace, paste a magnet or select a
`.torrent` up to 3 MB. Peers can see the server IP. The torrent must contain the exact paths
and sizes. Shared v1 boundary pieces are refused. Git-only files use the Hub. The embedded
client uses DHT and ignores trackers, external URLs and explicit peers in supplied descriptors.
OpenFace additionally uses its pinned web seed. Configuring witness keys requires a matching
signature. The Hub SHA-256 remains mandatory regardless of signatures. A mismatch goes to
`quarantine/<actual SHA-256>` and the file error records the expected hash and witness.
Review the error and use **Retry via Hub** to switch the remaining files to direct downloads.
There is no override for a mismatched hash. Interrupted torrents restart the current file.
The library JSON and catalog record the delivery method for new files.

**Publishing.** Expand a completed public Hub pick and choose **Share** on a verified SHA-256
file. Review the licence and TRACE coverage for the item and its base model. Coverage is
user-supplied. Enter missing licences manually. Save a hybrid torrent locally or explicitly start
a public seed. Saving metadata alone never starts seeding. No external catalog upload occurs.
The server reads the blob in place, uses port 52731 TCP/UDP for seeds and allows five seeds.
The aggregate upload cap is 20 MB/s except from 01:00 to 07:00 server time. Seeding ends at
ratio 3, after 30 days, on manual stop or at shutdown. The queue shows active seeds.

### Archive maintenance

`modelvault relink` rebuilds it.
- **Catalogued.** A relational catalog (SQLite, or PostgreSQL) records each file's model, family, relation to the
  original (quantized, finetune, ...), parameters, quantization and add-on kind (vision adapter,
  draft head, ...); wrong guesses can be corrected in the UI. `catalog.json` at the root mirrors
  it, so the archive explains itself without the app.
- **Pinned.** Hugging Face picks are fetched at a resolved commit; Civitai picks per model version.
- **Parallel queues.** Hugging Face and Civitai each run one pick at a time, oldest first.
  They share disk reservations and reuse verified blobs across sources.
- **Resumable.** Interrupted HTTP downloads continue from `.partial/<sha256>.part`; stalls are retried.
- **Realistic to run.** Each pick is judged on each of your machines (graphics memory and system
  RAM, set under Machines): fits, runs with mixture-of-experts experts in RAM, spills to the CPU,
  or won't run, with the margin shown when it is close. What runs nowhere needs an explicit
  "archive only"; full-precision originals that run quickly nowhere get it ticked by default.
- **Tidy.** Items queued by older versions can be brought in line with today's pick rules after a
  preview: extra weight copies and small files for other quants dropped, add-ons the repo offers
  and the pick lacks added, archive only for originals that run nowhere quickly and for
  derivative full weights whose GGUF is held. Any proposal can be dismissed for good; finished
  files are never dropped.
- **Grouped by model.** The queue can group every form of one model (instruct, QAT, FP8, GGUF,
  derivatives and their quants) under the model's name, following each repo's lineage.
- **One entry per pick.** The same repo at the same revision is one item: **Edit files** changes
  its pick, and cancelled items can be removed, which clears their partial files. Dropping a
  finished file removes its library name; its bytes stay in the store.
- **Space guard.** Refuses downloads that would take the pool past a fill limit (default 70%).
- **Follow.** Followed items are checked upstream every 6 h. A newer revision is offered, never
  fetched or deleted on its own.

## Running

One static binary, the UI embedded. Configuration is environment only:

| Variable | Default | |
|---|---|---|
| `MODELVAULT_MIRROR` | off | set to `1` for authenticated Hub reads under `/mirror` |
| `MODELVAULT_TORRENTS` | off | set to `1` to offer public torrent downloads and sharing |
| `MODELVAULT_WITNESSES` | empty | space-separated trusted Ed25519 public keys in hex for OpenFace |
| `MODELVAULT_BLOCK_TRACE` | off | set to `1` to block sharing items marked TRACE-covered |
| `MODELVAULT_ADDR` | `:8080` | listen address |
| `MODELVAULT_ROOT` | `/srv/ai` | archive root |
| `MODELVAULT_DB` | `/var/lib/modelvault/modelvault.db` | queue and catalog: a file path is SQLite, a `postgres://` URL is PostgreSQL |
| `MODELVAULT_HF_TOKEN_FILE` | | file holding a Hugging Face token (read-only is enough) |
| `MODELVAULT_CIVITAI_TOKEN_FILE` | | file holding a Civitai API key |
| `MODELVAULT_POOL_BYTES` | filesystem size | usable size of the pool under the root (ZFS datasets report only their own size) |
| `MODELVAULT_MAX_FILL` | `0.70` | refuse downloads past this pool fill |
| `MODELVAULT_TRUSTED_PROXIES` | | addresses or CIDRs whose user header is believed |
| `MODELVAULT_USER_HEADER` | `X-authentik-username` | header set by the SSO proxy |
| `MODELVAULT_INSECURE_NO_AUTH` | | `1` for local development only |

`modelvault relink` rebuilds `library/` from the catalog. `modelvault migrate` moves a 0.3
archive (files under their names, `MANIFEST.json` per item) to the hash store; stop the service
first. It renames, so the store must be on the same filesystem as the old tree.

**PostgreSQL.** Set `MODELVAULT_DB=postgres://user@host/db?sslmode=require` and keep the password
out of the URL: put it in a [password file](https://www.postgresql.org/docs/current/libpq-pgpass.html)
named by `PGPASSFILE`. The role needs only to own its database (the schema makes one collation
and its tables). `modelvault migrate-db FROM TO` copies a database to another, SQLite or
PostgreSQL either way, into an empty target only, then compares every table; stop the service
first. The source is only read, so moving back is the same command reversed.

ModelVault has no login of its own: put it behind a forward-auth proxy (authentik, Authelia,
oauth2-proxy) and list only that proxy in `MODELVAULT_TRUSTED_PROXIES`. Requests from anywhere
else are refused.

## Building

Go 1.27.4 or newer, Node 22.17+ and pnpm:

```sh
make test build VERSION=v0.1.0   # dist/modelvault-linux-amd64
make test-pg                     # the same tests on a throwaway PostgreSQL (needs its server binaries)
```

For UI work, run the binary with `MODELVAULT_INSECURE_NO_AUTH=1` and `cd web && pnpm vite dev`;
the dev server proxies `/api` to `127.0.0.1:8080`.

## License

GPL-3.0-only. See [LICENSE](LICENSE).
