// Invite and Turnstile checks for /listen, run by `pnpm check`.
// Uses Node's built-in TypeScript type stripping to import the real helpers.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { turnstileTheme } from '../src/lib/account/turnstile.ts';
import {
	hasClerkParams,
	hasInviteTicket,
	inviteMode,
	stripClerkParams,
	ticketStep
} from '../src/lib/account/invite.ts';

// Invitation links: which Clerk screen, and stripping the params afterwards.
assert.equal(inviteMode('?__clerk_status=sign_up&__clerk_ticket=t'), 'sign_up');
assert.equal(inviteMode('?__clerk_status=complete&__clerk_ticket=t'), 'complete');
assert.equal(inviteMode('?__clerk_status=sign_in'), 'sign_in');
assert.equal(inviteMode(''), 'none');
assert.equal(inviteMode('?redirect_url=/listen'), 'none');
assert.equal(inviteMode('?__clerk_status=other'), 'none');
assert.equal(hasInviteTicket('?__clerk_status=sign_up&__clerk_ticket=t'), true);
assert.equal(hasInviteTicket('?__clerk_ticket='), false, 'empty ticket');
assert.equal(hasInviteTicket('?__clerk_status=sign_up'), false);
assert.equal(hasClerkParams('?a=1&__clerk_status=complete'), true);
assert.equal(hasClerkParams('?a=1'), false);
assert.equal(
	stripClerkParams('/listen', '?a=1&__clerk_status=sign_up&__clerk_ticket=t&b=2', '#history'),
	'/listen?a=1&b=2#history',
	'keeps other params and the hash'
);
assert.equal(
	stripClerkParams('/listen', '?__clerk_status=sign_up&__clerk_ticket=t', ''),
	'/listen',
	'no empty ?'
);
assert.equal(stripClerkParams('/listen', '', '#x'), '/listen#x');

// Signed in with invite parameters: only a fresh sign-up invite asks.
{
	const fresh = '?__clerk_status=sign_up&__clerk_ticket=t';
	const here = { signedIn: true, everSignedOut: false };
	assert.equal(ticketStep(fresh, here), 'notice');
	assert.equal(ticketStep(fresh, { signedIn: true, everSignedOut: true }), 'strip', 'just joined');
	assert.equal(ticketStep(fresh, { signedIn: false, everSignedOut: false }), 'none');
	assert.equal(ticketStep('?__clerk_status=complete&__clerk_ticket=t', here), 'strip');
	assert.equal(ticketStep('?__clerk_status=sign_in&__clerk_ticket=t', here), 'strip');
	assert.equal(ticketStep('?__clerk_status=sign_up', here), 'strip', 'no ticket to accept');
	assert.equal(ticketStep('?a=1', here), 'none');
}

// Kit's replaceState (3.1) leaves page.url alone, so a screen that follows
// page.url never changes: URL clean-ups must use goto.
for (const f of ['ListenGate.svelte', 'ClerkMount.svelte']) {
	const url = new URL(`../src/lib/components/listen/${f}`, import.meta.url);
	assert.doesNotMatch(readFileSync(url, 'utf8'), /replaceState\(/, `${f}: use goto`);
}

// Turnstile follows the site's resolved theme.
assert.equal(turnstileTheme('dark'), 'dark');
assert.equal(turnstileTheme('light'), 'light');
assert.equal(turnstileTheme(undefined), 'light');
assert.equal(turnstileTheme('system'), 'light', 'only a resolved dark is dark');

console.log('check-invite: ok');
