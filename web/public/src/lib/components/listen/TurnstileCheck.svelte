<script lang="ts">
	import {
		loadTurnstile,
		type TurnstileAction,
		type TurnstileApi,
		type TurnstileTheme
	} from '#lib/account/turnstile.js';
	import { theme } from '#lib/theme.svelte.js';

	let {
		siteKey,
		action,
		token = $bindable(null),
		error = null,
		onsolve
	}: {
		siteKey: string;
		action: TurnstileAction;
		/** The solved check, null until there is one. */
		token?: string | null;
		/** What the server said about the last token. */
		error?: string | null;
		/** A fresh token: `error` is out of date. */
		onsolve?: () => void;
	} = $props();

	let loadError = $state<string | null>(null);
	let attempt = $state(0);
	let widget: { api: TurnstileApi; id: string } | null = null;

	/** Re-created for a new key or theme, and by Try again (the widget cannot change its theme). */
	function turnstile(key: string, name: TurnstileAction, look: TurnstileTheme) {
		return (node: HTMLDivElement) => {
			let gone = false;
			loadTurnstile()
				.then((api) => {
					if (gone) return;
					const id = api.render(node, {
						sitekey: key,
						theme: look,
						size: 'flexible',
						action: name,
						callback: (t) => {
							token = t;
							loadError = null;
							onsolve?.();
						},
						'expired-callback': () => reset(),
						// Turnstile retries by itself; a later solve clears the message.
						'error-callback': () => {
							if (gone) return;
							token = null;
							loadError = "The security check didn't work.";
						},
						'timeout-callback': () => reset()
					});
					if (id) widget = { api, id };
				})
				// The script did not load, or render threw.
				.catch(() => {
					if (!gone) loadError = 'The security check could not load.';
				});
			return () => {
				gone = true;
				if (widget) widget.api.remove(widget.id);
				widget = null;
				token = null;
			};
		};
	}

	function retry() {
		loadError = null;
		attempt++;
	}

	/** A token is single use: a fresh check after each submit or expiry. */
	export function reset() {
		token = null;
		if (widget) widget.api.reset(widget.id);
	}
</script>

<div class="mt-4">
	{#key attempt}
		<div {@attach turnstile(siteKey, action, theme.resolved)} class="min-h-[65px]"></div>
	{/key}
	{#if loadError}
		<p class="err" role="alert">{loadError}</p>
		<button type="button" class="btn btn-secondary mt-2" onclick={retry}>Try again</button>
	{:else if error}
		<p class="err" role="alert">{error}</p>
	{/if}
</div>

<style>
	.err {
		margin-top: 0.375rem;
		font-size: 0.875rem;
		color: var(--danger);
	}
</style>
