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
	let filter = $state('current');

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
			if (action === 'remove' && open === it.id) open = null;
			await load();
			refreshStatus();
		} catch (e) {
			notes[it.id] = e.message;
		}
	}

	const clearable = $derived(items.filter((i) => i.status === 'cancelled' && !i.done_files));
	async function clearCancelled() {
		for (const it of clearable) await act(it, 'remove');
	}

	async function toggle(it) {
		open = open === it.id ? null : it.id;
		detail = open != null ? await get(`/api/items/${open}`) : null;
	}

	const active = (i) => i.status === 'queued' || i.status === 'running';
	const shown = $derived(
		filter === 'current'
			? items.filter((i) => i.status !== 'cancelled')
			: filter === 'all'
				? items
				: filter === 'active'
					? items.filter(active)
					: filter === 'updates'
						? items.filter(hasUpdate)
						: items.filter((i) => i.status === filter)
	);

	// What is left to fetch, and how long that takes at the current speed.
	const queue = $derived.by(() => {
		const a = items.filter(active);
		const left = a.reduce((t, i) => t + Math.max(i.total_bytes - i.done_bytes - (i.in_flight ?? 0), 0), 0);
		const speed = a.reduce((t, i) => t + (i.speed ?? 0), 0);
		return { count: a.length, left, speed, eta: speed > 0 ? left / speed : 0 };
	});

	function duration(s) {
		if (!s) return '';
		const h = Math.floor(s / 3600);
		const m = Math.round((s % 3600) / 60);
		return h ? `${h} h ${m} min` : `${m} min`;
	}

	function hasUpdate(it) {
		return it.latest_revision && it.latest_revision !== it.revision;
	}

	function progress(it) {
		if (!it.total_bytes) return 0;
		return Math.min((it.done_bytes + (it.in_flight ?? 0)) / it.total_bytes, 1);
	}

	const meta = (it) => (typeof it.meta === 'string' ? JSON.parse(it.meta) : it.meta) ?? {};

	function hubType(it) {
		return it.repo_type === 'dataset' ? 'dataset' : 'model';
	}
	function revHref(it) {
		if (it.source !== 'hf') return meta(it).page ?? null;
		return `https://huggingface.co/${it.repo_type === 'dataset' ? 'datasets/' : ''}${it.repo}/tree/${it.revision}`;
	}
	function editHref(it) {
		return `/hf?type=${hubType(it)}&repo=${encodeURIComponent(it.repo)}&ref=${it.revision}&item=${it.id}`;
	}
	function updateHref(it) {
		if (it.source === 'hf') return `/hf?type=${hubType(it)}&repo=${encodeURIComponent(it.repo)}&ref=${it.latest_revision}`;
		return `/civitai?id=${it.repo}`;
	}
	function nextCheck(it) {
		if (!it.checked_at) return 'after it finishes';
		const s = (new Date(it.checked_at).getTime() + 6 * 3600e3 - Date.now()) / 1000;
		return s > 60 ? `in ${duration(s)}` : 'soon';
	}
</script>

