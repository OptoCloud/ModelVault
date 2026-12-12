<script>
	import { bytes, verdictLabel } from './format.js';
	let { fit } = $props();
</script>

{#if fit && fit.verdict}
	<span
		class="chip {fit.verdict}"
		title={fit.verdict === 'n/a'
			? 'No weight files in the pick'
			: `Weights ${bytes(fit.weight_bytes)}, about ${bytes(fit.estimate_bytes)} to run, budget ${bytes(fit.budget_bytes)}${fit.moe ? ' (MoE)' : ''}`}
	>
		{verdictLabel[fit.verdict] ?? fit.verdict}
		{#if fit.verdict !== 'n/a'}· ~{bytes(fit.estimate_bytes)}{/if}
	</span>
{/if}
