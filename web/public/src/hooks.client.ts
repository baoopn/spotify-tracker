// Runs before the app starts: an invite token must be out of the URL before
// Clerk (hash routing) or anything else reads it.
import { goto } from '$app/navigation';
import { listenInvite } from '#lib/listen/invite.svelte.js';

listenInvite.start((url) => {
	// eslint-disable-next-line svelte/no-navigation-without-resolve -- same page, hash removed
	void goto(url, { replace: true, reset: false }).catch(() => {});
});
