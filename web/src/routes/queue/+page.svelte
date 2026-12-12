<script>
	import { onMount } from 'svelte';
	import { get, post } from '#lib/api.js';
	import { bytes, ago } from '#lib/format.js';
	import { refreshStatus } from '#lib/status.svelte.js';
	import FitBadge from '#lib/FitBadge.svelte';

	let items = $state([]);
	let error = $state('');
	let open = $state(null); // expanded item id
	let detail = $state(null);
	let notes = $state({}); // per-item action results
	let filter = $state('all');

	async function load() {
		try {
			items = (await get('/api/items')) ?? [];
			error = '';
			if (open != null) detail = await get(`/api/items/${open}`);
		} catch (e) {
			error = e.message;
		}
	}

	onMount(() => {
		load();
		const t = setInterval(load, 2000);
		return () => clearInterval(t);
	});

	async function act(it, action) {
		notes[it.id] = '…';
		try {
			const r = await post(`/api/items/${it.id}/${action}`);
			if (action === 'verify') {
				notes[it.id] = r.bad?.length ? `${r.bad.length} file(s) fail verification: ${r.bad.join(', ')}` : `all ${r.checked} files verified`;
			} else {
				notes[it.id] = '';
			}
			await load();
			refreshStatus();
		} catch (e) {
			notes[it.id] = e.message;
		}
	}

	async function toggle(it) {
		open = open === it.id ? null : it.id;
		detail = open != null ? await get(`/api/items/${open}`) : null;
	}

	const shown = $derived(
		filter === 'all'
			? items
			: filter === 'active'
				? items.filter((i) => i.status === 'queued' || i.status === 'running')
				: filter === 'updates'
					? items.filter(hasUpdate)
					: items.filter((i) => i.status === filter)
	);

	function hasUpdate(it) {
		return it.latest_revision && it.latest_revision !== it.revision;
	}

	function progress(it) {
		if (!it.total_bytes) return 0;
		return Math.min((it.done_bytes + (it.in_flight ?? 0)) / it.total_bytes, 1);
	}

	function updateHref(it) {
		if (it.source === 'hf') {
			const type = it.repo_type === 'dataset' ? 'dataset' : 'model';
			return `/hf?type=${type}&repo=${encodeURIComponent(it.repo)}&ref=${it.latest_revision}`;
		}
		return `/civitai?id=${it.repo}`;
	}
</script>

<div class="row head">
	<h1>Queue &amp; library</h1>
	<span class="spacer"></span>
	<select bind:value={filter} aria-label="Filter">
		<option value="all">all</option>
		<option value="active">queued and running</option>
		<option value="done">done</option>
		<option value="failed">failed</option>
		<option value="cancelled">cancelled</option>
		<option value="updates">updates available</option>
	</select>
</div>

{#if error}<p class="err">{error}</p>{/if}

{#if !shown.length}
	<p class="muted">{items.length ? 'Nothing matches the filter.' : 'Nothing queued yet. Search for something to archive.'}</p>
{:else}
	<table>
		<thead>
			<tr>
				<th>Item</th>
				<th>Status</th>
				<th class="num">Size</th>
				<th>Run</th>
				<th></th>
			</tr>
		</thead>
		<tbody>
			{#each shown as it (it.id)}
				{@const fit = typeof it.fit === 'string' ? JSON.parse(it.fit) : it.fit}
				<tr>
					<td>
						<button class="link" onclick={() => toggle(it)}>{it.title}</button>
						<div class="muted small">
							<span class="chip">{it.kind}</span>
							{it.source} · <span class="mono">{it.revision.slice(0, 12)}</span>
							· {ago(it.created_at)} by {it.requested_by}
							{#if it.follow}· following{/if}
							{#if hasUpdate(it)}
								· <a href={updateHref(it)}>newer revision available</a>
							{/if}
						</div>
					</td>
					<td>
						<span class="status {it.status}">{it.status}</span>
						{#if it.status === 'running' || it.status === 'queued' || (it.status !== 'done' && it.done_bytes > 0)}
							<div class="prog"><span style="width:{progress(it) * 100}%"></span></div>
							<div class="muted small">
								{(progress(it) * 100).toFixed(1)}%{#if it.speed} · {bytes(it.speed)}/s{/if}
							</div>
						{/if}
						{#if it.error}<div class="err small">{it.error}</div>{/if}
					</td>
					<td class="num">{bytes(it.total_bytes)}<div class="muted small">{it.file_count} files</div></td>
					<td><FitBadge {fit} /></td>
					<td class="actions">
						{#if it.status === 'running' || it.status === 'queued'}
							<button onclick={() => act(it, 'cancel')}>Cancel</button>
						{/if}
						{#if it.status === 'failed' || it.status === 'cancelled'}
							<button onclick={() => act(it, 'retry')}>Resume</button>
						{/if}
						{#if it.status === 'done'}
							<button onclick={() => act(it, 'verify')} title="Re-read every file and check its hash">Verify</button>
							<button onclick={() => act(it, 'check')} title="Ask upstream for the latest revision now">Check</button>
						{/if}
						<button onclick={() => act(it, it.follow ? 'unfollow' : 'follow')}>{it.follow ? 'Unfollow' : 'Follow'}</button>
						{#if notes[it.id]}<div class="small">{notes[it.id]}</div>{/if}
					</td>
				</tr>
				{#if open === it.id && detail}
					<tr class="detail">
						<td colspan="5">
							<div class="small">
								<div>Stored at <code>{detail.dest}/</code></div>
								{#if detail.meta?.page}<div><a href={detail.meta.page} target="_blank" rel="noreferrer noopener">upstream page ↗</a></div>{/if}
							</div>
							<table>
								<tbody>
									{#each detail.files as f (f.path)}
										<tr>
											<td class="mono">{f.path}</td>
											<td>{f.status}{#if f.error}<span class="err"> {f.error}</span>{/if}</td>
											<td class="num">{bytes(f.size)}</td>
											<td class="mono muted">{(f.got_sha256 || f.sha256 || f.git_oid || '').slice(0, 12)}</td>
										</tr>
									{/each}
								</tbody>
							</table>
						</td>
					</tr>
				{/if}
			{/each}
		</tbody>
	</table>
{/if}

<style>
	h1 {
		font-size: 1.3rem;
		margin: 0.2rem 0 0.8rem;
	}
	.spacer {
		flex: 1;
	}
	.small {
		font-size: 0.82rem;
	}
	button.link {
		background: none;
		border: none;
		padding: 0;
		color: var(--accent);
		font-weight: 600;
		text-align: left;
	}
	.status {
		font-weight: 600;
	}
	.status.done {
		color: var(--good);
	}
	.status.failed {
		color: var(--bad);
	}
	.status.running {
		color: var(--accent);
	}
	.status.cancelled {
		color: var(--muted);
	}
	.prog {
		width: 140px;
		height: 6px;
		background: var(--line);
		border-radius: 3px;
		overflow: hidden;
		margin-top: 0.25rem;
	}
	.prog span {
		display: block;
		height: 100%;
		background: var(--accent);
	}
	.actions {
		white-space: nowrap;
	}
	.actions button {
		font-size: 0.82rem;
		padding: 0.2rem 0.5rem;
	}
	tr.detail > td {
		background: var(--card);
	}
	td.mono {
		word-break: break-all;
	}
</style>
