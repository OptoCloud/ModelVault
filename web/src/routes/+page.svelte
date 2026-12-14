<script>
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { get } from '#lib/api.js';
	import { count, ago } from '#lib/format.js';

	const sources = [
		{ id: 'hf-model', label: 'Hugging Face models' },
		{ id: 'hf-dataset', label: 'Hugging Face datasets' },
		{ id: 'civitai', label: 'Civitai' }
	];

	let source = $state(page.url.searchParams.get('source') ?? 'hf-model');
	let q = $state(page.url.searchParams.get('q') ?? '');
	let results = $state([]);
	let loading = $state(false);
	let error = $state('');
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
		if (!q.trim()) return;
		loading = true;
		const u = new URL(page.url);
		u.searchParams.set('q', q);
		u.searchParams.set('source', source);
		history.replaceState(history.state, '', u);
		try {
			results = (await get('/api/search', { source, q })) ?? [];
		} catch (err) {
			error = err.message;
			results = [];
		} finally {
			loading = false;
		}
	}

	onMount(async () => {
		if (page.url.searchParams.get('q')) search();
		try {
			const items = (await get('/api/items')) ?? [];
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

<form class="row search" onsubmit={search}>
	<select bind:value={source} aria-label="Source">
		{#each sources as s}<option value={s.id}>{s.label}</option>{/each}
	</select>
	<input
		type="search"
		bind:value={q}
		placeholder="Search, or paste a Hugging Face / Civitai link"
		aria-label="Search"
	/>
	<button class="primary" disabled={loading}>{loading ? 'Searching…' : 'Search'}</button>
	{#if source !== 'civitai'}
		<label class="muted" title="Uncensored, abliterated, distilled, merged, MLX and NVFP4 variants">
			<input type="checkbox" bind:checked={hideDerived} /> hide derivatives
		</label>
	{/if}
</form>

{#if error}<p class="err">{error}</p>{/if}

{#if shownResults.length}
	<table>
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
						<td class="num">{count(r.stats?.downloadCount)}</td>
						<td class="num">{r.modelVersions?.length ?? 0}</td>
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
						<td class="num">{count(r.downloads)}</td>
						<td class="muted">{licence(r)}</td>
						<td class="num muted">{ago(r.lastModified)}</td>
					</tr>
				{/if}
			{/each}
		</tbody>
	</table>
{:else if !loading && q && !error}
	<p class="muted">{results.length ? `Only derivatives found (${results.length}); untick "hide derivatives" to see them.` : 'Nothing found.'}</p>
{:else if !q}
	<div class="card intro">
		<p>
			Search a source, open a repository or model, pick what to download, and press Download. Each
			file is checked against the hash its source publishes, stored once under its hash however many
			models share it, and given its normal name in the library.
		</p>
		<p class="muted">
			Each size is judged on each of <a href="/settings">your machines</a>: <em>fits</em> (all in graphics
			memory), <em>runs</em> (a mixture of experts with its experts in system RAM, still quick),
			<em>slow</em> (spills to the CPU) or <em>won't run</em>.
		</p>
	</div>
{/if}

<style>
	.search {
		margin-bottom: 1rem;
	}
	.search input {
		flex: 1;
		min-width: 240px;
	}
	.intro p {
		margin: 0.3rem 0;
	}
</style>
