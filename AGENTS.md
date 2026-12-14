# ModelVault

Pick AI model files on Hugging Face and Civitai in a web UI; archive exactly those as plain,
verified files.

- Go backend in `internal/`, SvelteKit 3 (adapter-static) UI in `web/`, embedded into one binary.
  SvelteKit 3 has no `svelte.config.js` (options go to `sveltekit({...})` in `vite.config.js`)
  and no `$lib` (imports use `#lib/...`, mapped in `web/package.json`).
- Nothing is downloaded that the user did not pick, no finished file is ever deleted (removing
  an item clears only its partial files), and updates are only offered. A file whose upstream hash does not match is never given its final name.
- The archive explains itself without the database: `MANIFEST.json` in every item directory.
- Comments say why, in one or two lines. The story goes in the commit message.
- No em-dashes. Commits: subject plus body, no AI attribution trailer.
