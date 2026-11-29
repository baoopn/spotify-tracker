// Listen-along retry checks (asking again for a song's audio), run by `pnpm check`.
// Uses Node's built-in TypeScript type stripping to import the real helpers.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import {
	MISSING_PAUSED_EXTRA_MS,
	MISSING_RETRY_MS,
	RETRY_MIN_LEFT_MS,
	UNAVAILABLE_RETRY_MS,
	accessEnd,
	askAfter,
	askDue,
	askIn,
	endNote,
	hasNoAudio,
	songLeftMs
} from '../src/lib/listen/sync.ts';

const T0 = Date.parse('2026-11-26T12:00:00Z');

// songLeftMs: null with nothing to follow, Infinity without a duration.
assert.equal(songLeftMs(null, 200_000), null);
assert.equal(songLeftMs(150_000, 200_000), 50_000);
assert.equal(songLeftMs(150_000, 0), Infinity);

// askIn / askAfter: no file 60 s, unavailable 30 s, the rest not for this song.
assert.equal(MISSING_RETRY_MS, 60_000);
assert.equal(UNAVAILABLE_RETRY_MS, 30_000);
assert.deepEqual(askIn(1500, 2, T0), { atMs: T0 + 1500, attempt: 2, missing: false });
assert.deepEqual(askAfter('not_found', T0), { atMs: T0 + 60_000, attempt: 0, missing: true });
assert.deepEqual(askAfter('unavailable', T0), { atMs: T0 + 30_000, attempt: 0, missing: false });
assert.equal(askAfter('storage_unconfigured', T0), null);
assert.equal(askAfter('idle', T0), null);
assert.equal(askAfter(null, T0), null);

// askDue: the one pending request, made calmly.
const missing = { atMs: T0, attempt: 0, missing: true };
const failed = { ...missing, missing: false };
/** @type {import('../src/lib/listen/sync.ts').AskContext} */
const ctx = { nowMs: T0, leftMs: 90_000, joined: true, hidden: false, ownerPlaying: true };
/** @type {[string, import('../src/lib/listen/sync.ts').Ask | null, Partial<typeof ctx>, boolean][]} */
const cases = [
	['nothing pending', null, {}, false],
	['not yet', missing, { nowMs: T0 - 1 }, false],
	['due', missing, {}, true],
	['overdue (throttled tab)', missing, { nowMs: T0 + 600_000 }, true],
	['joined, hidden tab', missing, { hidden: true }, true],
	['not joined or stopped, visible tab', missing, { joined: false }, true],
	['not joined, hidden tab', missing, { joined: false, hidden: true }, false],
	['failed request: not joined, hidden tab', failed, { joined: false, hidden: true }, false],
	['nothing to follow', missing, { leftMs: null }, false],
	['just enough left', missing, { leftMs: RETRY_MIN_LEFT_MS }, true],
	['near the end', missing, { leftMs: RETRY_MIN_LEFT_MS - 1 }, false],
	['near the end, failed request', failed, { leftMs: 0 }, false],
	['unknown duration', missing, { leftMs: Infinity }, true],
	['paused: no file waits longer', missing, { ownerPlaying: false }, false],
	[
		'paused: no file, after 5 minutes',
		missing,
		{ ownerPlaying: false, nowMs: T0 + MISSING_PAUSED_EXTRA_MS },
		true
	],
	['paused: a failed request does not wait', failed, { ownerPlaying: false }, true]
];
for (const [name, ask, over, want] of cases) {
	assert.equal(askDue(ask, { ...ctx, ...over }), want, name);
}

// accessEnd: only the API's own codes end listening.
assert.equal(accessEnd({ status: 403, code: 'forbidden' }), 'forbidden');
assert.equal(accessEnd({ status: 404, code: 'listen_disabled' }), 'disabled');
assert.equal(accessEnd({ status: 403, code: 'http_error' }), null, 'a proxy page');
assert.equal(accessEnd({ status: 404, code: 'http_error' }), null);
assert.equal(accessEnd({ status: 401, code: 'forbidden' }), null);
assert.equal(accessEnd({ status: 503, code: 'listen_unavailable' }), null);

assert.match(endNote(true), /off/);
assert.match(endNote(false), /ended/);

assert.equal(hasNoAudio('no-audio'), true);
assert.equal(hasNoAudio('cant-play'), true);
assert.equal(hasNoAudio('loading'), false);

// One pending request per song: the player keeps a deadline, never a timer per
// failure (piled-up timers once reloaded a working source every second).
/** @param {string} file */
const timeouts = (file) =>
	readFileSync(new URL(`../src/lib/listen/${file}.ts`, import.meta.url), 'utf8').match(
		/setTimeout\(/g
	)?.length ?? 0;
for (const file of ['player.svelte', 'request', 'deck', 'handover', 'next', 'access', 'sync']) {
	assert.equal(timeouts(file), 0, `${file}: retries go through #ask`);
}
assert.equal(timeouts('standby'), 1, 'one timer, for the start and the 8 s');

console.log('check-listen-retry: ok');
