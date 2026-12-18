<script>
	import { onMount } from 'svelte';
	import { goto, replaceState } from '$app/navigation';
	import { page } from '$app/state';
	import { get } from '#lib/api.js';
	import { count, bytes, ago } from '#lib/format.js';

	const sources = [
		{ id: 'hf-model', label: 'Hugging Face models' },
		{ id: 'hf-dataset', label: 'Hugging Face datasets' },
		{ id: 'civitai', label: 'Civitai' }
	];

	let source = $state(page.url.searchParams.get('source') ?? 'hf-model');
	let q = $state(page.url.searchParams.get('q') ?? '');
	let results = $state([]);
	let recent = $state([]);
	let searched = $state(false);
	let request = 0;
	let loading = $state(false);
	let error = $state('');

	function reset() {
		request++;
		searched = false;
		loading = false;
		results = [];
		error = '';
		const u = new URL(page.url);
		u.searchParams.delete('q');
		u.searchParams.set('source', source);
		replaceState(u, page.state);
	}

	let hideDerived = $state(true);
	let inList = $state({}); // repo -> status of its newest item

	// Uploaders whose files are the model itself or a well-known conversion of it.
	const LABS = ['Qwen', 'meta-llama', 'google', 'mistralai', 'microsoft', 'openai', 'deepseek-ai', 'allenai',
		'nvidia', 'moonshotai', 'zai-org', 'ibm-granite', 'HuggingFaceTB', 'black-forest-labs', 'stabilityai',
		'Lightricks', 'tencent', 'baidu', 'MiniMaxAI', 'CohereLabs', 'apple', 'sentence-transformers', 'BAAI',
		'openbmb', 'ByteDance-Seed', 'Wan-AI', 'xai-org', 'LiquidAI', 'inclusionAI', 'stepfun-ai'];
	const QUANTIZERS = ['unsloth', 'bartowski', 'ggml-org', 'lmstudio-community', 'mradermacher'];
	const DERIVED = /uncensored|abliterat|heretic|distill|fusion|merge|mlx|nvfp4|-rp\b|roleplay/i;

	function who(id) {
		const owner = id.split('/')[0];
		if (LABS.includes(owner)) return { label: 'official', title: 'Published by the lab that made it' };
		if (QUANTIZERS.includes(owner)) return { label: 'trusted quants', title: 'A well-known converter of models to GGUF and similar' };
		return null;
	}
	function licence(r) {
		const t = (r.tags ?? []).find((t) => t.startsWith('license:'));
		return t ? t.slice(8) : '';
	}
	const shownResults = $derived(
		source === 'civitai' || !hideDerived ? results : results.filter((r) => !DERIVED.test(r.id))
	);

	// A pasted link or id goes straight to its page.
	function direct(text) {
		const t = text.trim();
		let m = t.match(/huggingface\.co\/datasets\/([^/\s]+\/[^/\s?#]+)/);
		if (m) return `/hf?type=dataset&repo=${encodeURIComponent(m[1])}`;
		m = t.match(/huggingface\.co\/([^/\s]+\/[^/\s?#]+)/);
		if (m) return `/hf?type=model&repo=${encodeURIComponent(m[1])}`;
		m = t.match(/civitai\.com\/models\/(\d+)/);
		if (m) return `/civitai?id=${m[1]}`;
		return null;
	}

	async function search(e) {
		e?.preventDefault();
		error = '';
		const d = direct(q);
		if (d) return goto(d);
		if (!q.trim()) return reset();
		const id = ++request;
		results = [];
		searched = true;
		loading = true;
		const u = new URL(page.url);
		u.searchParams.set('q', q);
		u.searchParams.set('source', source);
		replaceState(u, page.state);
		try {
			const found = await get('/api/search', { source, q });
			if (id === request) results = found ?? [];
		} catch (err) {
			if (id !== request) return;
			error = err.message;
			results = [];
		} finally {
			if (id === request) loading = false;
		}
	}

	onMount(async () => {
		if (page.url.searchParams.get('q')) search();
		try {
			const items = (await get('/api/items')) ?? [];
			recent = items.filter(i => i.status !== 'cancelled').slice(0, 12);
			const m = {};
			for (const i of items) if (i.status !== 'cancelled' && !(i.repo in m)) m[i.repo] = i.status;
			inList = m;
		} catch {
			/* the marks are a nicety */
		}
	});

	function hfHref(r) {
		const type = source === 'hf-dataset' ? 'dataset' : 'model';
		return `/hf?type=${type}&repo=${encodeURIComponent(r.id)}`;
	}
</script>

<form onsubmit={search}>
	<select value={source} aria-label="Source" onchange={(event) => { source = event.currentTarget.value; reset(); }}>
		{#each sources as s}<option value={s.id}>{s.label}</option>{/each}
	</select>
	<input type="search" bind:value={q} oninput={() => { if (searched) reset(); }}
		placeholder="Name or URL" aria-label="Search" />
	<button class="primary" disabled={loading}>{loading ? 'Searching…' : 'Search'}</button>
	{#if source !== 'civitai'}
		<label title="Uncensored, abliterated, distilled, merged, MLX and NVFP4 variants">
			<input type="checkbox" bind:checked={hideDerived} /> Hide derivatives
		</label>
	{/if}
</form>

{#if error}<p class="err">{error}</p>{/if}

{#if shownResults.length}
	<h2>{shownResults.length} {shownResults.length === 1 ? 'result' : 'results'}</h2>
	<div class="scroll"><table class="results">
		<thead>
			<tr>
				<th>{source === 'civitai' ? 'Model' : 'Repository'}</th>
				<th>Type</th>
				<th class="num">Downloads</th>
				{#if source !== 'civitai'}<th>Licence</th>{/if}
				<th class="num">{source === 'civitai' ? 'Versions' : 'Updated'}</th>
			</tr>
		</thead>
		<tbody>
			{#each shownResults as r (r.id)}
				{#if source === 'civitai'}
					<tr>
						<td>
							<a href="/civitai?id={r.id}">{r.name}</a>
							{#if r.creator}<span class="muted">by {r.creator.username}</span>{/if}
							{#if r.nsfw}<span class="chip">nsfw</span>{/if}
							{#if inList[String(r.id)]}<span class="chip fits">in list: {inList[String(r.id)]}</span>{/if}
						</td>
						<td><span class="chip">{r.type}</span></td>
						<td class="num"><span class="mobile">Downloads </span>{count(r.stats?.downloadCount)}</td>
						<td class="num"><span class="mobile">Versions </span>{r.modelVersions?.length ?? 0}</td>
					</tr>
				{:else}
					<tr>
						<td>
							<a href={hfHref(r)}>{r.id}</a>
							{#if who(r.id)}<span class="chip" title={who(r.id).title}>{who(r.id).label}</span>{/if}
							{#if r.gated}<span class="chip" title="Accept the terms on Hugging Face with the token's account">gated</span>{/if}
							{#if inList[r.id]}<span class="chip fits">in list: {inList[r.id]}</span>{/if}
						</td>
						<td>{#if r.pipeline_tag}<span class="chip">{r.pipeline_tag}</span>{/if}</td>
						<td class="num"><span class="mobile">Downloads </span>{count(r.downloads)}</td>
						<td class="muted">{licence(r)}</td>
						<td class="num muted"><span class="mobile">Updated </span>{ago(r.lastModified)}</td>
					</tr>
				{/if}
			{/each}
		</tbody>
	</table>
	</div>
{:else if searched && !loading && !error}
	<p class="muted">{results.length ? 'Only derivatives found. Uncheck “Hide derivatives” to see them.' : 'No matches. Try another name or source.'}</p>
{:else if !searched && recent.length}
	<h2>Recent picks</h2>
	<table class="recent">
		<thead>
			<tr><th>Item</th><th>Source</th><th>Revision</th><th>Status</th><th class="num">Size</th><th class="num">Added</th></tr>
		</thead>
		<tbody>
			{#each recent as it (it.id)}
				<tr>
					<td><a href="/queue?item={it.id}">{it.title || it.repo}</a></td>
					<td>{it.source === 'hf' ? 'Hugging Face' : 'Civitai'}</td>
					<td class="mono muted">{it.revision.slice(0, 12)}</td>
					<td class:err={it.status === 'failed'} class:done={it.status === 'done'}>{it.status}</td>
					<td class="num">{bytes(it.total_bytes)}</td>
					<td class="num muted">{ago(it.created_at)}</td>
				</tr>
			{/each}
		</tbody>
	</table>
{/if}

<style>
	form { display: flex; align-items: center; gap: var(--gap); margin-bottom: var(--section); }
	form > input { min-width: 0; flex: 1; }
	form > input, select, button { height: 40px; border-radius: 10px; }
	button { padding-inline: 1.5rem; }
	label { margin-left: 4px; cursor: pointer; white-space: nowrap; }
	.mobile { display: none; }
	.results td:first-child a { margin-right: 6px; }
	.done { color: var(--good); }
	.recent td:first-child { width: 42%; }
	@media (max-width: 780px) {
		.results, .results tbody { display: block; }
		.results thead { display: none; }
		.results tr { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 12px; padding: 12px 0; border-top: 1px solid var(--line); }
		.results td { border: none; padding: 0; }
		.results td:first-child { flex: 0 0 100%; }
		.results td:not(:first-child) { font-size: .86rem; color: var(--muted); }
		.mobile { display: inline; }
		form { display: grid; grid-template-columns: minmax(0, 1fr) auto; }
		form > input { grid-column: 1; grid-row: 2; }
		form button { grid-column: 2; grid-row: 2; }
		form label { grid-column: 2; grid-row: 1; }
		.recent :is(th, td):nth-child(3), .recent :is(th, td):nth-child(6) { display: none; }
	}
	@media (max-width: 540px) {
		.recent :is(th, td):nth-child(2) { display: none; }
		label { margin-left: 0; font-size: .85rem; }
		.recent td:first-child { width: auto; }
		.recent :is(th,td):first-child { padding-left: 4px; }
		.recent .num { padding-right: 4px; }
		.recent td:nth-child(4) { white-space: nowrap; }
		button { padding-inline: .8rem; }
	}
</style>
