// Listen-along next-song rules (when to ask, start and stop), run by `pnpm check`.
// Uses Node's built-in TypeScript type stripping to import the real helpers.
import assert from 'node:assert/strict';
import {
	END_REPORT_SLACK_MS,
	HANDOFF_ARM_MS,
	HANDOFF_EARLY_MS,
	NEXT_CONFIRM_LEFT_MS,
	NEXT_CONFIRM_MAX_AGE_MS,
	NEXT_MAX_ASKS,
	NEXT_MIN_LEFT_MS,
	NEXT_RETRY_MS,
	NEXT_WINDOW_MS,
	PREDICT_MAX_MS,
	PREDICT_SNAPSHOT_MAX_AGE_MS,
	SNAPSHOT_AGE_SLACK_MS,
	handOff,
	nextAskDue,
	predictionVerdict
} from '../src/lib/listen/next.ts';

const T0 = Date.parse('2026-11-26T12:00:00Z');

assert.equal(NEXT_WINDOW_MS, 40_000, 'the server answers from 45 s');
assert.equal(PREDICT_MAX_MS, 8000);

// nextAskDue
/** @type {import('../src/lib/listen/next.ts').NextAskContext} */
const ask = {
	nowMs: T0,
	joined: true,
	ownerPlaying: true,
	saveData: false,
	activeHealthy: true,
	leftMs: 30_000,
	asks: 0,
	lastAskMs: -Infinity,
	loaded: false,
	answeredAtMs: 0
};
const loaded = { loaded: true, answeredAtMs: T0 - 13_000, leftMs: NEXT_CONFIRM_LEFT_MS };
/** @type {[string, Partial<typeof ask>, boolean][]} */
const asks = [
	['in the window', {}, true],
	['not joined', { joined: false }, false],
	['owner paused', { ownerPlaying: false }, false],
	['save-data', { saveData: true }, false],
	['current song not healthy', { activeHealthy: false }, false],
	['last request allowed', { asks: NEXT_MAX_ASKS - 1 }, true],
	['too many requests', { asks: NEXT_MAX_ASKS }, false],
	['too soon', { lastAskMs: T0 - NEXT_RETRY_MS + 1 }, false],
	['10 s later', { lastAskMs: T0 - NEXT_RETRY_MS }, true],
	['window edge', { leftMs: NEXT_WINDOW_MS }, true],
	['before the window', { leftMs: NEXT_WINDOW_MS + 1 }, false],
	['just enough left', { leftMs: NEXT_MIN_LEFT_MS }, true],
	['too late', { leftMs: NEXT_MIN_LEFT_MS - 1 }, false],
	['nothing to follow', { leftMs: null }, false],
	['unknown duration', { leftMs: Infinity }, false],
	['confirm', loaded, true],
	['confirm: not yet', { ...loaded, leftMs: NEXT_CONFIRM_LEFT_MS + 1 }, false],
	['confirm: fresh answer', { ...loaded, answeredAtMs: T0 - NEXT_CONFIRM_LEFT_MS }, false],
	['confirm: stale answer', { ...loaded, answeredAtMs: T0 - NEXT_CONFIRM_LEFT_MS - 1 }, true],
	['confirm: too soon', { ...loaded, lastAskMs: T0 - 5000 }, false]
];
for (const [name, over, want] of asks) assert.equal(nextAskDue({ ...ask, ...over }), want, name);

