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

<h1>Your machines</h1>
<p class="muted">
	Every pick is judged against each machine: whether it fits in graphics memory, runs with a mixture
	of experts' experts in system RAM, spills to the CPU, or does not run at all. The first machine
	(most graphics memory) decides which size is recommended.
</p>

{#if error}<p class="err">{error}</p>{/if}

<table>
	<thead>
		<tr><th>Name</th><th class="num">Graphics memory (GiB)</th><th class="num">System RAM (GiB)</th><th></th></tr>
	</thead>
	<tbody>
		{#each rows as r, i (r.id ?? `new${i}`)}
			<tr>
				<td><input type="text" bind:value={r.name} placeholder="RTX 4090" aria-label="Name" /></td>
				<td class="num"><input type="number" min="0" step="1" bind:value={r.vram} aria-label="Graphics memory in GiB" /></td>
				<td class="num"><input type="number" min="1" step="1" bind:value={r.ram} aria-label="System RAM in GiB" /></td>
				<td>
					<button onclick={() => save(r)} disabled={!r.name.trim() || !(r.ram > 0)}>Save</button>
					<button onclick={() => remove(r)}>Remove</button>
				</td>
			</tr>
		{/each}
	</tbody>
</table>
<p class="row"><button onclick={add}>Add a machine</button> {#if saved}<span class="muted">{saved}</span>{/if}</p>

<style>
	h1 {
		font-size: 1.3rem;
		margin: 0.2rem 0 0.6rem;
	}
	input[type='number'] {
		width: 6rem;
		text-align: right;
	}
</style>
