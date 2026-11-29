// Invite and Turnstile checks for /listen, run by `pnpm check`.
// Uses Node's built-in TypeScript type stripping to import the real helpers.
import assert from 'node:assert/strict';
import { turnstileTheme } from '../src/lib/account/turnstile.ts';
import {
	hasClerkParams,
	hasInviteTicket,
	inviteMode,
	stripClerkParams
} from '../src/lib/account/invite.ts';

// Invitation links: which Clerk screen, and stripping the params afterwards.
assert.equal(inviteMode('?__clerk_status=sign_up&__clerk_ticket=t'), 'sign_up');
assert.equal(inviteMode('?__clerk_status=complete&__clerk_ticket=t'), 'used');
assert.equal(inviteMode('?__clerk_status=sign_in'), 'used');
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

// Turnstile follows the site's resolved theme.
assert.equal(turnstileTheme('dark'), 'dark');
assert.equal(turnstileTheme('light'), 'light');
assert.equal(turnstileTheme(undefined), 'light');
assert.equal(turnstileTheme('system'), 'light', 'only a resolved dark is dark');

console.log('check-invite: ok');
