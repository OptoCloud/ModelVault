<script>
	import '../app.css';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { status, refreshStatus } from '#lib/status.svelte.js';
	import { bytes, pct } from '#lib/format.js';

	let { children } = $props();
	const s = $derived(status.data);
	const links = [
		{ href: '/', label: 'Search' },
		{ href: '/queue', label: 'Queue' },
		{ href: '/archive', label: 'Library' },
		{ href: '/quarantine', label: 'Quarantine' },
		{ href: '/settings', label: 'Settings' }
	];
	const current = $derived(links.find(l => l.href !== '/' && page.url.pathname.startsWith(l.href)) ?? links[0]);

	onMount(() => {
		refreshStatus();
		const t = setInterval(refreshStatus, 15000);
		return () => clearInterval(t);
	});
</script>

<svelte:head>
	<title>{page.url.pathname === '/hf' ? 'Hugging Face' : page.url.pathname === '/civitai' ? 'Civitai' : current.label} · ModelVault</title>
</svelte:head>

<div class="app">
<header>
	<div class="shell">
		<a class="brand" href="/"><img src="/vault.svg" alt="" width="25" height="25" />ModelVault</a>
		<nav aria-label="Main">
			{#each links as link}
				<a href={link.href} aria-current={current === link ? 'page' : undefined}>
					{link.label}
					{#if link.href === '/queue' && Object.keys(s?.running ?? {}).length}
						<span title="Running downloads">({Object.keys(s.running).length})</span>
					{/if}
				</a>
			{/each}
		</nav>
		{#if s}
			<div class="storage" title="{bytes(s.pending_bytes)} pending">
				<span>Pool {pct(s.space.fill)} / {pct(s.space.max_fill)}</span>
				<meter min="0" max="1" value={s.space.fill} high={s.space.max_fill} aria-label="Pool usage"></meter>
				<span>{bytes(Math.max(s.space.room - s.pending_bytes, 0))} available after queue</span>
			</div>
		{/if}
	</div>
</header>

<main>
	{#if status.error}<p class="err" role="alert">{status.error}</p>{/if}
	{#if status.updated}
		<p class="card">ModelVault was updated to {s?.version}. <button onclick={() => location.reload()}>Reload</button></p>
	{/if}
	{@render children()}
</main>

<footer class="row">
	<span>ModelVault {s?.version ?? ''}</span>
	{#if s}
		{#if !s.hf_token}<span class="err">No Hugging Face token</span>{/if}
		{#if !s.civitai_token}<span class="err">No Civitai token</span>{/if}
		<span class="identity">{s.user}</span>
	{/if}
</footer>
</div>

<style>
	.app { display: flex; flex-direction: column; min-height: 100dvh; }
	header { border-bottom: 1px solid var(--line); background: var(--surface); }
	.shell, main, footer { width: min(1240px, 100% - 2 * var(--gutter)); margin-inline: auto; }
	.shell, nav, nav a, .brand, .storage { display: flex; align-items: center; }
	.shell { gap: 2rem; }
	.brand, nav a { color: var(--fg); text-decoration: none; gap: .4rem; }
	.brand { font-weight: 700; font-size: 1.14rem; letter-spacing: -.03em; }
	nav { gap: 1.45rem; }
	nav a { height: 3.5rem; border-bottom: 2px solid transparent; padding-top: 2px; }
	nav a:hover, nav a[aria-current] { color: var(--accent); border-color: currentColor; }
	.storage { margin-left: auto; gap: .65rem; font-size: .88rem; color: var(--muted); }
	meter { width: 80px; }
	main { padding-block: var(--section) 32px; flex: 1; }
	footer { padding: 1rem 0; border-top: 1px solid var(--line); color: var(--muted); font-size: .85rem; }
	.identity { margin-left: auto; }
	@media (max-width: 960px) {
		.shell { flex-wrap: wrap; gap: .4rem 1.3rem; padding-top: .65rem; }
		nav { order: 3; width: 100%; gap: clamp(.65rem, 3vw, 1.45rem); overflow-x: auto; font-size: clamp(.8rem, 3.4vw, 1rem); }
		nav a { height: 2.65rem; }
	}
	@media (max-width: 580px) {
		.storage { display: block; text-align: right; font-size: .75rem; }
		.storage span { display: block; }
		meter { display: none; }
	}
</style>
