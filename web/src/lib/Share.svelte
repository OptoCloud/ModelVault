<script>
	import { post } from '#lib/api.js';
	import { status, refreshStatus } from '#lib/status.svelte.js';

	let { item, file } = $props();
	let license = $state('');
	let trace = $state('');
	let confirmed = $state(false);
	let busy = $state(false);
	let error = $state('');
	const known = $derived(item.model?.license ?? '');
	const manual = $derived(!known || ['other', 'unknown', 'none', 'noassertion'].includes(known.toLowerCase()));
	const custom = $derived(!['apache-2.0', 'mit', 'bsd-2-clause', 'bsd-3-clause', 'cc-by-3.0', 'cc-by-4.0'].includes((manual ? license : known).toLowerCase()));
	const blocked = $derived(trace === 'covered' && status.data?.block_trace);
	const disabled = $derived(busy || !trace || blocked || (manual && !license.trim()) || ((custom || trace === 'covered') && !confirmed));

	async function share(action) {
		busy = true;
		error = '';
		try {
			const path = `/api/items/${item.id}/${action}`;
			const body = { path: file.path, license, trace, confirm: confirmed };
			if (action === 'seed') {
				await post(path, body);
				await refreshStatus();
			} else {
				const res = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
				if (!res.ok) throw new Error((await res.json()).error);
				const a = document.createElement('a');
				a.href = URL.createObjectURL(await res.blob());
				a.download = file.path.split('/').pop() + '.torrent';
				a.click();
				setTimeout(() => URL.revokeObjectURL(a.href), 10000);
			}
		} catch (e) {
			error = e.message;
		} finally {
			busy = false;
		}
	}
</script>

<details>
	<summary>Share</summary>
	<p>Seeding shares this file and your IP publicly. Creating a torrent only saves metadata locally.</p>
	{#if manual}
		<label>Licence <input bind:value={license} oninput={() => (confirmed = false)} /></label>
	{:else}
		<p>Licence · {known}</p>
	{/if}
	<label>TRACE review, including derived models
		<select bind:value={trace} onchange={() => (confirmed = false)}>
			<option value="">Choose coverage</option>
			<option value="outside">Outside scope</option>
			<option value="covered">Covered</option>
		</select>
	</label>
	{#if blocked}
		<p class="err">Sharing covered models is disabled.</p>
	{:else if custom || trace === 'covered'}
		<label><input type="checkbox" bind:checked={confirmed} /> I reviewed the licence and TRACE restrictions and confirm I can redistribute this file.</label>
	{/if}
	<div class="row">
		<button {disabled} onclick={() => share('torrent')}>Save .torrent</button>
		<button {disabled} onclick={() => share('seed')}>Start public seed</button>
	</div>
	{#if busy}Verifying file…{/if}
	{#if error}<p class="err">{error}</p>{/if}
</details>

<style>
	details[open] { min-width: 17rem; white-space: normal; }
	label { display: block; margin: .5rem 0; }
	summary { cursor: pointer; }
</style>
