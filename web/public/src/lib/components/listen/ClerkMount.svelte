<script lang="ts">
	import type { Clerk } from '@clerk/clerk-js';
	import { LISTEN_PATH, signInTarget } from '#lib/account/redirect.js';

	let {
		clerk,
		email
	}: {
		clerk: Clerk;
		/** Prefills the sign-in form. */
		email?: string;
	} = $props();

	/**
	 * Mounts Clerk's sign-in, or its sign-up for an invitation link
	 * (`__clerk_status=sign_up` with a `__clerk_ticket`); unmounts on cleanup.
	 */
	function mount(c: Clerk, address?: string) {
		return (node: HTMLDivElement) => {
			const params = new URLSearchParams(window.location.search);
			// /listen, or a safe ?redirect_url= / ?return_to= path (never another site).
			const redirect = new URL(
				signInTarget(window.location.pathname, window.location.search),
				window.location.origin
			).href;
			const opts = {
				routing: 'hash' as const,
				forceRedirectUrl: redirect,
				fallbackRedirectUrl: redirect
			};
			if (params.get('__clerk_status') === 'sign_up') {
				c.mountSignUp(node, opts);
				return () => c.unmountSignUp(node);
			}
			c.mountSignIn(node, {
				...opts,
				...(address ? { initialValues: { emailAddress: address } } : {}),
				// Sign-up is by invite only: no Sign up link (its target asks for one).
				signUpUrl: LISTEN_PATH,
				appearance: { elements: { footerAction__signIn: { display: 'none' } } }
			});
			return () => c.unmountSignIn(node);
		};
	}
</script>

<div {@attach mount(clerk, email)} class="min-h-[22rem]"></div>