// handOff
/** @type {import('../src/lib/listen/next.ts').HandOffContext} */
const hand = {
	nowMs: T0,
	joined: true,
	ownerPlaying: true,
	snapshotAgeMs: 2000,
	arrivedAgoMs: 2000,
	steady: true,
	streamLive: true,
	readyState: 4,
	answerAgeMs: 10_000,
	trusted: true,
	activeOk: true,
	activeEnded: false,
	endAtMs: T0
};
const oldest = PREDICT_SNAPSHOT_MAX_AGE_MS;
/** @type {[string, Partial<typeof hand>, 'no' | 'arm' | 'start'][]} */
const hands = [
	['at the end', {}, 'start'],
	['just before', { endAtMs: T0 + 1 }, 'arm'],
	['arm edge', { endAtMs: T0 + HANDOFF_ARM_MS }, 'arm'],
	['earlier', { endAtMs: T0 + HANDOFF_ARM_MS + 1 }, 'no'],
	['late', { endAtMs: T0 - PREDICT_MAX_MS }, 'start'],
	['much too late', { endAtMs: T0 - PREDICT_MAX_MS - 1 }, 'no'],
	['file ended early', { activeEnded: true, endAtMs: T0 + HANDOFF_EARLY_MS }, 'start'],
	['file ended too early', { activeEnded: true, endAtMs: T0 + HANDOFF_EARLY_MS + 1 }, 'arm'],
	['end unknown', { endAtMs: null }, 'no'],
	['not joined', { joined: false }, 'no'],
	['owner paused', { ownerPlaying: false }, 'no'],
	['stream down', { streamLive: false }, 'no'],
	['untrusted', { trusted: false }, 'no'],
	['out of sync', { activeOk: false }, 'no'],
	['the clock jumped', { steady: false }, 'no'],
	['snapshot age edge', { snapshotAgeMs: oldest, arrivedAgoMs: oldest }, 'start'],
	['old snapshot', { snapshotAgeMs: oldest + 1, arrivedAgoMs: oldest }, 'no'],
	['snapshot came long ago', { snapshotAgeMs: oldest, arrivedAgoMs: oldest + 1 }, 'no'],
	['ages agree enough', { snapshotAgeMs: 2000 + SNAPSHOT_AGE_SLACK_MS }, 'start'],
	['came late', { snapshotAgeMs: 2001 + SNAPSHOT_AGE_SLACK_MS }, 'no'],
	['from the future', { snapshotAgeMs: 1999 - SNAPSHOT_AGE_SLACK_MS }, 'no'],
	['unknown snapshot age', { snapshotAgeMs: NaN }, 'no'],
	['buffered enough', { readyState: 3 }, 'start'],
	['not buffered', { readyState: 2 }, 'no'],
	['answer age edge', { answerAgeMs: NEXT_CONFIRM_MAX_AGE_MS }, 'start'],
	['old answer', { answerAgeMs: NEXT_CONFIRM_MAX_AGE_MS + 1 }, 'no'],
	['unknown answer age', { answerAgeMs: NaN }, 'no']
];
for (const [name, over, want] of hands) assert.equal(handOff({ ...hand, ...over }), want, name);

// predictionVerdict
/** @type {import('../src/lib/listen/next.ts').VerdictContext} */
const news = {
	trackId: 'old',
	playing: true,
	progressMs: 200_000,
	fetchedAtMs: T0 - 2000,
	predictedId: 'next',
	oldId: 'old',
	oldDurationMs: 200_000,
	baseFetchedAtMs: T0 - 2000,
	endsAtMs: T0,
	elapsedMs: 2000
};
const fresh = { fetchedAtMs: T0 + 1000 };
const slack = END_REPORT_SLACK_MS;
/** @type {[string, Partial<typeof news>, ReturnType<typeof predictionVerdict>][]} */
const verdicts = [
	['no news', {}, 'pending'],
	['nothing plays', { trackId: null }, 'drop'],
	['another song', { trackId: 'other' }, 'drop'],
	['another song, old news', { trackId: 'other', fetchedAtMs: T0 - 5000 }, 'drop'],
	['right', { trackId: 'next' }, 'confirmed'],
	['right, paused', { trackId: 'next', playing: false }, 'confirmed'],
	['right, after the timeout', { trackId: 'next', elapsedMs: 60_000 }, 'confirmed'],
	['old news: paused', { playing: false, fetchedAtMs: T0 - 2001 }, 'pending'],
	['the same snapshot again', { playing: false }, 'pending'],
	['paused before the end, told after it', { playing: false, fetchedAtMs: T0 - 1999 }, 'revert'],
	['paused', { ...fresh, playing: false }, 'revert'],
	['old song at its end', { ...fresh, progressMs: 200_000 - slack }, 'pending'],
	['sought back', { ...fresh, progressMs: 200_000 - slack - 1 }, 'revert'],
	['before the end, on time', { fetchedAtMs: T0 - 1900, progressMs: 198_100 }, 'pending'],
	[
		'before the end, a little late',
		{ fetchedAtMs: T0 - 1900, progressMs: 198_100 - slack },
		'pending'
	],
	[
		'before the end, sought back',
		{ fetchedAtMs: T0 - 1900, progressMs: 198_099 - slack },
		'revert'
	],
	['looped', { ...fresh, progressMs: 100 }, 'revert'],
	['looped, after the timeout', { ...fresh, progressMs: 100, elapsedMs: 60_000 }, 'revert'],
	['old news: early progress', { progressMs: 100, fetchedAtMs: T0 - 2001 }, 'pending'],
	['no progress', { ...fresh, progressMs: null }, 'pending'],
	['unreadable time', { fetchedAtMs: NaN, playing: false }, 'pending'],
	['just in time', { elapsedMs: PREDICT_MAX_MS - 1 }, 'pending'],
	['too long', { elapsedMs: PREDICT_MAX_MS }, 'timeout'],
	['the clock jumped', { elapsedMs: Infinity }, 'timeout'],
	['too long, at its end', { ...fresh, elapsedMs: PREDICT_MAX_MS }, 'timeout']
];
for (const [name, over, want] of verdicts) {
	assert.equal(predictionVerdict({ ...news, ...over }), want, name);
}

console.log('check-listen-next: ok');
