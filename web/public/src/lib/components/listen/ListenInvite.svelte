<script lang="ts">
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import ClerkMount from './ClerkMount.svelte';
	import TurnstileCheck from './TurnstileCheck.svelte';
	import { listenAuth } from '#lib/listen/auth.svelte.js';
	import { listenInvite } from '#lib/listen/invite.svelte.js';
	import { sameEmail, type ClaimProblem } from '#lib/account/invite-link.js';

	// An invite link (/listen#invite=...) that still has to be accepted: an
	// email, then Clerk's sign-in with a code. Signed in already: the visitor
	// picks; nothing here signs out or uses an account by itself.
	const formId = $props.id();

	let email = $state('');
	let busy = $state(false);
	let problem = $state<ClaimProblem | null>(null);

	const siteKey = $derived(listenAuth.turnstileSiteKey);
	let token = $state<string | null>(null);
	let check = $state<ReturnType<typeof TurnstileCheck> | null>(null);
	const waiting = $derived(busy || (!!siteKey && !token));

	const signedIn = $derived(!!listenAuth.profile);
	const account = $derived(listenAuth.email);
	/** Claimed for this very account, and still not let in. */
	const stillOut = $derived(sameEmail(listenInvite.email, account));
	/** Clerk's hash route: past the email step, so the code is on its way. */
	const codeStep = $derived(page.url.hash.startsWith('#/factor-one'));

	const emailError = $derived(problem?.kind === 'email' ? problem.text : null);
	const checkError = $derived(problem?.kind === 'check' ? problem.text : null);
	const formError = $derived(problem?.kind === 'form' ? problem.text : null);

	/** A left-over Clerk step (#/factor-one) must not open for another email. */
	function clearHash(): Promise<void> | undefined {
		if (!window.location.hash) return;
		// eslint-disable-next-line svelte/no-navigation-without-resolve -- same page, hash removed
		return goto(page.url.pathname + page.url.search, { replace: true, reset: false });
	}

	async function claim(address: string): Promise<boolean> {
		if (busy) return false;
		busy = true;
		problem = null;
		const res = await listenInvite.claim(address, siteKey ? (token ?? '') : undefined);
		busy = false;
		problem = res;
		if (res) check?.reset(); // a token is single use
		// This tab is older than the check: get the site key, so the widget shows.
		if (res?.kind === 'check' && !siteKey) void listenAuth.reloadConfig();
		return res === null;
	}

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		const address = email.trim();
		if (!address) {
			problem = { kind: 'email', text: 'Enter your email.' };
			return;
		}
		await clearHash();
		await claim(address);
	}

	async function useAccount() {
		if (account && (await claim(account))) await listenAuth.refresh();
	}

	async function otherEmail() {
		email = listenInvite.email ?? '';
		await clearHash();
		listenInvite.changeEmail();
	}

	/** The form went away under the focus: start from the new heading. */
	function focusHeading(node: HTMLHeadingElement) {
		node.focus({ preventScroll: true });
	}
</script>

