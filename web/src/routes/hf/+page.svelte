<script>
	import { onMount, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { get, post } from '#lib/api.js';
	import { bytes, verdictLabel } from '#lib/format.js';
	import { status, refreshStatus } from '#lib/status.svelte.js';
	import { fitOf, plainQuality, ggufVariants, mmproj, recommendVariant, smallFiles, standardWeights } from '#lib/pick.js';
	import FitBadge from '#lib/FitBadge.svelte';

	const type = page.url.searchParams.get('type') ?? 'model';
	const repo = page.url.searchParams.get('repo') ?? '';
	let ref = $state(page.url.searchParams.get('ref') ?? 'main');

	let data = $state(null);
	let error = $state('');
	let loading = $state(true);
	let picked = $state(new Set());
	// choice: a GGUF variant key, 'standard', 'all', or 'custom' once files are ticked by hand
	let choice = $state('');
	let vision = $state(true);
	let filter = $state('');
	let kind = $state('other');
	let follow = $state(true);
	let override = $state(false);
	let fit = $state(null);
	let queuing = $state(false);
	let queueError = $state('');

	const files = $derived(data?.files ?? []);
	const variants = $derived(ggufVariants(files));
	const adapter = $derived(mmproj(files));
	const standard = $derived(standardWeights(files));
	const budget = $derived(status.data?.budget_bytes ?? 96 * 2 ** 30);
	const moe = $derived(data?.moe ?? false);
	const extra = $derived(adapter && vision ? adapter.size : 0);
	const recommended = $derived(recommendVariant(variants, extra, moe, budget));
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
			if (type === 'dataset' || (!variants.length && !standard.length)) choose('all');
			else if (variants.length) choose(recommended.key);
			else choose('standard');
		} catch (e) {
			error = e.message;
		} finally {
			loading = false;
		}
	}
	onMount(load);

	function pathsFor(c) {
		if (c === 'all') return files.map((f) => f.path);
		const base = smallFiles(files).filter((p) => !p.toLowerCase().endsWith('.gguf'));
		if (c === 'standard') return [...base, ...standard];
		const v = variants.find((v) => v.key === c);
		if (!v) return base;
		return [...base, ...v.paths, ...(adapter && vision ? [adapter.path] : [])];
	}
	function choose(c) {
		choice = c;
		picked = new Set(pathsFor(c));
	}
	function setVision(on) {
		vision = on;
		if (variants.some((v) => v.key === choice)) choose(choice);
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
		untrack(() => {
			clearTimeout(fitTimer);
			fitTimer = setTimeout(async () => {
				try {
					fit = await post('/api/fit', { repo, kind: k, moe: m, files: sizes });
				} catch {
					fit = null;
				}
			}, 150);
		});
	});

	const room = $derived(
		status.data ? Math.max(status.data.space.room - status.data.pending_bytes, 0) : Infinity
	);

	async function queue() {
		queuing = true;
		queueError = '';
		try {
			await post('/api/items', {
				source: 'hf',
				repo_type: type,
				repo,
				ref,
				kind,
				paths: [...picked],
				follow,
				override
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
<h1 class="mono">{repo}</h1>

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
		{#if data.info.safetensors?.total}<span class="chip">{(data.info.safetensors.total / 1e9).toFixed(1)}B params</span>{/if}
	</div>

	<section class="card choose">
		<h2>What to download</h2>
		{#if variants.length}
			<p class="muted">
				This model comes in several sizes. Smaller ones need less memory and are a little less accurate.
				The recommended one is the usual choice that fits your {bytes(budget)} memory budget.
			</p>
			<div class="options">
				{#each [...variants].reverse() as v (v.key)}
					{@const runs = fitOf(v.size + extra, moe, budget)}
					<label class="option" class:on={choice === v.key} class:dim={runs === 'too-big'}>
						<input type="radio" name="choice" checked={choice === v.key} onchange={() => choose(v.key)} />
						<span class="what">
							<strong>{plainQuality(v.bits) || v.label}</strong>
							{#if recommended?.key === v.key}<span class="chip fits">recommended</span>{/if}
							<span class="muted mono">{v.label}</span>
						</span>
						<span class="num">{bytes(v.size)}</span>
						<span class="runs {runs}">{verdictLabel[runs] ?? ''}</span>
					</label>
				{/each}
			</div>
			{#if adapter}
				<label class="vision">
					<input type="checkbox" checked={vision} onchange={(e) => setVision(e.currentTarget.checked)} />
					Also let it see images (vision adapter, {bytes(adapter.size)})
				</label>
			{/if}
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
		{#if choice === 'custom'}<p class="muted">Custom pick from the file list below.</p>{/if}
	</section>

	<div class="card bar">
		<div class="row">
			<strong>{bytes(pickedSize)}</strong>
			<FitBadge {fit} />
			{#if pickedSize > room}<span class="err">more than the {bytes(room)} of room left on the NAS</span>{/if}
			<span class="spacer"></span>
			{#if fit?.verdict === 'too-big'}
				<label class="err"><input type="checkbox" bind:checked={override} /> download anyway</label>
			{/if}
			<button
				class="primary big"
				onclick={queue}
				disabled={queuing || picked.size === 0 || pickedSize > room || (fit?.verdict === 'too-big' && !override)}
			>
				{queuing ? 'Starting…' : 'Download'}
			</button>
		</div>
		{#if queueError}<p class="err">{queueError}</p>{/if}
	</div>

	<details class="advanced">
		<summary>Advanced: folder, updates, revision, single files</summary>
		<div class="row adv">
			<label>sort into
				<select bind:value={kind} disabled={type === 'dataset'}>
					{#each status.data?.kinds ?? ['llm', 'image', 'audio', 'embed', 'vision', 'dataset', 'other'] as k}
						<option value={k}>{k}</option>
					{/each}
				</select>
			</label>
			<label title="Check for new revisions every 6 h; fetching them stays your call"><input type="checkbox" bind:checked={follow} /> tell me about updates</label>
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
	h1 {
		margin: 0.2rem 0 0.8rem;
		font-size: 1.3rem;
		word-break: break-all;
	}
	h2 {
		font-size: 1rem;
		margin: 1.2rem 0 0.5rem;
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
		gap: 0.35rem;
	}
	.option {
		display: grid;
		grid-template-columns: 1.4rem 1fr auto 13rem;
		align-items: center;
		gap: 0.6rem;
		padding: 0.5rem 0.7rem;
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
	.runs.fits {
		color: var(--good);
	}
	.runs.offload {
		color: var(--mid);
	}
	.runs.too-big {
		color: var(--bad);
	}
	.vision {
		display: block;
		margin-top: 0.6rem;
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
	@media (max-width: 640px) {
		.option {
			grid-template-columns: 1.4rem 1fr auto;
		}
		.option .runs {
			grid-column: 2 / -1;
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
	.bar {
		position: sticky;
		bottom: 0.5rem;
		margin-top: 0.8rem;
		box-shadow: 0 2px 12px rgb(0 0 0 / 0.15);
	}
	.spacer {
		flex: 1;
	}
</style>
