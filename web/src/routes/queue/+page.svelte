<script>
	import { page } from '$app/state';
	import { onMount, tick } from 'svelte';
	import { get, post } from '#lib/api.js';
	import { bytes, ago } from '#lib/format.js';
	import Share from '#lib/Share.svelte';
	import { status, refreshStatus } from '#lib/status.svelte.js';
	import FitBadge from '#lib/FitBadge.svelte';

	let items = $state([]);
	let error = $state('');
	let open = $state(null); // expanded item id
	let detail = $state(null);
	let notes = $state({}); // per-item action results
	let filter = $state('current');
	let grouped = $state(false);
	let tidy = $state([]); // proposals from /api/tidy
	let showTidy = $state(false);
	let tidyPick = $state({}); // id -> { drop, archive } ticked
	let tidyNote = $state('');
	const phaseText = { torrent: "fetching from peers", starting: 'starting…', checking: 'checking the partial file…', downloading: 'downloading' };

	async function loadTidy() {
		try {
			tidy = (await get('/api/tidy')) ?? [];
			for (const t of tidy) {
				tidyPick[t.id] ??= { drop: !!t.drop, archive: !!t.archive, addons: {} };
				// add-ons are offered, not ticked: leaving one out may have been the point
				for (const a of t.addons ?? []) tidyPick[t.id].addons[a.kind] ??= { on: false, sel: a.sel };
			}
		} catch {
			tidy = [];
		}
	}
	async function dismiss(t, rule) {
		try {
			await post('/api/tidy', { items: [{ id: t.id, dismiss: [rule] }] });
			await loadTidy();
		} catch (e) {
			tidyNote = e.message;
		}
	}
	async function applyTidy() {
		tidyNote = '…';
		try {
			const items = tidy.map((t) => ({
				id: t.id,
				drop: !!tidyPick[t.id]?.drop,
				archive: !!tidyPick[t.id]?.archive,
				addons: Object.fromEntries(
					Object.entries(tidyPick[t.id]?.addons ?? {})
						.filter(([, a]) => a.on)
						.map(([k, a]) => [k, a.sel])
				)
			}));
			const r = await post('/api/tidy', { items });
			tidyNote = `Dropped ${plural(r.dropped_files, 'file')}, added ${plural(r.added_files, 'file')}, marked ${plural(r.archived, 'item')} archive only.`;
			showTidy = false;
			await load();
			await loadTidy();
			refreshStatus();
		} catch (e) {
			tidyNote = e.message;
		}
	}
	const byId = $derived(Object.fromEntries(items.map((i) => [i.id, i])));
	let editing = $state(null); // model correction form for the open item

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
		const item = Number(page.url.searchParams.get('item'));
		if (Number.isSafeInteger(item) && item > 0) open = item;
		load().then(async () => {
			if (!open) return;
			await tick();
			document.getElementById('item-' + open)?.scrollIntoView({ block: 'start' });
		});
		loadTidy();
		const t = setInterval(load, 2000);
		return () => clearInterval(t);
	});

	let selected = $state([]);
 let busy = $state(false);
 const targets = $derived(shown.filter(i => selected.includes(i.id)));
 async function bulk(action) {
  const picks = targets.filter(i => action === 'retry' ? ['failed','cancelled'].includes(i.status) : action === 'verify' ? i.done_files > 0 : true);
  busy = true;
  try {
   for (const it of picks) await act(it, action, false);
   selected = [];
   await load();
   await refreshStatus();
  } finally { busy = false; }
 }
 async function act(it, action, reload = true) {
		notes[it.id] = '…';
		try {
			const r = await post(`/api/items/${it.id}/${action}`);
			if (action === 'verify') {
				notes[it.id] = r.bad?.length ? `${plural(r.bad.length, 'file')} failed verification: ${r.bad.join(', ')}` : `all ${r.checked} files verified`;
			} else {
				notes[it.id] = '';
			}
			if (!reload) return;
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
		editing = null;
		detail = open != null ? await get(`/api/items/${open}`) : null;
	}

	function editModel(it) {
		const m = it.model ?? {};
		editing = {
			model: m.name ?? it.repo,
			family: m.family ?? '',
			relation: m.relation ?? 'original',
			params: m.params_total ? +(m.params_total / 1e9).toFixed(2) : '',
			active: m.params_active ? +(m.params_active / 1e9).toFixed(2) : '',
			moe: !!m.moe
		};
	}
	async function saveModel(it) {
		notes[it.id] = '…';
		try {
			await post(`/api/repos/${it.repo_id}/model`, {
				model: editing.model,
				family: editing.family,
				relation: editing.relation,
				params_total: Math.round((Number(editing.params) || 0) * 1e9),
				params_active: Math.round((Number(editing.active) || 0) * 1e9),
				moe: editing.moe
			});
			editing = null;
			notes[it.id] = '';
			await load();
		} catch (e) {
			notes[it.id] = e.message;
		}
	}
	const RELATIONS = ['original', 'quantized', 'finetune', 'merge', 'adapter', 'derivative'];
	const relationText = { quantized: 'quantized from', finetune: 'finetune of', merge: 'merge of', adapter: 'adapter for', derivative: 'modified from' };

	const active = (i) => i.status === 'queued' || i.status === 'running';
	const filtered = $derived(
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

	// Grouped by the model a repo is a form of (server-side lineage walk): originals, then
	// quants that run them, then derivatives each followed by their own quants.
	const groupOf = (i) => i.group?.key || `repo:${i.repo}`;
	const groupName = (i) => i.group?.name || i.title;
	const shown = $derived(
		grouped
			? [...filtered].sort(
					(a, b) =>
						groupName(a).localeCompare(groupName(b)) ||
						groupOf(a).localeCompare(groupOf(b)) ||
						(a.group?.order ?? '').localeCompare(b.group?.order ?? '') ||
						a.id - b.id
				)
			: filter === 'active' ? [...filtered].sort((a,b) => a.source.localeCompare(b.source) || Number(a.paused) - Number(b.paused) || (a.queue_pos ?? 0) - (b.queue_pos ?? 0)) : filtered
	);
	const groupSize = $derived.by(() => {
		const g = {};
		for (const i of shown) {
			const k = groupOf(i);
			g[k] = g[k] ?? { n: 0, bytes: 0 };
			g[k].n++;
			g[k].bytes += i.total_bytes;
		}
		return g;
	});
	const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;

	// Copy the list as shown (filter applied), always grouped by model, for pasting elsewhere.
	let copyAs = $state('markdown');
	let copied = $state('');
	function libraryText(fmt) {
		const list = [...filtered].sort(
			(a, b) =>
				(a.group?.name ?? a.title).localeCompare(b.group?.name ?? b.title) ||
				(a.group?.order ?? '').localeCompare(b.group?.order ?? '') ||
				a.id - b.id
		);
		if (fmt === 'repos') return list.map((i) => `${i.repo}@${i.revision}`).join('\n');
		const out = [`# Model library (${plural(list.length, 'item')}, ${bytes(list.reduce((n, i) => n + i.total_bytes, 0))})`];
		let last = null;
		for (const i of list) {
			const g = i.group?.name ?? i.title;
			if (g !== last) {
				out.push('', `## ${g}`, '');
				last = g;
			}
			const notes = [i.summary, bytes(i.total_bytes)];
			if (i.status !== 'done') notes.push(i.status);
			if (i.archive_only) notes.push('archive only');
			out.push(`- [${i.repo}](${i.page}) \`${i.revision.slice(0, 12)}\`: ${notes.filter(Boolean).join(' · ')}`);
		}
		return out.join('\n') + '\n';
	}
	async function copyLibrary() {
		let text;
		if (copyAs === 'json') {
			// in full from the server: every file of every item shown, grouped into components
			const shownIds = new Set(filtered.map((i) => i.id));
			let all;
			try {
				all = await get('/api/library');
			} catch (e) {
				error = e.message;
				return;
			}
			const list = all.filter((i) => shownIds.has(i.id));
			text = JSON.stringify(
				{
					exported_at: new Date().toISOString(),
					items: list.length,
					bytes: list.reduce((n, i) => n + i.bytes, 0),
					run: list.filter((i) => i.purpose === 'run').length,
					archive: list.filter((i) => i.purpose === 'archive').length,
					library: list
				},
				null,
				2
			);
		} else {
			text = libraryText(copyAs);
		}
		try {
			await navigator.clipboard.writeText(text);
		} catch {
			// no clipboard permission: fall back to a selected textarea
			const t = document.createElement('textarea');
			t.value = text;
			document.body.append(t);
			t.select();
			document.execCommand('copy');
			t.remove();
		}
		copied = `Copied ${plural(filtered.length, 'item')}`;
		setTimeout(() => (copied = ''), 2500);
	}
	const TIER = ['original', 'quant', 'derivative'];
	// a derivative's own quants sit indented under it
	const nested = (i) => i.group?.tier === 2 && Number((i.group.order ?? '').split('|')[2] ?? 0) > 0;

	// What is left to fetch, and how long that takes at the current speed.
	const queue = $derived.by(() => {
		const a = items.filter(active);
		const left = a.reduce((t, i) => t + Math.max(i.total_bytes - i.done_bytes - (i.in_flight ?? 0), 0), 0);
		const speed = a.reduce((t, i) => t + (i.speed ?? 0), 0);
		const running = a.filter((i) => i.status === 'running');
		return { count: a.length, left, speed, eta: speed > 0 ? left / speed : 0, running };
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

	function hubType(it) {
		return it.repo_type === 'dataset' ? 'dataset' : 'model';
	}
	function revHref(it) {
		if (it.source !== 'hf') return it.page || null;
		return `https://huggingface.co/${it.repo_type === 'dataset' ? 'datasets/' : ''}${it.repo}/tree/${it.revision}`;
	}
	function editHref(it) {
		return `/hf?type=${hubType(it)}&repo=${encodeURIComponent(it.repo)}&ref=${it.revision}&item=${it.id}`;
	}
	function updateHref(it) {
		if (it.source === 'hf') return `/hf?type=${hubType(it)}&repo=${encodeURIComponent(it.repo)}&ref=${it.latest_revision}`;
		return `/civitai?id=${it.repo}`;
	}
	function followText(it) {
		if (!it.checked_at) return it.status === 'done' ? 'updates: first check soon' : 'updates: checked after download';
		const s = (new Date(it.checked_at).getTime() + 6 * 3600e3 - Date.now()) / 1000;
		return `updates checked ${ago(it.checked_at)}, next ${s > 60 ? `in ${duration(s)}` : 'soon'}`;
	}
</script>

{#each status.data?.seeds ?? [] as seed (seed.id)}
	<div class="row">
		<strong>Seeding {seed.name}</strong>
		<span>{bytes(seed.uploaded)} uploaded · ratio {(seed.uploaded / seed.size).toFixed(2)}</span>
		<button onclick={async () => {
			try { await post('/api/seeds/' + seed.id + '/stop'); await refreshStatus(); }
			catch (e) { error = e.message; }
		}}>Stop seeding</button>
	</div>
{/each}
<div class="row title">
	<h1>Queue</h1>
	{#if queue.count}
		<span class="muted">
			{queue.count} to fetch · {bytes(queue.left)} left{#if queue.speed}{` · about ${duration(queue.eta)} at ${bytes(queue.speed)}/s`}{/if}
		</span>
	{/if}
</div>
{#if queue.running.length}
	<section class="downloads" aria-label="Active downloads">
		{#each queue.running as it (it.id)}
			<article>
				<strong>{it.source === 'hf' ? 'Hugging Face' : 'Civitai'}</strong>
				<span class="name">{it.title}</span>
				<div class="meter"><span style:width={progress(it) * 100 + '%'}></span></div>
				<span class="right">{(progress(it) * 100).toFixed(1)}%</span>
				<span class="right muted">{it.speed ? bytes(it.speed) + '/s' : phaseText[it.phase] ?? 'starting'}</span>
			</article>
		{/each}
	</section>
{/if}
<div class="row head">
	{#if tidy.length}
		<button onclick={() => (showTidy = !showTidy)} title="Bring items queued by older versions in line with today's pick rules">Tidy ({tidy.length})</button>
	{/if}
	<span class="spacer"></span>
	{#if clearable.length}
		<button onclick={clearCancelled} title="Forget cancelled items that have nothing downloaded; their partial files are cleared">Clear cancelled ({clearable.length})</button>
	{/if}
	<span class="copy">
		<button onclick={copyLibrary} disabled={!filtered.length} title="Copy the items shown, grouped by model">{copied || 'Copy list'}</button>
		<select bind:value={copyAs} aria-label="Copy as">
			<option value="markdown">as Markdown</option>
			<option value="repos">as repo@revision lines</option>
			<option value="json">as JSON, file by file</option>
		</select>
	</span>
	<label class="small"><input type="checkbox" bind:checked={grouped} /> group by model</label>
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
{#if shown.length}
 <div class="row bulk small">
  <label><input type="checkbox" disabled={busy} checked={targets.length === shown.length} onchange={e => selected = e.currentTarget.checked ? shown.map(i => i.id) : []} /> Select visible</label>
  {#if targets.length}
   <span>{targets.length} selected</span>
   <button disabled={busy || !targets.some(i => i.done_files)} onclick={() => bulk('verify')}>Verify downloaded</button>
   <button disabled={busy || !targets.some(i => ['failed','cancelled'].includes(i.status))} onclick={() => bulk('retry')}>Retry stopped</button>
   <button disabled={busy} onclick={() => bulk('archive')}>Archive only</button>
   <button disabled={busy} onclick={() => bulk('unarchive')}>Check fit</button>
  {/if}
 </div>
{/if}
{#if tidyNote}<p class="muted">{tidyNote}</p>{/if}

{#if showTidy}
	<div class="card tidy">
		<p>
			Items queued by older versions, against today's pick rules. Nothing changes until you apply;
			finished files are never touched.
		</p>
		{#each tidy as t (t.id)}
			<div class="tidyrow">
				<strong>{byId[t.id]?.title ?? t.repo}</strong> <span class="muted small">item {t.id}, {t.status}</span>
				{#if t.drop}
					<label class="small">
						<input type="checkbox" bind:checked={tidyPick[t.id].drop} />
						drop {plural(Object.keys(t.drop).length, 'file')}, {bytes(t.drop_bytes)}
					</label>
					<button class="small" onclick={() => dismiss(t, 'drop')} title="Stop proposing this">dismiss</button>
					<details class="small">
						<summary>which</summary>
						<ul>{#each Object.entries(t.drop).sort() as [path, why] (path)}<li><code>{path}</code>: {why}</li>{/each}</ul>
					</details>
				{/if}
				{#if t.archive}
					<label class="small" title={t.archive}>
						<input type="checkbox" bind:checked={tidyPick[t.id].archive} />
						mark archive only <span class="muted">({t.archive})</span>
					</label>
					<button class="small" onclick={() => dismiss(t, 'archive')} title="Stop proposing this">dismiss</button>
				{/if}
				{#each t.addons ?? [] as a (a.kind)}
					<span class="small addon">
						<label title={a.text}>
							<input type="checkbox" bind:checked={tidyPick[t.id].addons[a.kind].on} />
							add {a.kind}
						</label>
						<select bind:value={tidyPick[t.id].addons[a.kind].sel} aria-label="{a.kind} precision">
							{#each a.variants as v (v.label)}<option value={v.label}>{v.label} · {bytes(v.bytes)}</option>{/each}
						</select>
						<span class="muted">{a.text}</span>
						<button class="small" onclick={() => dismiss(t, `addon:${a.kind}`)} title="Stop proposing this add-on for this item">dismiss</button>
					</span>
				{/each}
			</div>
		{/each}
		<p class="row"><button class="primary" onclick={applyTidy}>Apply ticked</button> <button onclick={() => (showTidy = false)}>Close</button></p>
	</div>
{/if}

{#if !shown.length}
	<p class="muted">{items.length ? 'Nothing matches the filter.' : 'Nothing queued yet. Search for something to archive.'}</p>
{:else}
	<div class="scroll"><table>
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
			{#each shown as it, idx (it.id)}
				{#if grouped && (idx === 0 || groupOf(shown[idx - 1]) !== groupOf(it))}
					<tr class="group">
						<td colspan="5">
							<strong>{groupName(it)}</strong>
							<span class="muted small">
								{plural(groupSize[groupOf(it)].n, 'item')} · {bytes(groupSize[groupOf(it)].bytes)}
							</span>
						</td>
					</tr>
				{/if}
				<tr id="item-{it.id}">
					<td class:nested={grouped && nested(it)}>
						<input type="checkbox" aria-label={`Select ${it.title}`} value={it.id} bind:group={selected} disabled={busy} />
      {#if grouped}<span class="tier t{it.group?.tier ?? 1}">{TIER[it.group?.tier ?? 1]}</span>{/if}
						<button class="link" onclick={() => toggle(it)}>{it.title}</button>
						<div class="pick">{it.summary}</div>
						{#if it.parent}
							<div class="muted small">
								{relationText[it.model.relation] ?? it.model.relation} {it.parent} ·
								{#if it.parent_archived}<span title="The parent model is in the list too">parent archived</span>
								{:else}parent not archived <a href="/hf?repo={encodeURIComponent(it.parent)}" title="Open the parent model with the usual pick made">add it</a>{/if}
							</div>
						{/if}
						<div class="muted small">
							<span class="chip">{it.kind}</span>
							{#if it.archive_only}<span class="chip" title="Kept for the archive, not judged as runnable">archive only</span>{/if}
							{#if it.owner_role !== 'community'}<span class="chip" title="{it.owner} is a known {it.owner_role}">{it.owner_role}</span>{/if}
							{#if revHref(it)}<a class="mono" href={revHref(it)} target="_blank" rel="noreferrer noopener" title="This revision upstream">{it.revision.slice(0, 12)}</a>{:else}<span class="mono">{it.revision.slice(0, 12)}</span>{/if}
							· {ago(it.created_at)}
							{#if it.follow}· {followText(it)}{/if}
							{#if hasUpdate(it)}
								· <a href={updateHref(it)}>newer revision available</a>
							{/if}
						</div>
					</td>
					<td>
						<span class="status {it.status}">{it.status === 'queued' && it.paused ? 'paused' : it.status}</span>
						{#if it.corrupt}<span class="err">Failed integrity check</span>{:else if it.status === 'done'}<span class="verified" title="Every file matched the hash its source publishes">✓ verified</span>{/if}
						{#if it.status === 'queued' && !it.paused}
							<div class="muted small">#{it.queue_pos} in {it.source === 'hf' ? 'Hugging Face' : 'Civitai'} queue{#if it.done_bytes > 0}{` · ${(progress(it) * 100).toFixed(1)}% already here`}{/if}</div>
						{:else if it.status === 'running' || (it.status !== 'done' && it.done_bytes > 0)}
							<div class="prog"><span style="width:{progress(it) * 100}%"></span></div>
							<div class="muted small">
								{(progress(it) * 100).toFixed(1)}%{#if it.speed}{` · ${bytes(it.speed)}/s`}{:else if it.phase && it.phase !== 'downloading'}{` · ${phaseText[it.phase]}`}{/if}
							</div>
						{/if}
						{#if it.error}<div class="err small">{it.error}</div>{/if}
					</td>
					<td class="num">
						{bytes(it.total_bytes)}
						<div class="muted small">{it.repo_files ? `${it.file_count} of ${it.repo_files} files` : `${it.file_count} files`}</div>
					</td>
					<td>{#if it.archive_only}<span class="chip" title="Kept to have it, not judged against your machines">archive</span>{:else}<FitBadge fit={it.fit} compact />{/if}</td>
					<td class="actions"><div class="row">
						{#if it.source === 'hf'}<a class="button" href={editHref(it)} title="Change which files of this revision are fetched">Edit files</a>{/if}
						{#if active(it)}
							<button onclick={() => act(it, it.paused ? 'resume' : 'pause')}>{it.paused ? 'Resume' : 'Pause'}</button>
       <button onclick={() => act(it, 'cancel')}>Cancel</button>
       {#if it.status === 'queued'}
        <select aria-label="Priority" value={it.priority || 0} onchange={e => act(it, ['low','normal','high'][Number(e.currentTarget.value)+1])}>
         <option value={1}>High</option><option value={0}>Normal</option><option value={-1}>Low</option>
        </select>
        {#if !it.paused}
         <button title="Earlier within this priority" onclick={() => act(it,'up')}>↑</button>
         <button title="Later within this priority" onclick={() => act(it,'down')}>↓</button>
        {/if}
       {/if}
						{/if}
						{#if it.status === 'failed' || it.status === 'cancelled'}
							<button onclick={() => act(it, 'retry')}>Resume</button>
							{#if it.torrent}<button onclick={() => act(it, 'direct')}>Retry via Hub</button>{/if}
							{#if !it.done_files}<button onclick={() => act(it, 'remove')} title="Forget it; partial files are cleared">Remove</button>{/if}
						{/if}
						{#if it.status === 'done'}
							<button onclick={() => act(it, 'verify')} title="Re-read every file and check its hash">Verify</button>
						{/if}
						{#if notes[it.id]}<div class="small">{notes[it.id]}</div>{/if}
					</div></td>
				</tr>
				{#if open === it.id && detail}
					<tr class="detail">
						<td colspan="5">
       {#if detail.description}<p>{detail.description}</p>{/if}
       {#if detail.model?.architecture}<p>Architecture · {detail.model.architecture}</p>{/if}
       <div class="small row">
								<span title="Hardlinks with the upstream names; the bytes live once in store/, named by their SHA-256">Library: <code>library/{detail.dest}/</code></span>
								{#if it.page}<a href={it.page} target="_blank" rel="noreferrer noopener">upstream page ↗</a>{/if}
								<span class="spacer"></span>
								{#if it.status === 'done'}
									<button onclick={() => act(it, 'check')} title="Ask upstream for the latest revision now">Check for update now</button>
								{/if}
								<label title="Kept for the archive; not judged against your machines">
									<input type="checkbox" checked={it.archive_only} onchange={(e) => act(it, e.currentTarget.checked ? 'archive' : 'unarchive')} />
									archive only
								</label>
								<label title="Check upstream every 6 h and offer newer revisions">
									<input type="checkbox" checked={it.follow} onchange={(e) => act(it, e.currentTarget.checked ? 'follow' : 'unfollow')} />
									tell me about updates
								</label>
							</div>
							<div class="small row model">
								{#if editing}
									<label>model <input type="text" bind:value={editing.model} size="30" /></label>
									<label>family <input type="text" bind:value={editing.family} size="12" /></label>
									<label>is
										<select bind:value={editing.relation}>{#each RELATIONS as r}<option value={r}>{r}</option>{/each}</select>
									</label>
									<label>params (B) <input type="number" step="0.1" min="0" bind:value={editing.params} style="width:5rem" /></label>
									<label>active (B) <input type="number" step="0.1" min="0" bind:value={editing.active} style="width:5rem" /></label>
									<label><input type="checkbox" bind:checked={editing.moe} /> mixture of experts</label>
									<button onclick={() => saveModel(it)}>Save</button>
									<button onclick={() => (editing = null)}>Cancel</button>
								{:else}
									<span>
										Model: <strong>{it.model?.name ?? it.repo}</strong>
										{#if it.model}
											· {it.model.family || 'no family'} · {it.model.relation}
											{#if it.model.params_total} · {(it.model.params_total / 1e9).toFixed(1)}B params{/if}
											{#if it.model.params_active} ({(it.model.params_active / 1e9).toFixed(1)}B active){/if}
											{#if it.model.moe} · MoE{/if}
											{#if it.model.license} · {it.model.license}{/if}
											{#if it.model.edited} · <span title="Corrected by hand; upstream guesses no longer change it">edited</span>{/if}
										{/if}
									</span>
									<button onclick={() => editModel(it)} title="Correct what the catalog guessed about the model behind this repo">Correct</button>
								{/if}
							</div>
							{#if !it.archive_only && it.fit?.badges?.length}<div class="small"><FitBadge fit={it.fit} /></div>{/if}
							<table>
								<tbody>
									{#each detail.files as f (f.path)}
										<tr>
											<td class="mono">{f.path}</td>
											<td>{f.corrupt ? 'Failed integrity check' : f.status === 'done' ? '✓ verified' : f.status}{#if f.transport} · {f.transport}{/if}
											{#if !f.corrupt && status.data?.torrents && it.source === 'hf' && !it.gated && it.status === 'done' && f.sha256 && f.sha256 === f.blob}
												<Share item={it} file={f} />
											{/if}
											{#if f.error}<span class="err"> {f.error}</span>{/if}</td>
											<td class="num">{bytes(f.size)}</td>
											<td class="mono muted" title={f.blob ? `store/${f.blob.slice(0, 2)}/${f.blob}` : 'hash published upstream'}>{(f.blob || f.sha256 || f.git_oid || '').slice(0, 12)}</td>
										</tr>
									{/each}
								</tbody>
							</table>
						</td>
					</tr>
				{/if}
			{/each}
		</tbody>
	</table></div>
{/if}

<style>
 .bulk {margin-block: .8rem;}
	h1 { margin: 0; }
	.title { margin-bottom: 16px; gap: 4px 16px; }
	.downloads { margin-bottom: 1rem; border-top: 1px solid var(--line); }
	.downloads article {
		display: grid;
		grid-template-columns: 8rem minmax(0,1fr) 20% 4rem 12rem;
		align-items: center;
		gap: .8rem;
		padding: .55rem .7rem;
		border-bottom: 1px solid var(--line);
	}
	.name { overflow-wrap: anywhere; }
	.right { text-align: right; }
	@media (max-width: 760px) {
		.downloads article { grid-template-columns: minmax(0,1fr) 56px 108px; gap: 6px 8px; padding: 12px 0; }
		.name { grid-column: 2 / 4; text-align: right; }
		.downloads .right { font-size: .86rem; }
		.downloads strong { grid-column: 1; overflow-wrap: anywhere; }
	}
	.scroll > table { min-width: 830px; }
	tr[id] { scroll-margin-top: 1rem; }
	.spacer {
		flex: 1;
	}
	.small {
		font-size: 0.82rem;
	}
	button.link, button.link:hover {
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
		min-width: 170px; max-width: 260px;
	}
	.actions .row { gap: 6px; }
	.actions .button, .actions button { display: inline-flex; align-items: center; min-height: 30px; line-height: 1.4; }
	button.link { min-height: 0; }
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
		margin-block: 16px; gap: 12px;
	}
	a.button {
		display: inline-block;
		font-size: 0.82rem;
		padding: 0.2rem 0.5rem;
		border-radius: var(--control-radius);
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
	td.nested {
		padding-left: 2rem;
	}
	.tier {
		font-size: 0.72rem;
		text-transform: uppercase;
		letter-spacing: 0.04em;
		color: var(--muted);
		margin-right: 0.4rem;
	}
	.tier.t2 {
		color: var(--mid);
	}
	tr.group > td {
		padding-top: 1rem;
		border-bottom: 2px solid var(--line);
	}
	.tidy {
		margin-bottom: 1rem;
	}
	.tidyrow {
		padding: 0.4rem 0;
		border-bottom: 1px solid var(--line);
		display: flex;
		flex-wrap: wrap;
		gap: 0.3rem 1rem;
		align-items: baseline;
	}
	.copy {
		display: inline-flex;
		gap: 0.3rem;
	}
	.addon {
		display: inline-flex;
		gap: 0.4rem;
		align-items: baseline;
		flex-wrap: wrap;
	}
	.tidyrow details {
		flex-basis: 100%;
	}
	.model {
		margin: 0.5rem 0;
		gap: 0.6rem;
		flex-wrap: wrap;
	}
	td.mono {
		word-break: break-all;
	}
	@media (max-width: 880px) {
		.scroll > table, .scroll > table > tbody { display: block; min-width: 0; }
		.scroll > table > thead { position: absolute; clip-path: inset(50%); width: 1px; height: 1px; overflow: hidden; }
		.scroll > table > tbody > tr {
			display: grid;
			grid-template-columns: minmax(0, 1fr) auto;
			padding: 16px 0; gap: 8px 12px;
			border-top: 1px solid var(--line);
		}
		.scroll > table > tbody > tr > td {
			grid-column: 1 / -1;
			min-width: 0;
			max-width: none;
			border: 0;
			padding: 0;
		}
		.scroll > table > tbody > tr[id] > td:nth-child(2) { grid-column: 1; }
		.scroll > table > tbody > tr[id] > td.num { grid-column: 2; }
		.detail > td { overflow-x: auto; }
		tr[id] > td:nth-child(4):not(:has(*)) { display: none; }
		.detail table, .detail tbody { display: block; }
		.detail table tr { display: flex; flex-wrap: wrap; gap: 6px 12px; padding: 10px 0; border-top: 1px solid var(--line); }
		.detail table td { border: 0; padding: 0; }
		.detail table td:first-child { width: 100%; }
		.actions button, a.button { padding: .45rem .75rem; line-height: 1.5; }
		.head .spacer { display: none; }
		.head { justify-content: space-between; gap: 8px; }
		.head .copy { width: 100%; gap: 8px; }
		.copy select { flex: 1; }
		.head select { max-width: 100%; }
	}
</style>
