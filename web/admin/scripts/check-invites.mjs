// Invite link and invite email checks, run by `pnpm check` (node strips the TS types).
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import {
	EMAIL_LIMITS,
	canCancelLink,
	deliveryNote,
	emailErrors,
	pickEmail,
	sameEmailText
} from '../src/lib/invites.ts';

// Links: only the ones that still let someone in can be cancelled.
assert.deepEqual(
	['open', 'claimed', 'used', 'cancelled', 'expired'].filter((status) =>
		canCancelLink({ status: /** @type {import('../src/lib/invites.ts').LinkStatus} */ (status) })
	),
	['open', 'claimed']
);

// Toasts say how the email went.
const email = 'friend@example.com';
const note = (over = {}) => deliveryNote({ email, invitation_sent: true, ...over });
assert.match(note({ email_via: 'smtp' }).message, /your SMTP server/);
assert.match(note({ email_via: 'clerk' }).message, /Clerk's invite email/);
assert.equal(note({ email_via: 'none' }).tone, 'warning', 'invited, but nothing was sent');
assert.equal(note().title, 'Invitation sent', 'an API without email_via');
assert.match(note({ invitation_sent: false, email_via: 'smtp' }).message, /already has an account/);
assert.match(note({ invitation_sent: false, email_via: 'none' }).message, /No email was sent/);
assert.match(note({ invitation_sent: false }).message, /sign in at \/listen/);
assert.equal(note({ active: true, invitation_sent: false }).title, 'Access restored');
for (const n of [note(), note({ email_via: 'none' }), note({ active: true })]) {
	assert.ok(n.message.includes(email), 'names the person');
}

// The invite email: the same rules as the server.
const ok = {
	subject: 'Hi {email}',
	heading: 'H',
	message: 'Listen at {site}\n{email}',
	button: 'Go'
};
assert.deepEqual(emailErrors(ok), {});
assert.match(emailErrors({ ...ok, subject: '  ' }).subject ?? '', /Required/);
assert.match(emailErrors({ ...ok, message: 'Hi {name}' }).message ?? '', /\{name\}/);
assert.match(emailErrors({ ...ok, button: '{}' }).button ?? '', /\{\}/);
assert.match(emailErrors({ ...ok, heading: '{Email}' }).heading ?? '', /\{Email\}/, 'case matters');
assert.deepEqual(emailErrors({ ...ok, message: 'a } c {' }), {}, 'lone braces');
const max = EMAIL_LIMITS.subject;
assert.deepEqual(emailErrors({ ...ok, subject: '🎧'.repeat(max) }), {}, 'counts characters');
assert.ok(emailErrors({ ...ok, subject: '🎧'.repeat(max + 1) }).subject);
assert.equal(sameEmailText(ok, { ...ok }), true);
assert.equal(sameEmailText(ok, { ...ok, button: 'x' }), false);
assert.deepEqual(
	pickEmail({ ...ok, .../** @type {object} */ ({ is_default: true, smtp_configured: true }) }),
	ok,
	'nothing else is sent'
);

// The preview is someone's HTML: it must never run scripts or reach the admin.
const preview = readFileSync(
	new URL('../src/routes/(app)/settings/invite-email/EmailPreview.svelte', import.meta.url),
	'utf8'
);
assert.match(preview, /<iframe[^>]*\ssandbox=""[^>]*\ssrcdoc=\{/, 'sandbox="" before srcdoc');
assert.doesNotMatch(preview, /\{@html/);

console.log('invite checks: ok');
