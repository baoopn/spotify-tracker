<script lang="ts">
	import { onMount, untrack } from 'svelte';
	import { browser } from '$app/env';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import SiteCredit from '#lib/components/SiteCredit.svelte';
	import ClerkMount from '#lib/components/listen/ClerkMount.svelte';
	import { afterSignIn } from '#lib/account/redirect.js';
	import { listenAuth } from '#lib/listen/auth.svelte.js';

	const status = $derived(listenAuth.status);
	// Not during prerender: the static shell has no query string.
	const search = $derived(browser ? page.url.search : '');
	/** Where to go, once access is known (null: stay here). */
	const target = $derived(
		status === 'allowed' || status === 'forbidden'
			? afterSignIn(status === 'allowed', search)
			: null
	);

	// Clerk's steps (#/factor-one) are history entries. They are numbered, so
	// leaving can step back over them first: Back from the target then never
	// lands on the sign-in page again.
	let depth = 0;
	let left = false;

	onMount(() => {
		depth = depthOf(history.state);
		void listenAuth.init();
	});

	function depthOf(state: unknown): number {
		const d = (state as { signInDepth?: unknown } | null)?.signInDepth;
		return typeof d === 'number' ? d : 0;
	}

	function onHashChange() {
		// A new entry has no state yet.
		if (history.state === null) history.replaceState({ signInDepth: depth + 1 }, '');
		depth = depthOf(history.state);
	}

	async function leave(to: string) {
		if (left) return;
		left = true;
		if (depth === 0) {
			// eslint-disable-next-line svelte/no-navigation-without-resolve -- `to` is a checked site path
			await goto(to, { replace: true });
			return;
		}
		await new Promise<void>((done) => {
			window.addEventListener('popstate', () => done(), { once: true });
			setTimeout(done, 500);
			history.go(-depth);
		});
		// A full load: Kit does not know Clerk's entries, which Forward still reaches.
		window.location.replace(to);
	}

	// Leaving is a side effect of the sign-in (or of being signed in already).
	$effect(() => {
		const to = target;
		if (to !== null) untrack(() => void leave(to));
	});
</script>

<svelte:head>
	<title>Sign in to baoopn listening</title>
	<meta name="robots" content="noindex" />
</svelte:head>

<svelte:window onhashchange={onHashChange} />

<main id="main" class="flex-1 pb-16">
	<h1 class="label mb-8 flex items-center gap-3 text-ink-soft sm:mb-10">
		Sign in
		<span class="h-px flex-1 bg-rule" aria-hidden="true"></span>
	</h1>

	{#if status === 'signed-out' && listenAuth.clerk && !listenAuth.signingOut}
		<section
			class="grid items-start gap-10 border-t border-ink pt-8 lg:grid-cols-[minmax(0,1fr)_auto]"
			aria-labelledby="sign-in-h"
		>
			<div class="max-w-md">
				<h2
					id="sign-in-h"
					class="font-display text-4xl leading-[1.05] font-semibold tracking-[-0.02em] sm:text-5xl"
				>
					Hear what Bao hears
				</h2>
				<p class="mt-3 text-ink-soft">
					Listening along is invite only. Sign in with the email your invite went to.
				</p>
				<p class="mt-6 text-sm text-ink-soft">Not invited yet?</p>
				<a class="btn btn-secondary mt-2" href="{resolve('/listen')}#request">Request an invite</a>
			</div>
			<div class="min-w-0">
				<ClerkMount clerk={listenAuth.clerk} />
			</div>
		</section>
	{:else if status === 'disabled'}
		<section class="border-t border-ink pt-8" role="status">
			<h2 class="font-display text-3xl font-semibold tracking-tight sm:text-4xl">
				Sign-in isn't available.
			</h2>
		</section>
	{:else if status === 'error'}
		<section class="border-t border-ink pt-8" role="alert">
			<h2 class="font-display text-3xl font-semibold tracking-tight sm:text-4xl">
				Something went wrong
			</h2>
			{#if listenAuth.error}<p class="mt-2 break-words text-ink-soft">{listenAuth.error}</p>{/if}
			<button type="button" class="btn btn-secondary mt-6" onclick={() => listenAuth.retry()}>
				Retry
			</button>
		</section>
	{:else}
		<section class="border-t border-ink pt-8" aria-busy="true">
			<p class="label text-ink-soft" role="status">Checking your access…</p>
			<div class="mt-5 space-y-4">
				<div class="skeleton h-10 w-2/3 max-w-md"></div>
				<div class="skeleton h-5 w-1/2 max-w-sm"></div>
			</div>
		</section>
	{/if}
</main>

<footer
	class="flex flex-wrap items-center justify-between gap-x-6 gap-y-3 border-t border-ink py-5 text-ink-soft"
>
	<a href={resolve('/')} class="link flex min-h-11 items-center text-sm font-medium text-ink"
		>See everything Bao plays</a
	>
	<SiteCredit />
</footer>
