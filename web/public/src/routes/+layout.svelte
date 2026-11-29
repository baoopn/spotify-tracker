<script lang="ts">
	import '@fontsource-variable/inter';
	import '@fontsource-variable/outfit';
	import '@fontsource-variable/jetbrains-mono';
	// Lyrics font (--font-lyrics); the CJK faces load on demand (#lib/lyricsFonts).
	import '@fontsource-variable/noto-sans';
	import '@fontsource-variable/noto-sans-thai';
	import '../app.css';
	import { onMount } from 'svelte';
	import { QueryClientProvider } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import ThemeSwitcher from '#lib/components/ThemeSwitcher.svelte';
	import AccountMenu from '#lib/components/account/AccountMenu.svelte';
	import { CONTACT_URL } from '#lib/links.js';
	import { theme } from '#lib/theme.svelte.js';
	import { zone } from '#lib/zone.svelte.js';
	import { createQueryClient } from '#lib/queries.js';
	import { startPageAnalytics } from '#lib/beacon.js';
	import type { LayoutProps } from './$types';

	let { children }: LayoutProps = $props();

	// One cache for the whole app (live data is written into it over SSE).
	const queryClient = createQueryClient();

	onMount(() => {
		const stopTheme = theme.start();
		const stopZone = zone.start();
		const stopAnalytics = startPageAnalytics();
		return () => {
			stopTheme();
			stopZone();
			stopAnalytics();
		};
	});

	// Keep <html data-palette/data-theme> in sync (system mode follows the OS live).
	$effect(() => {
		theme.apply();
	});
</script>

<QueryClientProvider client={queryClient}>
	<a
		href="#main"
		class="sr-only z-[60] rounded-[8px] border border-ink bg-ink px-3 py-2 text-paper focus:not-sr-only focus:fixed focus:top-3 focus:left-3"
		>Skip to content</a
	>

	<div class="mx-auto flex min-h-dvh max-w-6xl flex-col px-4 sm:px-8">
		<!-- Phones: icons only for Contact (below 480 px) and Sign in (below 368 px). The
		     account menu hangs from the header there, so it stays on screen. -->
		<header class="flex items-center justify-between gap-2 py-4 max-sm:relative sm:gap-4 sm:py-6">
			<a href={resolve('/')} class="shrink-0 rounded-brand" aria-label="baoopn listening, home">
				<!-- Listening sub-brand: primary badge in light mode, inverse in dark (>= 120 px wide). -->
				<img
					src="/brand/wordmark_primary"
					alt="baoopn listening"
					width="320"
					height="132"
					class="h-[50px] w-auto object-contain object-left max-sm:max-w-32 sm:h-14 dark:hidden"
				/>
				<img
					src="/brand/wordmark_inverse"
					alt="baoopn listening"
					width="320"
					height="132"
					class="hidden h-[50px] w-auto object-contain object-left max-sm:max-w-32 sm:h-14 dark:block"
				/>
			</a>
			<div class="flex shrink-0 items-center gap-2 sm:gap-3">
				<!-- External link to the main site. -->
				<a
					href={CONTACT_URL}
					class="btn btn-secondary max-[30rem]:w-11 max-[30rem]:min-w-11 max-[30rem]:px-0"
				>
					<svg
						viewBox="0 0 24 24"
						class="size-5 shrink-0"
						fill="none"
						stroke="currentColor"
						stroke-width="1.75"
						stroke-linecap="round"
						stroke-linejoin="round"
						aria-hidden="true"
					>
						<rect x="3" y="5" width="18" height="14" rx="2" />
						<path d="m3.5 6.5 8.5 6.5 8.5-6.5" />
					</svg>
					<span class="max-[30rem]:sr-only">Contact</span>
				</a>
				<!-- Not on the error page: 404.html's CSP has no Clerk sources. -->
				{#if !page.error}<AccountMenu />{/if}
				<ThemeSwitcher />
			</div>
		</header>

		{@render children()}
	</div>
</QueryClientProvider>
