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

	onMount(() => {
		if (page.url.searchParams.get('q')) search();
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
</form>

{#if error}<p class="err">{error}</p>{/if}

{#if results.length}
	<table>
		<thead>
			<tr>
				<th>{source === 'civitai' ? 'Model' : 'Repository'}</th>
				<th>Type</th>
				<th class="num">Downloads</th>
				<th class="num">{source === 'civitai' ? 'Versions' : 'Updated'}</th>
			</tr>
		</thead>
		<tbody>
			{#each results as r (r.id)}
				{#if source === 'civitai'}
					<tr>
						<td>
							<a href="/civitai?id={r.id}">{r.name}</a>
							{#if r.creator}<span class="muted">by {r.creator.username}</span>{/if}
							{#if r.nsfw}<span class="chip">nsfw</span>{/if}
						</td>
						<td><span class="chip">{r.type}</span></td>
						<td class="num">{count(r.stats?.downloadCount)}</td>
						<td class="num">{r.modelVersions?.length ?? 0}</td>
					</tr>
				{:else}
					<tr>
						<td>
							<a href={hfHref(r)}>{r.id}</a>
							{#if r.gated}<span class="chip" title="Accept the terms on Hugging Face with the token's account">gated</span>{/if}
						</td>
						<td>{#if r.pipeline_tag}<span class="chip">{r.pipeline_tag}</span>{/if}</td>
						<td class="num">{count(r.downloads)}</td>
						<td class="num muted">{ago(r.lastModified)}</td>
					</tr>
				{/if}
			{/each}
		</tbody>
	</table>
{:else if !loading && q && !error}
	<p class="muted">Nothing found.</p>
{:else if !q}
	<div class="card intro">
		<p>
			Search a source, open a repository or model, tick the files you want, and queue them. Each
			file is checked against the hash its source publishes, then stored as a plain file with a
			<code>MANIFEST.json</code> next to it.
		</p>
		<p class="muted">
			The memory estimate counts the largest GGUF quant you pick, plus everything else that is
			weights, plus about 15% for context. MoE models that fit with experts in system RAM are
			marked separately.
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
