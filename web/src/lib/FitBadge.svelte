<script>
	import { bytes, verdictLabel, verdictShort, verdictHelp } from './format.js';
	// fit: the server's fit.Result; compact shows one word per machine
	let { fit, compact = false } = $props();
	const badges = $derived(fit?.badges ?? []);
</script>

{#if fit && fit.weight_bytes > 0 && badges.length}
	<span class="badges" title="Weights {bytes(fit.weight_bytes)}, about {bytes(fit.estimate_bytes)} to run{fit.moe ? ' (mixture of experts)' : ''}">
		{#each badges as b (b.target)}
			<span class="chip {b.verdict}" title="{b.target}: {verdictHelp[b.verdict] ?? b.verdict}">
				{b.target}: {compact ? verdictShort[b.verdict] : verdictLabel[b.verdict]}
			</span>
		{/each}
		{#if !compact}<span class="muted">~{bytes(fit.estimate_bytes)}</span>{/if}
	</span>
{:else if fit && fit.weight_bytes === 0 && badges.length}
	<span class="muted">no weights</span>
{/if}

<style>
	.badges {
		display: inline-flex;
		flex-wrap: wrap;
		gap: 0.3rem;
		align-items: center;
	}
</style>
