<script lang="ts">
	import type { Snippet } from 'svelte';
	import { resolve } from '$app/paths';

	// Shell for the prerendered legal pages (/privacy, /terms).
	let {
		title,
		path,
		updated,
		children
	}: { title: string; path: '/privacy' | '/terms'; updated: string; children: Snippet } = $props();

	const updatedLabel = $derived(
		new Date(`${updated}T00:00:00Z`).toLocaleDateString('en-GB', {
			day: 'numeric',
			month: 'long',
			year: 'numeric',
			timeZone: 'UTC'
		})
	);
</script>

<svelte:head>
	<title>{title} · baoopn listening</title>
	<link rel="canonical" href={`https://listening.baoopn.com${path}`} />
</svelte:head>

<main id="main" class="flex-1 border-t border-ink py-12 sm:py-16">
	<article class="legal max-w-3xl">
		<h1 class="font-display text-4xl font-semibold tracking-[-0.02em] sm:text-5xl">{title}</h1>
		<p class="label mt-4 text-ink-soft">
			Last updated <time datetime={updated}>{updatedLabel}</time>
		</p>
		{@render children()}
	</article>
</main>

<footer
	class="flex flex-wrap items-center gap-x-5 border-t border-ink py-5 text-sm font-medium text-ink"
>
	<a href={resolve('/')} class="link flex min-h-11 items-center rounded-[8px]">See what's playing</a
	>
	{#if path !== '/privacy'}
		<a href={resolve('/privacy')} class="link flex min-h-11 items-center rounded-[8px]">Privacy</a>
	{/if}
	{#if path !== '/terms'}
		<a href={resolve('/terms')} class="link flex min-h-11 items-center rounded-[8px]">Terms</a>
	{/if}
</footer>

<style>
	.legal :global(h2) {
		margin-top: 2.5rem;
		font-family: var(--font-display);
		font-size: 1.5rem;
		font-weight: 600;
		letter-spacing: -0.01em;
	}
	.legal :global(p),
	.legal :global(ul) {
		margin-top: 1rem;
		line-height: 1.7;
		color: var(--color-ink-soft);
	}
	.legal :global(ul) {
		list-style: disc;
		padding-left: 1.25rem;
	}
	.legal :global(li + li) {
		margin-top: 0.5rem;
	}
	.legal :global(strong) {
		color: var(--color-ink);
		font-weight: 600;
	}
	.legal :global(a) {
		color: var(--color-ink);
		text-decoration: underline;
		text-underline-offset: 3px;
	}
</style>