<div class="row head">
	<h1>Queue &amp; library</h1>
	{#if queue.count}
		<span class="muted">
			{queue.count} to fetch · {bytes(queue.left)} left{#if queue.speed} · about {duration(queue.eta)} at {bytes(queue.speed)}/s{/if}
		</span>
	{/if}
	<span class="spacer"></span>
	{#if clearable.length}
		<button onclick={clearCancelled} title="Forget cancelled items that have nothing downloaded; their partial files are cleared">Clear cancelled ({clearable.length})</button>
	{/if}
	<select bind:value={filter} aria-label="Filter">
		<option value="current">all but cancelled</option>
		<option value="active">queued and running</option>
		<option value="done">done</option>
		<option value="failed">failed</option>
		<option value="cancelled">cancelled</option>
		<option value="updates">updates available</option>
		<option value="all">everything</option>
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
				<th>Memory</th>
				<th></th>
			</tr>
		</thead>
		<tbody>
			{#each shown as it (it.id)}
				{@const fit = typeof it.fit === 'string' ? JSON.parse(it.fit) : it.fit}
				{@const m = meta(it)}
				<tr>
					<td>
						<button class="link" onclick={() => toggle(it)}>{it.title}</button>
						<div class="pick">{it.summary}</div>
						<div class="muted small">
							<span class="chip">{it.kind}</span>
							{#if revHref(it)}<a class="mono" href={revHref(it)} target="_blank" rel="noreferrer noopener" title="This revision upstream">{it.revision.slice(0, 12)}</a>{:else}<span class="mono">{it.revision.slice(0, 12)}</span>{/if}
							· {ago(it.created_at)}
							{#if it.follow}· updates checked {it.checked_at ? ago(it.checked_at) : 'not yet'}, next {nextCheck(it)}{/if}
							{#if hasUpdate(it)}
								· <a href={updateHref(it)}>newer revision available</a>
							{/if}
						</div>
					</td>
					<td>
						<span class="status {it.status}">{it.status}</span>
						{#if it.status === 'done'}<span class="verified" title="Every file matched the hash its source publishes">✓ verified</span>{/if}
						{#if active(it) || (it.status !== 'done' && it.done_bytes > 0)}
							<div class="prog"><span style="width:{progress(it) * 100}%"></span></div>
							<div class="muted small">
								{(progress(it) * 100).toFixed(1)}%{#if it.speed} · {bytes(it.speed)}/s{/if}
							</div>
						{/if}
						{#if it.error}<div class="err small">{it.error}</div>{/if}
					</td>
					<td class="num">
						{bytes(it.total_bytes)}
						<div class="muted small">{it.file_count}{#if m.repo_files} of {m.repo_files}{/if} files</div>
					</td>
					<td><FitBadge {fit} /></td>
					<td class="actions">
						{#if it.source === 'hf'}<a class="button" href={editHref(it)} title="Change which files of this revision are fetched">Edit files</a>{/if}
						{#if active(it)}
							<button onclick={() => act(it, 'cancel')}>Cancel</button>
						{/if}
						{#if it.status === 'failed' || it.status === 'cancelled'}
							<button onclick={() => act(it, 'retry')}>Resume</button>
							{#if !it.done_files}<button onclick={() => act(it, 'remove')} title="Forget it; partial files are cleared">Remove</button>{/if}
						{/if}
						{#if it.status === 'done'}
							<button onclick={() => act(it, 'verify')} title="Re-read every file and check its hash">Verify</button>
						{/if}
						{#if notes[it.id]}<div class="small">{notes[it.id]}</div>{/if}
					</td>
				</tr>
				{#if open === it.id && detail}
					<tr class="detail">
						<td colspan="5">
							<div class="small row">
								<span>Stored at <code>{detail.dest}/</code></span>
								{#if m.page}<a href={m.page} target="_blank" rel="noreferrer noopener">upstream page ↗</a>{/if}
								<span class="spacer"></span>
								{#if it.status === 'done'}
									<button onclick={() => act(it, 'check')} title="Ask upstream for the latest revision now">Check for update now</button>
								{/if}
								<label title="Check upstream every 6 h and offer newer revisions">
									<input type="checkbox" checked={it.follow} onchange={(e) => act(it, e.currentTarget.checked ? 'follow' : 'unfollow')} />
									tell me about updates
								</label>
							</div>
							<table>
								<tbody>
									{#each detail.files as f (f.path)}
										<tr>
											<td class="mono">{f.path}</td>
											<td>{f.status === 'done' ? '✓ verified' : f.status}{#if f.error}<span class="err"> {f.error}</span>{/if}</td>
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
	.pick {
		font-size: 0.85rem;
		margin: 0.1rem 0;
	}
	.verified {
		color: var(--good);
		font-size: 0.82rem;
		margin-left: 0.4rem;
	}
	.head {
		gap: 1rem;
	}
	a.button {
		display: inline-block;
		font-size: 0.82rem;
		padding: 0.2rem 0.5rem;
		border: 1px solid var(--line);
		border-radius: 4px;
		text-decoration: none;
		color: inherit;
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
