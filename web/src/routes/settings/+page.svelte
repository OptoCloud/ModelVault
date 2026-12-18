<script>
	import { onMount } from 'svelte';
	import { get, post } from '#lib/api.js';
	import { refreshStatus } from '#lib/status.svelte.js';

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
	onMount(load);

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

<h1>Machines</h1>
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
