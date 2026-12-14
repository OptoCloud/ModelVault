<script>
	import { bytes, verdictLabel, verdictShort, verdictHelp } from './format.js';
	// fit: the server's fit.Result; compact shows one word per machine
	let { fit, compact = false } = $props();
	const badges = $derived(fit?.badges ?? []);
	// Within this of the limit the verdict could go either way: say by how much.
	const CLOSE = 8 * 2 ** 30;
	const close = (b) => b.verdict !== 'n/a' && Math.abs(b.margin_bytes ?? Infinity) < CLOSE;
	const marginText = (b) => (b.margin_bytes < 0 ? `${bytes(-b.margin_bytes)} short` : `${bytes(b.margin_bytes)} spare`);
</script>

{#if fit && fit.weight_bytes > 0 && badges.length}
	<span class="badges" title="Weights {bytes(fit.weight_bytes)}, about {bytes(fit.estimate_bytes)} to run{fit.moe ? ' (mixture of experts)' : ''}">
		{#each badges as b (b.target)}
			<span class="chip {b.verdict}" title="{b.target}: {verdictHelp[b.verdict] ?? b.verdict}; {marginText(b)}">
				{b.target}: {compact ? verdictShort[b.verdict] : verdictLabel[b.verdict]}{#if close(b)}{' '}<span class="margin">({marginText(b)})</span>{/if}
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
	.margin {
		opacity: 0.8;
	}
</style>
