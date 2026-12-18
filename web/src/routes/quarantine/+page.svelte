<script>
	import { onMount } from 'svelte';
	import { get, post } from '#lib/api.js';

	let rows = $state(null);
	let error = $state('');
	let busy = $state(false);
	let note = $state('');
	async function load() {
		try { rows = await get('/api/quarantine'); }
		catch (e) { error = e.message; }
	}
	onMount(() => { load(); });
	async function retry(id) {
		busy = true;
		error = note = '';
		try {
			await post(`/api/items/${id}/direct`);
			note = `Pick ${id} queued for direct download. The quarantined copy stays here.`;
			await load();
		} catch (e) { error = e.message; }
		finally { busy = false; }
	}
</script>

<h1>Quarantine</h1>
<p class="muted">These files failed verification and stay outside the store. Retrying uses the Hub for all unfinished files in the pick.</p>
{#if error}<p class="err">{error}</p>{/if}
{#if note}<p role="status">{note}</p>{/if}
{#if rows?.length === 0}<p>No quarantined files.</p>{/if}
{#each rows ?? [] as e}
	<section>
		<h2>{e.repo ? `${e.repo} · ${e.path}` : 'Unknown source'}</h2>
		{#if e.failed}<p class="muted">{new Date(e.failed).toLocaleString()} · {e.transport} · {e.revision}</p>{/if}
		<dl>
			<dt>Received</dt><dd><code>{e.actual}</code></dd>
			<dt>Expected</dt><dd><code>{e.expected || 'Unknown'}</code></dd>
			<dt>Witness</dt><dd><code>{e.witness || 'Unknown'}</code></dd>
		</dl>
		{#if e.retry}
			<div class="row"><button disabled={busy} onclick={() => retry(e.retry)}>Retry via Hub</button><a href={`/queue?item=${e.retry}`}>View pick</a></div>
		{/if}
	</section>
{/each}

<style>
	section { border-top: 1px solid var(--line); padding-block: 1.25rem; }
	dl { display: grid; grid-template-columns: auto 1fr; gap: .5rem 1rem; }
	dd { margin: 0; overflow-wrap: anywhere; }
</style>
