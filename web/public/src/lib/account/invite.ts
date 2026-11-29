// Clerk invitation links on /listen (pure; tested by scripts/check-invite.mjs).
// Clerk sends invitees to /listen?__clerk_status=sign_up&__clerk_ticket=...;
// "complete" means the invite was already used; "sign_in" that the email
// already has an account.

/**
 * sign_up   a fresh invite: show Clerk's sign-up
 * sign_in   the email may already have an account: show sign-in
 * complete  the invite was used: show sign-in
 * none      no invite in the URL
 */
export type InviteMode = 'sign_up' | 'sign_in' | 'complete' | 'none';

export function inviteMode(search: string): InviteMode {
	const status = new URLSearchParams(search).get('__clerk_status');
	return status === 'sign_up' || status === 'sign_in' || status === 'complete' ? status : 'none';
}

/** An invitation ticket is in the URL. */
export function hasInviteTicket(search: string): boolean {
	return !!new URLSearchParams(search).get('__clerk_ticket');
}

/** Any Clerk invite parameter (`__clerk_*`) is in the URL. */
export function hasClerkParams(search: string): boolean {
	return [...new URLSearchParams(search).keys()].some((k) => k.startsWith('__clerk_'));
}

/**
 * The same path without its `__clerk_*` parameters (so a reload never retries
 * a used ticket); other parameters and the hash stay.
 */
export function stripClerkParams(pathname: string, search: string, hash: string): string {
	const q = new URLSearchParams(search);
	for (const k of [...q.keys()]) if (k.startsWith('__clerk_')) q.delete(k);
	const rest = q.toString();
	return pathname + (rest ? `?${rest}` : '') + hash;
}

/**
 * What to do with the invite parameters of someone who is signed in:
 * notice  a new-account invite, opened while signed in: ask (Clerk only
 *         accepts it signed out)
 * strip   nothing left to do with them (the sign-up just finished, or the
 *         invite is for an account that exists): drop them silently
 * none    signed out, or no invite parameters
 */
export function ticketStep(
	search: string,
	who: { signedIn: boolean; everSignedOut: boolean }
): 'notice' | 'strip' | 'none' {
	if (!who.signedIn || !hasClerkParams(search)) return 'none';
	const fresh = inviteMode(search) === 'sign_up' && hasInviteTicket(search);
	return fresh && !who.everSignedOut ? 'notice' : 'strip';
}