{#snippet chip()}
	<p class="chip label [--chip:var(--spot-lilac)]">
		<span class="size-1.5 rounded-full bg-ink" aria-hidden="true"></span>
		You're invited
	</p>
{/snippet}

{#snippet turnstile()}
	{#if siteKey}
		<TurnstileCheck
			bind:this={check}
			{siteKey}
			action="listen-claim"
			bind:token
			error={checkError}
			onsolve={() => {
				if (checkError) problem = null;
			}}
		/>
	{:else if checkError}
		<p class="err" role="alert">{checkError}</p>
	{/if}
{/snippet}

{#snippet signOutButton(text: string, primary: boolean)}
	<button
		type="button"
		class={['btn', primary ? 'btn-primary' : 'btn-secondary']}
		onclick={() => listenAuth.signOut()}
		disabled={busy}
	>
		{text}
	</button>
{/snippet}

{#if signedIn && listenAuth.status === 'allowed'}
	<section class="border-t border-ink pt-8" aria-labelledby="{formId}-h">
		{@render chip()}
		<h2 id="{formId}-h" class="mt-5 font-display text-3xl font-semibold tracking-tight sm:text-4xl">
			You can listen already
		</h2>
		<p class="mt-2 max-w-xl break-words text-ink-soft">
			{#if account}You're signed in as <span class="font-medium text-ink">{account}</span>.{/if}
			You don't need this invite.
		</p>
		<div class="mt-6 flex flex-wrap gap-3">
			<button type="button" class="btn btn-primary" onclick={() => listenInvite.forget()}>
				Keep using this account
			</button>
			{@render signOutButton('Sign out and use the invite', false)}
		</div>
	</section>
{:else if signedIn}
	<section class="border-t border-ink pt-8" aria-labelledby="{formId}-h">
		{@render chip()}
		<h2 id="{formId}-h" class="mt-5 font-display text-3xl font-semibold tracking-tight sm:text-4xl">
			Use this account to listen?
		</h2>
		<p class="mt-2 max-w-xl break-words text-ink-soft">
			{#if account}You're signed in as <span class="font-medium text-ink">{account}</span>.{/if}
			Use this account for the invite, or sign out and use another email.
		</p>
		{#if stillOut && !problem}
			<p class="err" role="alert">
				This account still can't listen. The link may have ended: ask Bao for a new one.
			</p>
		{/if}
		<div class="max-w-md">{@render turnstile()}</div>
		{#if emailError}
			<p class="err" role="alert">
				This account can't be used with this link. Sign out and use another email.
			</p>
		{:else if formError}
			<p class="err" role="alert">{formError}</p>
		{/if}
		<div class="mt-6 flex flex-wrap items-center gap-x-5 gap-y-3">
			{#if account}
				<button type="button" class="btn btn-primary" onclick={useAccount} disabled={waiting}>
					{busy ? 'Checking…' : 'Use this account'}
				</button>
			{/if}
			{@render signOutButton('Sign out, use another email', !account)}
			<button
				type="button"
				class="link flex min-h-11 items-center text-sm font-medium text-ink"
				onclick={() => listenInvite.forget()}
				disabled={busy}
			>
				Not now
			</button>
		</div>
	</section>
{:else if listenInvite.email && listenAuth.clerk}
	<section
		class="grid items-start gap-10 border-t border-ink pt-8 lg:grid-cols-[minmax(0,1fr)_auto]"
		aria-labelledby="{formId}-h"
	>
		<div class="max-w-md">
			{@render chip()}
			<h2
				id="{formId}-h"
				tabindex="-1"
				{@attach focusHeading}
				class="mt-5 font-display text-4xl leading-[1.05] font-semibold tracking-[-0.02em] outline-none sm:text-5xl"
			>
				Now sign in
			</h2>
			<p class="mt-3 break-words text-ink-soft" role="status">
				{#if codeStep}
					We sent a code to your email. Check spam too.
				{:else}
					Press Continue to get a code at <span class="font-medium text-ink"
						>{listenInvite.email}</span
					>. Check spam too.
				{/if}
			</p>
			<button
				type="button"
				class="link mt-3 flex min-h-11 items-center text-sm font-medium text-ink"
				onclick={otherEmail}
			>
				Use another email
			</button>
		</div>
		<div class="min-w-0">
			<ClerkMount clerk={listenAuth.clerk} email={listenInvite.email} />
		</div>
	</section>
{:else}
	<section class="border-t border-ink pt-8" aria-labelledby="{formId}-h">
		{@render chip()}
		<h2
			id="{formId}-h"
			class="mt-5 font-display text-4xl leading-[1.05] font-semibold tracking-[-0.02em] sm:text-5xl"
		>
			Hear what Bao hears
		</h2>
		<p class="mt-3 max-w-md text-ink-soft">
			Bao invited you to listen along. Enter your email to accept. Any email works, and you'll get a
			code to sign in.
		</p>
		<form
			class="print mt-6 max-w-md rounded-brand bg-paper-2 p-5"
			onsubmit={submit}
			novalidate
			aria-labelledby="{formId}-h"
		>
			<label class="label text-ink-soft" for="{formId}-email">Email</label>
			<input
				id="{formId}-email"
				class="field"
				type="email"
				bind:value={email}
				maxlength="254"
				autocomplete="email"
				spellcheck="false"
				required
				aria-invalid={!!emailError}
				aria-describedby={emailError ? `${formId}-email-err` : undefined}
			/>
			{#if emailError}<p id="{formId}-email-err" class="err" role="alert">{emailError}</p>{/if}
			{@render turnstile()}
			{#if formError}<p class="err" role="alert">{formError}</p>{/if}
			<button type="submit" class="btn btn-primary mt-5" disabled={waiting}>
				{busy ? 'Checking…' : 'Continue'}
			</button>
		</form>
		<p class="mt-4 flex flex-wrap items-center gap-x-2 text-sm text-ink-soft">
			Already a listener?
			<button
				type="button"
				class="link min-h-11 font-medium text-ink"
				onclick={() => listenInvite.forget()}
				disabled={busy}
			>
				Sign in instead
			</button>
		</p>
	</section>
{/if}

<style>
	.field {
		display: block;
		width: 100%;
		margin-top: 0.375rem;
		min-height: 2.75rem;
		padding: 0.55rem 0.75rem;
		border: 1px solid var(--ink);
		border-radius: 8px;
		background: var(--paper);
		color: var(--ink);
		font-size: 1rem;
	}
	.field[aria-invalid='true'] {
		border-color: var(--danger);
	}
	.err {
		margin-top: 0.5rem;
		font-size: 0.875rem;
		color: var(--danger);
	}
</style>
