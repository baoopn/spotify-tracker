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
	claimProblem,
	parseInviteHash,
	parseSavedInvite,
	sameEmail
} from '../src/lib/account/invite-link.ts';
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

// Invite links (#invite=<token>): never mistaken for #request or Clerk's hash routes.
{
	const token = 'AbC_-123'.repeat(5) + 'xyz'; // 43 base64url characters, like the real ones
	assert.deepEqual(parseInviteHash(`#invite=${token}`), { token });
	assert.deepEqual(parseInviteHash(`#invite=${token}&utm=x`), { token }, 'extras ignored');
	for (const bad of ['', 'short', `${token}<b>`, `${token}%20`, 'x'.repeat(200)]) {
		assert.deepEqual(parseInviteHash(`#invite=${bad}`), { token: null }, `refused: ${bad}`);
	}
	for (const other of ['', '#', '#request', '#invite', '#invites=x', '#/factor-one', '#history']) {
		assert.equal(parseInviteHash(other), null, `not an invite: ${other}`);
	}

	const saved = { token, email: 'friend@example.com' };
	assert.deepEqual(parseSavedInvite(JSON.stringify(saved)), saved);
	assert.deepEqual(parseSavedInvite(JSON.stringify({ token })), { token, email: null });
	assert.deepEqual(parseSavedInvite(JSON.stringify({ token, email: 7 })), { token, email: null });
	for (const bad of [null, '', '{', 'null', '[]', '"x"', '{"token":"<x>"}']) {
		assert.equal(parseSavedInvite(bad), null, `not a saved invite: ${bad}`);
	}

	assert.equal(sameEmail(' A@example.com', 'a@example.com'), true);
	assert.equal(sameEmail('a@example.com', 'b@example.com'), false);
	assert.equal(sameEmail(null, null), false, 'no email is nobody');

	const kind = (/** @type {number} */ status, code = '', fields = {}) =>
		claimProblem(status, code, 'msg', fields).kind;
	assert.equal(kind(410, 'link_invalid'), 'link');
	assert.equal(kind(409, 'email_not_usable'), 'email');
	assert.equal(kind(422, 'validation', { email: 'x' }), 'email');
	assert.equal(kind(422, 'validation', { turnstile: 'x' }), 'check');
	assert.equal(kind(422, 'validation', { token: 'x' }), 'form');
	assert.equal(kind(503, 'turnstile_unavailable'), 'check');
	assert.equal(kind(503, 'listen_unavailable'), 'form');
	assert.match(claimProblem(503, 'clerk_unavailable', '').text, /same email/);
	assert.equal(kind(429, 'rate_limited'), 'form');
	assert.equal(kind(404, 'listen_disabled'), 'form');
	assert.equal(claimProblem(0, 'network', 'No network.').text, 'No network.');
	assert.ok(claimProblem(500, '', '').text, 'always says something');
}

// The invite leaves the URL before the app starts, and the token goes nowhere else.
{
	const read = (/** @type {string} */ f) => readFileSync(new URL(f, import.meta.url), 'utf8');
	assert.match(read('../src/hooks.client.ts'), /^listenInvite\.start\(/m);
	const store = read('../src/lib/listen/invite.svelte.ts');
	// A pasted link: before Clerk's and Kit's own listeners.
	for (const type of ['popstate', 'hashchange']) {
		assert.ok(store.includes(`addEventListener('${type}', onNavigate, { capture: true })`), type);
	}
	assert.doesNotMatch(store, /console\.|sendBeacon|localStorage|URLSearchParams/);
}

// Kit's replaceState (3.1) leaves page.url alone, so a screen that follows
// page.url never changes: URL clean-ups must use goto.
for (const f of ['ListenGate.svelte', 'ListenInvite.svelte', 'ClerkMount.svelte']) {
	const url = new URL(`../src/lib/components/listen/${f}`, import.meta.url);
	assert.doesNotMatch(readFileSync(url, 'utf8'), /replaceState\(/, `${f}: use goto`);
}

console.log('check-invite: ok');
