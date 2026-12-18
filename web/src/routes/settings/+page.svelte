<script>
	import { onMount } from 'svelte';
	import { get, post } from '#lib/api.js';
	import { status, refreshStatus } from '#lib/status.svelte.js';

	const GiB = 2 ** 30;
	let rows = $state([]);
	let error = $state('');
	let saved = $state('');

	async function load() {
		try {
			rows = ((await get('/api/targets')) ?? []).map((t) => ({ ...t, vram: t.vram_bytes / GiB, ram: t.ram_bytes / GiB }));
			error = '';
		} catch (e) {
			error = e.message;
		}
	}
	const server = $derived(status.data);
 let bandwidth = $state(0);
 let days = $state(0);
 let policyNote = $state('');
 onMount(() => {
  load();
  refreshStatus().then(() => {
   bandwidth = server?.scan?.download_mib ?? 0;
   days = server?.scan?.scan_days ?? 0;
  });
 });
 async function savePolicy(e) {
  e.preventDefault();
  try {
   await post('/api/policy', {download_mib: bandwidth, scan_days: days});
   await refreshStatus();
   policyNote = 'Saved.';
  } catch(e) { policyNote = e.message; }
 }

	async function save(r) {
		saved = '';
		try {
			await post('/api/targets', { id: r.id ?? 0, name: r.name.trim(), vram_bytes: Math.round(r.vram * GiB), ram_bytes: Math.round(r.ram * GiB) });
			saved = `Saved ${r.name}.`;
			await load();
			refreshStatus();
		} catch (e) {
			error = e.message;
		}
	}
	async function remove(r) {
		if (!r.id) {
			rows = rows.filter((x) => x !== r);
			return;
		}
		try {
			await post(`/api/targets/${r.id}/delete`);
			await load();
			refreshStatus();
		} catch (e) {
			error = e.message;
		}
	}
	function add() {
		rows = [...rows, { name: '', vram: 8, ram: 32 }];
	}
</script>

<h1>Settings</h1>
{#if server}
 <p>ModelVault <strong>{server.version}</strong> · Mirror {server.mirror ? 'enabled at /mirror' : 'disabled'} · Torrents {server.torrents ? 'enabled' : 'disabled'}</p>
 {#if server.torrents}
  <p class="muted">{server.witness_count} trusted witnesses · TRACE blocking {server.block_trace ? 'on' : 'off'} · {server.seeds?.length ?? 0} of 5 seeds · TCP/UDP 52731</p>
  <p class="muted">Uploads share 20 MB/s, unlimited from 01:00 to 07:00 server time.</p>
 {/if}
{/if}
<section>
 <h2>Downloads and integrity</h2>
 <form class="row" onsubmit={savePolicy}>
  <label>Download limit (MiB/s) <input type="number" required min="0" max="10000" bind:value={bandwidth} /></label>
  <label>Scan every (days) <input type="number" required min="0" max="365" bind:value={days} /></label>
  <button disabled={!server?.scan}>Save</button><span role="status">{policyNote}</span>
 </form>
 <p class="muted small">Zero means unlimited downloads or manual scans. The limit is shared across downloads. <a href="/archive">View integrity results</a></p>
</section>
<h2>Machines</h2>
<p class="muted">The GPU with the most memory determines the recommended size.</p>

{#if error}<p class="err">{error}</p>{/if}

<div class="scroll"><table>
	<thead>
		<tr><th>Name</th><th class="num">VRAM (GiB)</th><th class="num">System RAM (GiB)</th><th></th></tr>
	</thead>
	<tbody>
		{#each rows as r, i (r.id ?? `new${i}`)}
			<tr>
				<td><label><span>Machine name</span><input type="text" bind:value={r.name} placeholder="RTX 4090" aria-label="Name" /></label></td>
				<td class="num"><label><span>VRAM (GiB)</span><input type="number" min="0" step="1" bind:value={r.vram} aria-label="Graphics memory in GiB" /></label></td>
				<td class="num"><label><span>System RAM (GiB)</span><input type="number" min="1" step="1" bind:value={r.ram} aria-label="System RAM in GiB" /></label></td>
				<td><div class="row">
					<button class="primary" onclick={() => save(r)} disabled={!r.name.trim() || !(r.ram > 0)}>Save</button>
					<button onclick={() => remove(r)}>Remove</button>
				</div></td>
			</tr>
		{/each}
	</tbody>
</table></div>
<p class="row add"><button onclick={add}>Add a machine</button> {#if saved}<span class="muted">{saved}</span>{/if}</p>

<style>
 section { margin-block: 1.6rem; padding-block: 1.35rem; border-block: 1px solid var(--line); }
 form label { display: flex; align-items: center; gap: .6rem; }
	.add { margin: 16px 0; }
	label span { display: none; }
	input { font-size: 1rem; width: 100%; }
	td:first-child { width: 35%; }
	td:last-child { width: 180px; }
	td .row { justify-content: flex-end; flex-wrap: nowrap; gap: 8px; }
	input[type='number'] { width: 96px; text-align: right; }
	@media (max-width: 760px) {
		table, tbody { display: block; }
		thead { display: none; }
		tr { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; padding-block: 16px; border-top: 1px solid var(--line); }
		td { padding: 0; border: none; }
		td:first-child, td:last-child { width: auto; grid-column: 1 / -1; }
		label span { display: block; }
		label { display: grid; gap: 4px; font-size: .9rem; text-align: left; color: var(--muted); }
		input[type='number'], input { min-width: 0; width: 100%; text-align: left; color: var(--fg); }
		td .row { justify-content: flex-start; }
	}
</style>
