<script>
	import '../app.css';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { status, refreshStatus } from '#lib/status.svelte.js';
	import { bytes, pct } from '#lib/format.js';

	let { children } = $props();

	onMount(() => {
		refreshStatus();
		const t = setInterval(refreshStatus, 15000);
		return () => clearInterval(t);
	});

	const s = $derived(status.data);
</script>

<header>
	<a class="brand" href="/">ModelVault</a>
	<nav>
		<a href="/" class:active={page.url.pathname === '/'}>Search</a>
		<a href="/queue" class:active={page.url.pathname.startsWith('/queue')}>Queue &amp; library</a>
		<a href="/settings" class:active={page.url.pathname.startsWith('/settings')}>Machines</a>
	</nav>
	{#if s}
		<div class="meters">
			<a class="machines" href="/settings" title="The machines picks are judged against">
				{(s.targets ?? []).map((t) => t.name).join(', ') || 'no machines set'}
			</a>
			<span
				class="pool"
				class:warn={s.space.fill > s.space.max_fill - 0.05}
				title="Pool fill now; downloads stop before {pct(s.space.max_fill)}"
			>
				pool {pct(s.space.fill)} · room after queue {bytes(Math.max(s.space.room - s.pending_bytes, 0))}
				<span class="bar"><span style="width:{Math.min(s.space.fill / s.space.max_fill, 1) * 100}%"></span></span>
			</span>
			{#if !s.hf_token}<span class="warn" title="Gated repos will fail">no HF token</span>{/if}
			<span class="user">{s.user}</span>
		</div>
	{:else if status.error}
		<div class="meters warn">{status.error}</div>
	{/if}
</header>

{#if status.updated}
	<div class="updated">
		ModelVault was updated to {s?.version}. <button onclick={() => location.reload()}>Reload</button> to use the new version.
	</div>
{/if}

<main>
	{@render children()}
</main>

<style>
	header {
		display: flex;
		align-items: center;
		gap: 1.5rem;
		padding: 0.6rem 1.2rem;
		border-bottom: 1px solid var(--line);
		flex-wrap: wrap;
	}
	.brand {
		font-weight: 700;
		color: inherit;
		text-decoration: none;
	}
	nav {
		display: flex;
		gap: 1rem;
	}
	nav a {
		color: var(--muted);
		text-decoration: none;
	}
	nav a.active {
		color: inherit;
		font-weight: 600;
	}
	.meters {
		margin-left: auto;
		display: flex;
		gap: 1rem;
		font-size: 0.85rem;
		color: var(--muted);
		align-items: center;
		flex-wrap: wrap;
	}
	.pool {
		display: inline-flex;
		align-items: center;
		gap: 0.4rem;
	}
	.bar {
		display: inline-block;
		width: 70px;
		height: 6px;
		background: var(--line);
		border-radius: 3px;
		overflow: hidden;
	}
	.bar span {
		display: block;
		height: 100%;
		background: var(--accent);
	}
	.warn {
		color: var(--bad);
	}
	.user {
		color: inherit;
	}
	.machines {
		color: inherit;
	}
	.updated {
		padding: 0.5rem 1.2rem;
		background: color-mix(in srgb, var(--accent) 15%, transparent);
		border-bottom: 1px solid var(--accent);
	}
	main {
		padding: 1rem 1.2rem 3rem;
		max-width: 1200px;
		margin: 0 auto;
	}
</style>
