<script>
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { get, post } from '#lib/api.js';
	import { bytes, count } from '#lib/format.js';
	import { status, refreshStatus } from '#lib/status.svelte.js';

	const id = page.url.searchParams.get('id') ?? '';
	let model = $state(null);
	let error = $state('');
	let versionId = $state(0);
	let picked = $state(new Set());
	let kind = $state('image');
	let follow = $state(true);
	let queuing = $state(false);
	let queueError = $state('');

	onMount(async () => {
		try {
			model = await get('/api/civitai/model', { id });
			const v = model.modelVersions?.[0];
			if (v) selectVersion(v);
		} catch (e) {
			error = e.message;
		}
	});

	function selectVersion(v) {
		versionId = v.id;
		picked = new Set(v.files.filter((f) => f.primary).map((f) => f.id));
	}

	const version = $derived(model?.modelVersions?.find((v) => v.id === versionId));
	const pickedSize = $derived(
		(version?.files ?? []).filter((f) => picked.has(f.id)).reduce((a, f) => a + f.sizeKB * 1024, 0)
	);
	const room = $derived(
		status.data ? Math.max(status.data.space.room - status.data.pending_bytes, 0) : Infinity
	);

	function toggle(fid, on) {
		const n = new Set(picked);
		on ? n.add(fid) : n.delete(fid);
		picked = n;
	}

	async function queue() {
		queuing = true;
		queueError = '';
		try {
			await post('/api/items', {
				source: 'civitai',
				repo: String(model.id),
				version: versionId,
				file_ids: [...picked],
				kind,
				follow
			});
			await refreshStatus();
			goto('/queue');
		} catch (e) {
			queueError = e.message;
		} finally {
			queuing = false;
		}
	}
</script>

<p class="muted"><a href="/?source=civitai">← search</a></p>

{#if error}
	<p class="err">{error}</p>
{:else if !model}
	<p class="muted">Loading…</p>
{:else}
	<h1>{model.name}</h1>
 {#if model.description}<details><summary>Description</summary><p>{model.description.replace(/<[^>]*>/g, ' ')}</p></details>{/if}
	{#if status.data && !status.data.civitai_token}
		<p class="muted">No Civitai API key is set, so files that need an account will refuse to download.</p>
	{/if}
	<div class="card row">
		<a href="https://civitai.com/models/{model.id}" target="_blank" rel="noreferrer noopener">on Civitai ↗</a>
		<span class="chip">{model.type}</span>
		{#if model.creator}<span class="muted">by {model.creator.username}</span>{/if}
		{#if model.nsfw}<span class="chip">nsfw</span>{/if}
		{#if model.mode}<span class="chip err">{model.mode}</span>{/if}
		<span class="muted">{count(model.stats?.downloadCount)} downloads</span>
	</div>

	<h2>Versions</h2>
	<div class="versions">
		{#each model.modelVersions as v (v.id)}
			<button class:on={v.id === versionId} onclick={() => selectVersion(v)}>
				{v.name}
				<span class="muted">{v.baseModel}</span>
			</button>
		{/each}
	</div>

	{#if version}
		<h2>Files in {version.name}</h2>
		<div class="scroll"><table>
			<tbody>
				{#each version.files as f (f.id)}
					<tr>
						<td><input type="checkbox" checked={picked.has(f.id)} disabled={!f.hashes?.SHA256} onchange={(e) => toggle(f.id, e.currentTarget.checked)} aria-label={f.name} /></td>
						<td class="mono">{f.name}</td>
						<td>
							<span class="chip">{f.type}</span>
							{#if f.metadata?.format}<span class="chip">{f.metadata.format}</span>{/if}
							{#if f.metadata?.fp}<span class="chip">{f.metadata.fp}</span>{/if}
							{#if f.primary}<span class="chip">primary</span>{/if}
						</td>
						<td class="num">{bytes(f.sizeKB * 1024)}</td>
						<td class="muted mono">
							{#if f.hashes?.SHA256}{f.hashes.SHA256.slice(0, 10).toLowerCase()}{:else}<span class="err">no hash: cannot be verified</span>{/if}
						</td>
					</tr>
				{/each}
			</tbody>
		</table></div>

		<div class="card bar row">
			<strong>{picked.size} {picked.size === 1 ? 'file' : 'files'} · {bytes(pickedSize)}</strong>
			{#if pickedSize > room}<span class="err">more than the {bytes(room)} of room left</span>{/if}
			<span class="spacer"></span>
			<label>kind
				<select bind:value={kind}>
					{#each status.data?.kinds ?? ['image'] as k}<option value={k}>{k}</option>{/each}
				</select>
			</label>
			<label title="Check for newer versions every 6 h; fetching them stays your call"><input type="checkbox" bind:checked={follow} /> follow</label>
			<button class="primary" onclick={queue} disabled={queuing || picked.size === 0 || pickedSize > room}>
				{queuing ? 'Starting…' : 'Download'}
			</button>
		</div>
		{#if queueError}<p class="err">{queueError}</p>{/if}
	{/if}
{/if}

<style>
	h2 {
		font-size: 1.15rem;
		margin: 1.6rem 0 .8rem;
	}
	.versions {
		display: flex;
		flex-wrap: wrap;
		gap: 0.4rem;
	}
	.versions button.on {
		background: var(--tint);
		color: var(--accent);
		border-color: var(--accent);
		font-weight: 600;
	}
	.bar { margin-top: 16px; }
	@media (max-width: 680px) {
		.bar .spacer { display: none; }
		.bar .primary { width: 100%; }
	}
	.spacer {
		flex: 1;
	}
	@media (max-width: 760px) {
		table, tbody { display: block; }
		tr { display: grid; grid-template-columns: 18px minmax(0,1fr) auto; gap: 6px 8px; align-items: center; padding: 12px 0; border-top: 1px solid var(--line); }
		td { padding: 0; border: 0; }
		td:nth-child(2) { grid-column: 2 / -1; }
		td:nth-child(3) { grid-column: 2 / -1; }
		td.num { grid-column: 2; text-align: left; }
		.bar { justify-content: space-between; }
	}
</style>
