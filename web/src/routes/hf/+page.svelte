<script>
	import { onMount, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { get, post } from '#lib/api.js';
	import { bytes, quant, variantKey } from '#lib/format.js';
	import { status, refreshStatus } from '#lib/status.svelte.js';
	import FitBadge from '#lib/FitBadge.svelte';

	const type = page.url.searchParams.get('type') ?? 'model';
	const repo = page.url.searchParams.get('repo') ?? '';
	let ref = $state(page.url.searchParams.get('ref') ?? 'main');

	let data = $state(null);
	let error = $state('');
	let loading = $state(true);
	let picked = $state(new Set());
	let filter = $state('');
	let kind = $state('other');
	let follow = $state(true);
	let override = $state(false);
	let fit = $state(null);
	let queuing = $state(false);
	let queueError = $state('');

	async function load() {
		loading = true;
		error = '';
		try {
			data = await get('/api/hf/repo', { type, repo, ref });
			kind = data.suggested_kind;
			// Small non-weight files (configs, tokenizer, licence, card) are wanted with any pick.
			picked = new Set(data.files.filter((f) => !f.weight && f.size < 50 * 1024 * 1024).map((f) => f.path));
		} catch (e) {
			error = e.message;
		} finally {
			loading = false;
		}
	}
	onMount(load);

	const files = $derived(data?.files ?? []);
	const shown = $derived(
		filter ? files.filter((f) => f.path.toLowerCase().includes(filter.toLowerCase())) : files
	);
	const pickedSize = $derived(files.filter((f) => picked.has(f.path)).reduce((a, f) => a + f.size, 0));

	// GGUF variants (one quant, possibly sharded) are offered as a single tick.
	const variants = $derived.by(() => {
		const m = new Map();
		for (const f of files) {
			if (!f.path.toLowerCase().endsWith('.gguf') || f.path.toLowerCase().includes('mmproj')) continue;
			const k = variantKey(f.path);
			const v = m.get(k) ?? { key: k, label: quant(f.path) || k.split('/').pop(), paths: [], size: 0 };
			v.paths.push(f.path);
			v.size += f.size;
			m.set(k, v);
		}
		return [...m.values()].sort((a, b) => a.size - b.size);
	});

	const hasSafetensors = $derived(files.some((f) => f.path.endsWith('.safetensors')));

	function toggle(path, on) {
		const n = new Set(picked);
		on ? n.add(path) : n.delete(path);
		picked = n;
	}
	function setMany(paths, on) {
		const n = new Set(picked);
		for (const p of paths) on ? n.add(p) : n.delete(p);
		picked = n;
	}
	const variantOn = (v) => v.paths.every((p) => picked.has(p));

	// Re-estimate on every change of pick or kind.
	let fitTimer;
	$effect(() => {
		const sizes = {};
		for (const f of files) if (picked.has(f.path)) sizes[f.path] = f.size;
		const k = kind;
		const moe = data?.moe ?? false;
		untrack(() => {
			clearTimeout(fitTimer);
			fitTimer = setTimeout(async () => {
				try {
					fit = await post('/api/fit', { repo, kind: k, moe, files: sizes });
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
	<div class="card meta">
		<div class="row">
			<a href="https://huggingface.co/{type === 'dataset' ? 'datasets/' : ''}{repo}" target="_blank" rel="noreferrer noopener">on Hugging Face ↗</a>
			{#if data.info.pipeline_tag}<span class="chip">{data.info.pipeline_tag}</span>{/if}
			{#if data.moe}<span class="chip" title="Mixture of experts">MoE</span>{/if}
			{#if data.info.gated}<span class="chip">gated</span>{/if}
			{#if data.info.safetensors?.total}<span class="chip">{(data.info.safetensors.total / 1e9).toFixed(1)}B params</span>{/if}
			<form class="row" onsubmit={reload}>
				<label class="muted" for="ref">revision</label>
				<input id="ref" type="text" bind:value={ref} size="14" />
				<span class="mono muted" title="Pinned commit">{data.info.sha.slice(0, 12)}</span>
			</form>
		</div>
		{#if data.info.tags?.length}
			<div class="tags muted">{data.info.tags.slice(0, 24).join(' · ')}</div>
		{/if}
	</div>

	{#if variants.length > 1}
		<h2>GGUF quants</h2>
		<div class="variants">
			{#each variants as v (v.key)}
				<label class="chip variant" class:on={variantOn(v)}>
					<input type="checkbox" checked={variantOn(v)} onchange={(e) => setMany(v.paths, e.currentTarget.checked)} />
					{v.label}
					<span class="muted">{bytes(v.size)}{v.paths.length > 1 ? ` · ${v.paths.length} parts` : ''}</span>
				</label>
			{/each}
		</div>
	{/if}

	<h2>Files <span class="muted">({files.length})</span></h2>
	<div class="row tools">
		<input type="search" bind:value={filter} placeholder="Filter files" />
		<button onclick={() => setMany(shown.map((f) => f.path), true)}>Tick shown</button>
		<button onclick={() => setMany(shown.map((f) => f.path), false)}>Untick shown</button>
		{#if hasSafetensors}
			<button onclick={() => setMany(files.filter((f) => f.path.endsWith('.safetensors')).map((f) => f.path), true)}>All safetensors</button>
		{/if}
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

	<div class="card bar">
		<div class="row">
			<strong>{picked.size} files · {bytes(pickedSize)}</strong>
			<FitBadge {fit} />
			{#if pickedSize > room}<span class="err">more than the {bytes(room)} of room left</span>{/if}
			<span class="spacer"></span>
			<label>kind
				<select bind:value={kind} disabled={type === 'dataset'}>
					{#each status.data?.kinds ?? ['llm', 'image', 'audio', 'embed', 'vision', 'dataset', 'other'] as k}
						<option value={k}>{k}</option>
					{/each}
				</select>
			</label>
			<label title="Check for new revisions every 6 h; fetching them stays your call"><input type="checkbox" bind:checked={follow} /> follow</label>
			{#if fit?.verdict === 'too-big'}
				<label class="err"><input type="checkbox" bind:checked={override} /> queue anyway</label>
			{/if}
			<button
				class="primary"
				onclick={queue}
				disabled={queuing || picked.size === 0 || pickedSize > room || (fit?.verdict === 'too-big' && !override)}
			>
				{queuing ? 'Queuing…' : 'Queue download'}
			</button>
		</div>
		{#if queueError}<p class="err">{queueError}</p>{/if}
	</div>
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
	.meta .tags {
		margin-top: 0.4rem;
		font-size: 0.82rem;
	}
	.variants {
		display: flex;
		flex-wrap: wrap;
		gap: 0.4rem;
	}
	.variant {
		cursor: pointer;
		padding: 0.25rem 0.6rem;
	}
	.variant.on {
		border-color: var(--accent);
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
