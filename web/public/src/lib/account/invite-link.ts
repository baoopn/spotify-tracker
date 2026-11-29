// Bao's invite links, /listen#invite=<token> (pure; tested by scripts/check-invite.mjs).
// The token lives in the fragment, so it never reaches a server log, the
// analytics beacon (path only) or a Referer. The store (../listen/invite.svelte.ts)
// takes it out of the URL before Clerk, which routes by hash, loads.

export const INVITE_STORAGE_KEY = 'st-public:invite';

/** base64url of 32 bytes is 43 characters; the server has the last word. */
const TOKEN_RE = /^[A-Za-z0-9_-]{20,128}$/;

/** `token` is null when the fragment is an invite, but not a usable one. */
export type HashInvite = { token: string | null };

/** The invite in a URL fragment; null for any other fragment (#request, Clerk's #/...). */
export function parseInviteHash(hash: string): HashInvite | null {
	if (!hash.startsWith('#invite=')) return null;
	const raw = hash.slice('#invite='.length).split('&')[0];
	return { token: TOKEN_RE.test(raw) ? raw : null };
}

/** What sessionStorage keeps until the invite is accepted: the email once claimed. */
export type SavedInvite = { token: string; email: string | null };

export function parseSavedInvite(raw: string | null): SavedInvite | null {
	if (!raw) return null;
	try {
		const v = JSON.parse(raw) as Partial<SavedInvite> | null;
		if (typeof v?.token !== 'string' || !TOKEN_RE.test(v.token)) return null;
		return { token: v.token, email: typeof v.email === 'string' && v.email ? v.email : null };
	} catch {
		return null;
	}
}

/** Same address, as far as this page can tell (the server normalizes for real). */
export function sameEmail(a: string | null | undefined, b: string | null | undefined): boolean {
	return !!a && !!b && a.trim().toLowerCase() === b.trim().toLowerCase();
}

/**
 * Where a failed claim belongs:
 * link   the link is over: forget it
 * email  next to the email field
 * check  next to the Turnstile check
 * form   anything else
 */
export type ClaimProblem = { kind: 'link' | 'email' | 'check' | 'form'; text: string };

export const LINK_ENDED: ClaimProblem = {
	kind: 'link',
	text: "This invite link doesn't work any more."
};

/** Plain words for a failed claim (status 0: the server could not be reached). */
export function claimProblem(
	status: number,
	code: string,
	message: string,
	fields: Record<string, string> = {}
): ClaimProblem {
	if (status === 410) return LINK_ENDED;
	if (status === 409) {
		return { kind: 'email', text: "This email can't be used with this link. Try another one." };
	}
	if (status === 429) return { kind: 'form', text: 'Too many tries. Try again later.' };
	if (status === 503) {
		if (code === 'turnstile_unavailable') {
			return {
				kind: 'check',
				text: "The security check can't be verified right now. Try again soon."
			};
		}
		if (code === 'clerk_unavailable') {
			return {
				kind: 'form',
				text: 'Sign-in is down right now. Try again soon with the same email.'
			};
		}
		return { kind: 'form', text: "Invites can't be accepted right now. Try again soon." };
	}
	if (status === 422) {
		if (fields.email) return { kind: 'email', text: 'Enter a valid email address.' };
		if (fields.turnstile) return { kind: 'check', text: fields.turnstile };
	}
	if (status === 404) return { kind: 'form', text: "Listen along isn't available right now." };
	return { kind: 'form', text: message || 'Something went wrong. Try again.' };
}
