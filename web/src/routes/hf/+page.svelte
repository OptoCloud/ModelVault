<script>
	import { onMount, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { get, post } from '#lib/api.js';
	import { bytes, verdictShort, verdictHelp } from '#lib/format.js';
	import { status, refreshStatus } from '#lib/status.svelte.js';
	import { verdicts, plainQuality, ggufVariants, addons, addonVariant, recommendVariant, smallFiles, standardWeights } from '#lib/pick.js';
	import FitBadge from '#lib/FitBadge.svelte';

	const type = page.url.searchParams.get('type') ?? 'model';
	const repo = page.url.searchParams.get('repo') ?? '';
	let ref = $state(page.url.searchParams.get('ref') ?? 'main');
	// ?item=N edits that queued item's files instead of adding a new one
	const editId = Number(page.url.searchParams.get('item')) || 0;
	let existing = $state(null); // an item for this repo and revision already in the list

	let data = $state(null);
	let error = $state('');
	let loading = $state(true);
	let picked = $state(new Set());
	// choice: a GGUF variant key, 'standard', 'all', or 'custom' once files are ticked by hand
	let choice = $state('');
	let addonOn = $state({}); // add-on key -> ticked
	let addonSel = $state({}); // add-on key -> chosen precision
	let filter = $state('');
	let kind = $state('other');
	let transport = $state('hub');
	let magnet = $state('');
	let torrents = $state();

	async function descriptor() {
		if (transport === 'hub') return '';
		if (transport === 'openface') return 'openface';
		if (transport === 'magnet') {
			if (!magnet.trim().startsWith('magnet:?')) throw new Error('Enter a magnet link.');
			return magnet.trim();
		}
		const file = torrents?.[0];
		if (!file || file.size > 3_000_000) throw new Error('Select a .torrent file up to 3 MB.');
		const data = new Uint8Array(await file.arrayBuffer());
		let raw = '';
		for (let i = 0; i < data.length; i += 8192) raw += String.fromCharCode(...data.subarray(i, i + 8192));
		return btoa(raw);
	}

	let follow = $state(true);
	let archiveOnly = $state(false);
	let fit = $state(null);
	let queuing = $state(false);
	let queueError = $state('');

	const files = $derived(data?.files ?? []);
	const params = $derived(data?.info?.gguf?.total ?? data?.info?.safetensors?.total ?? 0);
	const variants = $derived(ggufVariants(files, params));
	const extras = $derived(addons(files));
	const standard = $derived(standardWeights(files));
	const targets = $derived(status.data?.targets ?? []);
	const moe = $derived(data?.moe ?? false);
	const active = $derived(data?.active ?? 0);
	const addonPaths = (a) => addonVariant(a, addonSel[a.key]).paths;
	const extra = $derived(extras.filter((a) => addonOn[a.key]).reduce((t, a) => t + addonVariant(a, addonSel[a.key]).size, 0));
	const recommended = $derived(recommendVariant(variants, extra, moe, active, targets));
	const allSize = $derived(files.reduce((a, f) => a + f.size, 0));
	const standardSize = $derived(
		files.filter((f) => standard.includes(f.path) || (!f.weight && f.size < 50 * 1024 * 1024)).reduce((a, f) => a + f.size, 0)
	);

	async function load() {
		loading = true;
		error = '';
		try {
			data = await get('/api/hf/repo', { type, repo, ref });
			kind = data.suggested_kind;
			if (!status.data) await refreshStatus();
			addonOn = Object.fromEntries(extras.map((a) => [a.key, a.on]));
			addonSel = Object.fromEntries(extras.map((a) => [a.key, a.sel]));
			if (editId) {
				const it = await get(`/api/items/${editId}`);
				existing = it;
				kind = it.kind;
				follow = it.follow;
				archiveOnly = it.archive_only;
				picked = new Set(it.files.map((f) => f.path));
				for (const a of extras) {
					const v = a.variants.find((v) => v.paths.every((p) => picked.has(p)));
					addonOn[a.key] = !!v;
					if (v) addonSel[a.key] = v.label;
				}
				const v = variants.find((v) => v.paths.every((p) => picked.has(p)));
				choice = v ? v.key : 'custom';
				return;
			}
			const items = (await get('/api/items')) ?? [];
			existing = items.find((i) => i.source === 'hf' && i.repo === repo && i.revision === data.info.sha && i.status !== 'cancelled') ?? null;
			if (type === 'dataset' || (!variants.length && !standard.length)) choose('all');
			else if (variants.length) choose(recommended.key);
			else choose('standard');
			// A lab's or original's full weights that run quickly nowhere are kept to have them.
			const owner = repo.split('/')[0].toLowerCase();
			const isOriginal = (status.data?.labs ?? []).some((l) => l.toLowerCase() === owner) || data.guess?.relation === 'original';
			if (type === 'model' && !variants.length && isOriginal) {
				const vs = verdicts(standardSize, moe, active, targets);
				archiveOnly = vs.length > 0 && !vs.some((x) => x.verdict === 'fits' || x.verdict === 'expert-offload');
			}
		} catch (e) {
			error = e.message;
		} finally {
			loading = false;
		}
	}
	onMount(load);

	function pathsFor(c) {
		if (c === 'all') return files.map((f) => f.path);
		const v = variants.find((v) => v.key === c);
		const base = smallFiles(files, v?.label ?? '').filter((p) => !p.toLowerCase().endsWith('.gguf'));
		const add = extras.filter((a) => addonOn[a.key]).flatMap(addonPaths);
		if (c === 'standard') return [...base, ...standard, ...add];
		if (!v) return base;
		return [...base, ...v.paths, ...add];
	}
	function choose(c) {
		choice = c;
		picked = new Set(pathsFor(c));
	}
	function setAddon(a, on, sel = addonSel[a.key]) {
		if (choice === 'custom') {
			setMany(a.variants.flatMap((v) => v.paths), false);
			addonOn[a.key] = on;
			addonSel[a.key] = sel;
			if (on) setMany(addonPaths(a), true);
			return;
		}
		addonOn[a.key] = on;
		addonSel[a.key] = sel;
		choose(choice);
	}

	const shown = $derived(
		filter ? files.filter((f) => f.path.toLowerCase().includes(filter.toLowerCase())) : files
	);
	const pickedSize = $derived(files.filter((f) => picked.has(f.path)).reduce((a, f) => a + f.size, 0));

	function toggle(path, on) {
		const n = new Set(picked);
		on ? n.add(path) : n.delete(path);
		picked = n;
		choice = 'custom';
	}
	function setMany(paths, on) {
		const n = new Set(picked);
		for (const p of paths) on ? n.add(p) : n.delete(p);
		picked = n;
		choice = 'custom';
	}

	// The server's estimate for exactly what is ticked.
	let fitTimer;
	$effect(() => {
		const sizes = {};
		for (const f of files) if (picked.has(f.path)) sizes[f.path] = f.size;
		const k = kind;
		const m = moe;
		const a = active;
		untrack(() => {
			clearTimeout(fitTimer);
			fitTimer = setTimeout(async () => {
				try {
					fit = await post('/api/fit', { kind: k, moe: m, active: a, files: sizes });
				} catch {
					fit = null;
				}
			}, 150);
		});
	});

	const runsNowhere = $derived(
		!!fit && fit.weight_bytes > 0 && (fit.badges ?? []).length > 0 && fit.badges.every((b) => b.verdict === 'wont-run')
	);
	const relationText = { quantized: 'A quantized copy', finetune: 'A finetune', merge: 'A merge', derivative: 'A modified version', adapter: 'An adapter' };

	const room = $derived(
		status.data ? Math.max(status.data.space.room - status.data.pending_bytes, 0) : Infinity
	);

	async function queue() {
		queuing = true;
		queueError = '';
		try {
			if (editId) {
				await post(`/api/items/${editId}/files`, { paths: [...picked], archive_only: archiveOnly });
				await refreshStatus();
				goto('/queue');
				return;
			}
			await post('/api/items', {
				source: 'hf',
				torrent: await descriptor(),
				repo_type: type,
				repo,
				ref,
				kind,
				paths: [...picked],
				follow,
				archive_only: archiveOnly
			});
			await refreshStatus();
			goto('/queue');
		} catch (e) {
			queueError = e.message;
		} finally {
			queuing = false;
		}
	}

	function reload(e) {
		e.preventDefault();
		const u = new URL(page.url);
		u.searchParams.set('ref', ref);
		history.replaceState(history.state, '', u);
		load();
	}
</script>

<p class="muted"><a href="/">← search</a></p>
<h1>{repo}</h1>
{#if data?.description}<details><summary>Description</summary><p>{data.description}</p></details>{/if}

{#if loading}
	<p class="muted">Loading the file list…</p>
{:else if error}
	<p class="err">{error}</p>
{:else if data}
	<div class="row meta">
		<a href="https://huggingface.co/{type === 'dataset' ? 'datasets/' : ''}{repo}" target="_blank" rel="noreferrer noopener">on Hugging Face ↗</a>
		{#if data.info.pipeline_tag}<span class="chip">{data.info.pipeline_tag}</span>{/if}
		{#if data.moe}<span class="chip" title="Mixture of experts: only part of it works per word, so it can spill to the CPU">MoE</span>{/if}
		{#if data.info.gated}<span class="chip" title="Accept the licence on Hugging Face with the account whose token ModelVault uses">gated</span>{/if}
		{#if data.guess?.params_total}<span class="chip">{(data.guess.params_total / 1e9).toFixed(1)}B params{#if data.guess.params_active}, {(data.guess.params_active / 1e9).toFixed(1)}B active{/if}</span>{/if}
		{#if data.guess?.architecture}<span class="chip">{data.guess.architecture}</span>{/if}
  {#if data.guess?.license}<span class="chip">{data.guess.license}</span>{/if}
	</div>
	{#if data.guess?.model && type === 'model'}
		<p class="muted lineage">
			{#if data.guess.relation === 'original' || data.guess.model === repo}
				{data.guess.family} family, the original model.
			{:else}
				{relationText[data.guess.relation] ?? data.guess.relation} of <a href="/hf?repo={encodeURIComponent(data.guess.model)}">{data.guess.model}</a> ({data.guess.family} family).
			{/if}
		</p>
	{/if}

	{#if editId && existing}
		<p class="card note">Editing item {existing.id} ({existing.status}). Downloaded files stay; files you untick are dropped, new ones are queued.</p>
	{:else if existing}
		<p class="card note">
			Already in the list as item {existing.id} ({existing.status}).
			<a href="/hf?type={type}&repo={encodeURIComponent(repo)}&ref={existing.revision}&item={existing.id}">Edit its files instead</a>
		</p>
	{/if}

	<section class="card choose">
		<h2>What to download</h2>
		{#if variants.length}
			<p class="muted">
				This model comes in several sizes. Smaller ones need less memory and are a little less accurate.
				The recommended one is the usual choice that runs well on {targets[0]?.name ?? 'your machine'}.
				<a href="/settings">Your machines</a>
			</p>
			<div class="options">
				{#each [...variants].reverse() as v (v.key)}
					{@const vs = verdicts(v.size + extra, moe, active, targets)}
					<label class="option" class:on={choice === v.key} class:dim={vs.length && vs.every((x) => x.verdict === 'wont-run')}>
						<input type="radio" name="choice" checked={choice === v.key} onchange={() => choose(v.key)} />
						<span class="what">
							<strong>{plainQuality(v.bits) || v.label}</strong>
							{#if recommended?.key === v.key}<span class="chip fits">recommended</span>{/if}
							<span class="muted mono">{v.label}</span>
						</span>
						<span class="num">{bytes(v.size)}</span>
						<span class="runs">
							{#each vs as x (x.target)}<span class="chip {x.verdict}" title="{x.target}: {verdictHelp[x.verdict]}; {x.margin_bytes < 0 ? `${bytes(-x.margin_bytes)} short` : `${bytes(x.margin_bytes)} spare`}">{x.target}: {verdictShort[x.verdict]}</span>{/each}
						</span>
					</label>
				{/each}
			</div>
		{:else}
			<div class="options">
				{#if standard.length}
					<label class="option" class:on={choice === 'standard'}>
						<input type="radio" name="choice" checked={choice === 'standard'} onchange={() => choose('standard')} />
						<span class="what"><strong>The model</strong> <span class="chip fits">recommended</span>
							<span class="muted">weights and settings, no duplicate formats</span></span>
						<span class="num">{bytes(standardSize)}</span>
						<span></span>
					</label>
				{/if}
				<label class="option" class:on={choice === 'all'}>
					<input type="radio" name="choice" checked={choice === 'all'} onchange={() => choose('all')} />
					<span class="what"><strong>Everything</strong>
						<span class="muted">every file in the {type === 'dataset' ? 'dataset' : 'repo'}</span></span>
					<span class="num">{bytes(allSize)}</span>
					<span></span>
				</label>
			</div>
		{/if}
		{#if extras.length}
			<h3>Add-ons</h3>
			{#each extras as a (a.key)}
				<div class="addon">
					<label>
						<input type="checkbox" checked={addonOn[a.key]} onchange={(e) => setAddon(a, e.currentTarget.checked)} />
						{a.text}
					</label>
					{#if a.variants.length > 1}
						<select value={addonSel[a.key]} onchange={(e) => setAddon(a, true, e.currentTarget.value)} aria-label="Precision">
							{#each a.variants as v (v.label)}<option value={v.label}>{v.label} · {bytes(v.size)}</option>{/each}
						</select>
					{:else}
						<span class="muted">{bytes(a.variants[0].size)}</span>
					{/if}
				</div>
			{/each}
		{/if}
		{#if choice === 'custom'}<p class="muted">Custom pick from the file list under Advanced.</p>{/if}
	</section>

	<div class="card bar">
		<div class="row">
			<strong>{bytes(pickedSize)}</strong>
			{#if archiveOnly}
				<span class="chip" title="Kept to have it, not judged against your machines (untick under Advanced)">archive</span>
			{:else}
				<FitBadge {fit} />
			{/if}
			{#if pickedSize > room}<span class="err">more than the {bytes(room)} of room left on the NAS</span>{/if}
			<span class="spacer"></span>
			{#if runsNowhere && !archiveOnly}
				<label class="err" title="Keep it in the archive even though none of your machines can run it"><input type="checkbox" bind:checked={archiveOnly} /> download anyway (archive only)</label>
			{/if}
			<button
				class="primary big"
				onclick={queue}
				disabled={queuing || picked.size === 0 || pickedSize > room || (runsNowhere && !archiveOnly) || (existing && !editId)}
			>
				{queuing ? 'Saving…' : editId ? 'Save changes' : 'Download'}
			</button>
		</div>
		{#if queueError}<p class="err">{queueError}</p>{/if}
	</div>

	<details class="advanced">
		<summary>Advanced: folder, updates, revision, single files</summary>
		<div class="row adv">
			<label>sort into
				<select bind:value={kind} disabled={type === 'dataset' || !!editId}>
					{#each status.data?.kinds ?? ['llm', 'image', 'audio', 'embed', 'vision', 'dataset', 'other'] as k}
						<option value={k}>{k}</option>
					{/each}
				</select>
			</label>
			{#if status.data?.torrents && !editId && !data.info.gated && !data.info.private}
				<label>Download via
					<select bind:value={transport}>
						<option value="hub">Hugging Face</option>
						<option value="openface">OpenFace</option>
						<option value="magnet">Magnet</option>
						<option value="file">Torrent file</option>
					</select>
				</label>
				{#if transport === 'magnet'}<input aria-label="Magnet link" placeholder="magnet:?" bind:value={magnet} />{/if}
				{#if transport === 'file'}<input aria-label="Torrent file" type="file" accept=".torrent" bind:files={torrents} />{/if}
				{#if transport !== 'hub'}
					<span class="warn small">Peers can see your IP. Only SHA-256 files use torrents. Git files still come from the Hub.</span>
				{/if}
			{/if}
			<label title="Check for new revisions every 6 h; fetching them stays your call"><input type="checkbox" bind:checked={follow} disabled={!!editId} /> tell me about updates</label>
			<label title="For keeping, not for running: skips the memory check"><input type="checkbox" bind:checked={archiveOnly} /> archive only</label>
			<form class="row" onsubmit={reload}>
				<label class="muted" for="ref">revision</label>
				<input id="ref" type="text" bind:value={ref} size="14" />
				<span class="mono muted" title="Pinned commit">{data.info.sha.slice(0, 12)}</span>
			</form>
		</div>

		<h2>Files <span class="muted">({files.length})</span></h2>
		<div class="row tools">
			<input type="search" bind:value={filter} placeholder="Filter files" />
			<button onclick={() => setMany(shown.map((f) => f.path), true)}>Tick shown</button>
			<button onclick={() => setMany(shown.map((f) => f.path), false)}>Untick shown</button>
		</div>
		<div class="files">
			<table>
				<tbody>
					{#each shown.slice(0, 2000) as f (f.path)}
						<tr class:picked={picked.has(f.path)}>
							<td class="ck"><input type="checkbox" checked={picked.has(f.path)} onchange={(e) => toggle(f.path, e.currentTarget.checked)} aria-label={f.path} /></td>
							<td class="mono">{f.path}</td>
							<td>{#if f.weight}<span class="chip">weights</span>{/if}</td>
							<td class="num">{bytes(f.size)}</td>
							<td class="muted mono" title={f.sha256 ? 'sha256 published by the Hub' : 'git blob id published by the Hub'}>
								{(f.sha256 || f.git_oid).slice(0, 10)}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
			{#if shown.length > 2000}<p class="muted">Showing 2000 of {shown.length}; filter to narrow.</p>{/if}
		</div>
	</details>
{/if}

<style>
	h2 {
		font-size: 1.15rem;
		margin: 1.6rem 0 .8rem;
	}
	.meta {
		margin-bottom: 0.8rem;
	}
	.choose h2 {
		margin-top: 0;
	}
	.options {
		display: flex;
		flex-direction: column;
		gap: .6rem;
	}
	.option {
		display: grid;
		grid-template-columns: 16px minmax(0, 1fr) auto minmax(240px, 30%);
		align-items: center;
		gap: 0.6rem;
		padding: .9rem 1rem;
		border: 1px solid var(--line);
		border-radius: 6px;
		cursor: pointer;
	}
	.option.on {
		border-color: var(--accent);
		background: color-mix(in srgb, var(--accent) 8%, transparent);
	}
	.option.dim {
		opacity: 0.55;
	}
	.option .what {
		display: flex;
		flex-wrap: wrap;
		gap: 0.5rem;
		align-items: baseline;
	}
	.runs {
		display: flex;
		flex-wrap: wrap;
		gap: 0.25rem;
		justify-content: flex-end;
	}
	.lineage {
		margin: 0 0 16px;
	}
	h3 {
		font-size: 0.95rem;
		margin: 0.9rem 0 0.3rem;
	}
	.addon {
		display: flex;
		gap: 0.6rem;
		align-items: center;
		margin: 0.25rem 0;
	}
	.addon select {
		font-size: 0.85rem;
	}
	.note {
		margin: 0 0 0.8rem;
		border-color: var(--accent);
	}
	button.big {
		font-size: 1.05rem;
		padding: 0.5rem 1.6rem;
	}
	.advanced {
		margin-top: 1rem;
	}
	.advanced summary {
		cursor: pointer;
		color: var(--muted);
	}
	.adv {
		margin: 0.6rem 0;
	}
	@media (max-width: 820px) {
		.option {
			grid-template-columns: 16px minmax(0,1fr) auto;
		}
		.option .runs {
			grid-column: 2 / -1; justify-content: flex-start;
		}
	}
	.tools {
		margin-bottom: 0.4rem;
	}
	.files {
		max-height: 55vh;
		overflow: auto;
		border: 1px solid var(--line);
		border-radius: 6px;
	}
	tr.picked td {
		background: color-mix(in srgb, var(--accent) 8%, transparent);
	}
	td.ck {
		width: 1.5rem;
	}
	td.mono {
		word-break: break-all;
	}
	.bar { margin-top: 16px; }
	@media (max-width: 680px) {
		.bar .spacer { display: none; }
		.bar .primary { width: 100%; }
	}
	.spacer {
		flex: 1;
	}
	@media (max-width: 680px) {
		.option { padding: 10px; gap: 8px; }
		.tools input { flex-basis: 100%; }
		.files table, .files tbody { display: block; }
		.files tr { display: grid; grid-template-columns: 16px minmax(0,1fr) auto; gap: 6px 8px; border-bottom: 1px solid var(--line); padding: 10px; }
		.files td { padding: 0; border: none; }
		.files td:nth-child(2) { grid-column: 2 / -1; }
		.files td:nth-child(3) { grid-column: 2; }
		.files td:last-child { grid-column: 2 / -1; }
		tr.picked { background: var(--tint); }
		tr.picked td { background: transparent; }
	}
</style>
