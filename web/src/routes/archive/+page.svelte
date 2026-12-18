<script>
	import { onMount } from 'svelte';
	import { get, post } from '#lib/api.js';
	import { status, refreshStatus } from '#lib/status.svelte.js';
	import { bytes } from '#lib/format.js';

	let data = $state.raw(null);
	let query = $state('');
	let limit = $state(100);
	let error = $state('');
	let failedOnly = $state(false);
 let lastScan = $state('');
	const scan = $derived(status.data?.scan);

	async function load() {
		try {
			data = await get('/api/archive');
			lastScan = scan?.finished ?? '';
			error = '';
		} catch (e) { error = e.message; }
	}
	async function start() {
		try {
			await post('/api/scan');
			await refreshStatus();
			await load();
		} catch (e) { error = e.message; }
	}
	onMount(() => {
		load();
		const timer = setInterval(async () => {
			if (scan?.running) await refreshStatus();
			if (scan?.finished && scan.finished !== lastScan) await load();
		}, 3000);
		return () => clearInterval(timer);
	});
	const stats = $derived.by(() => {
		if (!data) return null;
		const blobs = new Map(data.blobs.map(b => [b.sha256, b]));
		const families = new Map();
		const seen = new Set();
		let saved = 0;
		const files = data.origins.map(o => {
			const b = blobs.get(o.sha256);
			if (seen.has(o.sha256)) saved += o.size;
			seen.add(o.sha256);
			const name = o.family || 'Unclassified';
			if (!families.has(name)) families.set(name, new Map());
			families.get(name).set(o.sha256, o.size);
			return { ...o, ok: b?.ok, checked: b?.checked };
		});
		for (const b of blobs.values()) {
			if (!seen.has(b.sha256)) files.push({ ...b, title: 'Unknown origin', path: 'No surviving file record' });
		}
		return {
			files, saved, total: data.blobs.reduce((n,b) => n + b.size, 0),
			bad: data.blobs.filter(b => b.ok === false).length,
			families: [...families].map(([name, hashes]) => ({name, size: [...hashes.values()].reduce((n,b) => n + b, 0)})).sort((a,b) => b.size - a.size)
		};
	});
	const matches = $derived((stats?.files ?? []).filter(f =>
		(!failedOnly || f.ok === false) && [f.title,f.model,f.repo,f.family,f.path,f.sha256,f.revision,f.upstream_git_oid]
			.some(v => v?.toLowerCase().includes(query.toLowerCase().trim()))));
</script>

<div class="row heading">
	<h1>Library</h1>
	<a href="/queue">Manage picks</a>
</div>
{#if error}<p class="err">{error}</p>{/if}
{#if data && stats}
	<p>{bytes(stats.total)} stored in {data.blobs.length} unique files · {bytes(stats.saved)} saved by deduplication</p>
	<details>
		<summary>Storage by family</summary>
		<p class="muted small">A shared file counts once in each family that uses it. Removed picks retain their history.</p>
		{#each stats.families as family}
			<div class="family"><span>{family.name}</span><meter min="0" max={Math.max(1,stats.total)} value={family.size} aria-label={family.name}></meter>{bytes(family.size)}</div>
		{/each}
	</details>
	<div class="row tools">
		<input type="search" placeholder="Find a model, filename, revision or hash" aria-label="Search library" bind:value={query} oninput={() => limit = 100} />
		<label><input type="checkbox" bind:checked={failedOnly} /> Failed checks ({stats.bad})</label>
		<button disabled={scan?.running} onclick={start}>{scan?.running ? `Scanning ${scan.done} / ${scan.total}` : 'Verify all'}</button>
	</div>
	{#if scan?.error}<p class="err">{scan.error}</p>{/if}
	<p class="small muted">{matches.length} results{#if scan?.finished} · Last full scan {new Date(scan.finished).toLocaleString()}{/if}</p>
	{#each matches.slice(0,limit) as f}
		<details>
			<summary><strong>{f.title || f.repo}</strong> · {f.path} <span class="muted">{bytes(f.size)}</span>
				{#if f.ok === false}<span class="err">Missing or corrupt</span>{/if}
			</summary>
			{#if f.description}<p>{f.description}</p>{/if}
			<p>{[f.model, f.family, f.architecture, f.license].filter(Boolean).join(' · ')}</p>
			{#if f.repo}<p><a href={f.page} target="_blank" rel="noreferrer">{f.repo}</a> · {f.revision} · {f.transport || f.source}</p>{/if}
			<p>SHA-256 <code>{f.sha256}</code></p>
			{#if f.upstream_git_oid}<p>Git object <code>{f.upstream_git_oid}</code></p>{/if}
			<p class="muted">{f.checked ? `${f.ok ? 'Passed' : 'Failed'} on ${new Date(f.checked).toLocaleString()}` : 'No integrity scan recorded'}</p>
		</details>
	{/each}
	{#if matches.length > limit}<button onclick={() => limit += 100}>Show more</button>{/if}
{:else if !error}<p>Loading library…</p>{/if}

<style>
	.heading { justify-content: space-between; }
	h1 { margin: 0; }
	.tools { margin-block: 1.4rem .8rem; }
	input[type=search] { flex: 1 1 22rem; }
	details { border-top: 1px solid var(--line); padding: .85rem 0; overflow-wrap: anywhere; }
	summary span { margin-left: .6rem; }
	.family { display: grid; grid-template-columns: minmax(6rem, 14rem) 1fr 6rem; align-items: center; gap: 1rem; padding-block: .3rem; }
	meter { width: 100%; }
</style>
