// Invite checks for /listen, run by `pnpm check`.
// Uses Node's built-in TypeScript type stripping to import the real helpers.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import {
	hasClerkParams,
	hasInviteTicket,
	inviteMode,
	stripClerkParams,
	ticketStep
} from '../src/lib/account/invite.ts';
import {
	afterSignIn,
	safeRedirect,
	signInHref,
	signInTarget,
	sitePath
} from '../src/lib/account/redirect.ts';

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

// The sign-in page: where it leads, and never back to itself.
assert.equal(safeRedirect('/sign-in', '/'), '/');
assert.equal(safeRedirect('/sign-in?redirect_url=%2F', '/'), '/');
assert.equal(safeRedirect('/sign-in/x', '/'), '/');
assert.equal(safeRedirect('/Sign-In', '/'), '/');
assert.equal(safeRedirect('/sign%2Din', '/'), '/', 'encoded');
assert.equal(safeRedirect('/sign-inn', '/'), '/sign-inn');
assert.equal(safeRedirect('/%61dmin/x', '/'), '/', 'encoded /admin');
assert.equal(safeRedirect('/%E0%A4%A', '/'), '/%E0%A4%A', 'broken encoding is only a 404');
assert.equal(sitePath('/sign-in#/factor-one'), '/sign-in#/factor-one', "Clerk's own steps");
assert.equal(sitePath('/admin'), null);
assert.equal(sitePath('//evil.example'), null);
assert.equal(afterSignIn(true, '?redirect_url=%2F'), '/listen', 'a listener');
assert.equal(afterSignIn(false, '?redirect_url=%2Flisten'), '/listen');
assert.equal(afterSignIn(false, '?redirect_url=%2F%3Fa%3D1'), '/?a=1');
for (const bad of [
	'https://evil.example',
	'//evil.example',
	'/\\evil.example',
	'/admin',
	'/sign-in'
]) {
	assert.equal(afterSignIn(false, `?redirect_url=${encodeURIComponent(bad)}`), '/', bad);
}
assert.equal(afterSignIn(false, ''), '/');
assert.equal(signInHref('/'), '/sign-in?redirect_url=%2F');
assert.equal(signInHref('/?a=1&b=2'), '/sign-in?redirect_url=%2F%3Fa%3D1%26b%3D2');
assert.equal(signInHref('//evil.example'), '/sign-in?redirect_url=%2F');
assert.equal(
	signInHref('/listen?__clerk_status=sign_up&__clerk_ticket=secret'),
	'/sign-in?redirect_url=%2Flisten',
	'never a ticket'
);
assert.equal(signInTarget('/sign-in', '?redirect_url=%2F'), '/sign-in?redirect_url=%2F', 'stays');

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
	assert.doesNotMatch(readFileSync(url, 'utf8'), /replaceState\(/, `${f}: use goto`);
}

console.log('check-invite: ok');
