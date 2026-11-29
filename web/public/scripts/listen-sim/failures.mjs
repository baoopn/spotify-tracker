// Leaving, losing access and every failure around a swap.
import assert from 'node:assert/strict';
import { presenceState } from '../../src/lib/listen/presence.ts';
import { scenario } from './run.mjs';
import { ApiError } from './sim.mjs';

/** @typedef {import('./sim.mjs').Sim} Sim */

/** Joined to A, 1 s before its end, B loaded. @param {Sim} s */
async function nearEnd(s) {
	await s.mount('A', s.songs.A - 32_000);
	await s.join();
	await s.toEnd(1000);
}

/** Inside the predicted B: no snapshot since the end of A. @param {Sim} s */
async function predicting(s) {
	await nearEnd(s);
	s.silent = true;
	s.snapshot();
	await s.toEnd(-500);
	assert.equal(s.song, 'B', 'B starts on time');
}

// ---------- leaving while predicting ----------

/** @type {[string, (s: Sim) => void, string | null][]} */
const leaves = [
	['Stop', (s) => s.player.stop(), null],
	['OS pause', (s) => s.osPause(), null],
	['media key pause', (s) => s.media.pause(), null],
	['media key stop', (s) => s.media.stop(), null],
	['signed out', (s) => s.setEnabled(false), 'waiting']
];
for (const [name, leave, status] of leaves) {
	await scenario(`${name} while predicting`, async (s) => {
		await predicting(s);
		leave(s);
		await s.run(20_000);
		assert.equal(s.player.joined, false);
		assert.equal(s.song, null);
		if (status) assert.equal(s.player.status, status);
		const heard = s.segments.length;
		s.silent = false;
		await s.run(20_000);
		assert.equal(s.segments.length, heard, 'silent for good');
		assert.equal(s.credited('B'), 0);
	});
}

await scenario('Stop while predicting, then Join: live', async (s) => {
	await predicting(s);
	s.player.stop();
	s.silent = false;
	await s.run(5000);
	await s.join();
	await s.run(3000);
	assert.equal(s.song, 'B');
	assert.equal(s.player.status, 'in-sync');
});

for (const [check, status] of /** @type {const} */ ([
	['forbidden', 'access-ended'],
	['disabled', 'off'],
	['signed-out', 'waiting']
])) {
	await scenario(`access check says ${check} while predicting`, async (s) => {
		// The check runs 60 s after Join: 1 s into B.
		await s.mount('A', s.songs.A - 60_000);
		await s.join();
		await s.toEnd(500);
		s.silent = true;
		s.snapshot();
		s.check = () => check;
		await s.toEnd(-500);
		assert.equal(s.song, 'B');
		await s.run(5000);
		assert.equal(s.song, null);
		assert.equal(s.sources, 0);
		assert.equal(s.player.status, status);
		const { length } = s.requests;
		await s.run(120_000);
		assert.equal(s.requests.length, length);
	});
}

await scenario('unmounted while predicting', async (s) => {
	await predicting(s); // finish() unmounts and checks
});

await scenario('the page opened again after leaving it mid-prediction', async (s) => {
	await predicting(s);
	s.unmount();
	s.silent = false;
	const el = s.element();
	el.preload = 'auto';
	s.unmount = s.player.attach(el);
	await s.run(4000);
	assert.equal(s.song, null);
	await s.join();
	await s.run(3000);
	assert.equal(s.song, 'B');
	await s.toEnd(-3500);
	assert.equal(s.song, 'C');
	assert.equal(s.gap('B', 'C'), 0);
});

await scenario('media key play while predicting changes nothing', async (s) => {
	await predicting(s);
	s.click(() => s.media.play());
	await s.run(100);
	assert.ok(Math.abs(s.sounding[0].currentTime * 1000 - s.pos) < 400);
});

// ---------- leaving around the prefetch ----------

await scenario('Stop with /next in flight', async (s) => {
	s.answer = (kind, reply) => (kind === 'next' ? { delayMs: 3000, body: reply() } : reply());
	await s.mount('A', s.songs.A - 43_000);
	await s.join();
	await s.run(3000);
	assert.equal(s.count('next'), 1);
	s.player.stop();
	await s.run(10_000);
	assert.equal(s.sources, 1, 'the reply loads nothing');
	assert.equal(s.count('next'), 1);
});

await scenario('signed out with /next in flight', async (s) => {
	s.answer = (kind, reply) => (kind === 'next' ? { delayMs: 3000, body: reply() } : reply());
	await s.mount('A', s.songs.A - 43_000);
	await s.join();
	await s.run(3000);
	s.setEnabled(false);
	await s.run(10_000);
	assert.equal(s.sources, 0);
});

await scenario('song changes with /next in flight: reply ignored', async (s) => {
	s.answer = (kind, reply) => (kind === 'next' ? { delayMs: 4000, body: reply() } : reply());
	await s.mount('A', s.songs.A - 43_000);
	await s.join();
	await s.run(3000);
	s.play('D');
	await s.run(10_000);
	assert.equal(s.song, 'D');
	assert.equal(s.sources, 1);
});

await scenario('Stop with a song loaded: spare emptied', async (s) => {
	await nearEnd(s);
	assert.equal(s.sources, 2);
	s.player.stop();
	await s.run(500);
	assert.equal(s.sources, 1);
});

await scenario('OS pause with a song loaded: spare emptied', async (s) => {
	await nearEnd(s);
	s.osPause();
	await s.run(100);
	assert.equal(s.player.joined, false);
	assert.equal(s.sources, 1);
});

await scenario('save-data: no prefetch', async (s) => {
	await s.mount('A', s.songs.A - 43_000, true);
	await s.join();
	await s.run(50_000);
	assert.equal(s.count('next'), 0);
	assert.equal(s.song, 'B');
});

// ---------- /next answers ----------

/** @type {[string, (s: Sim, reply: () => any) => any, number][]} */
const answers = [
	['404 of an older API', () => new ApiError(404, 'http_error'), 4],
	['404 not_found', () => new ApiError(404, 'not_found'), 4],
	['500', () => new ApiError(500, 'http_error'), 4],
	['401', () => new ApiError(401, 'unauthorized'), 4],
	['403 of a proxy', () => new ApiError(403, 'http_error'), 4],
	['no network', () => new ApiError(0, 'network'), 4],
	['never answers', () => 'hang', 1],
	[
		'storage_unconfigured',
		(_s, r) => ({ ...r(), url: null, track_id: null, reason: 'storage_unconfigured' }),
		4
	],
	['unavailable', (_s, r) => ({ ...r(), url: null, track_id: null, reason: 'unavailable' }), 4],
	['not_found', (_s, r) => ({ ...r(), url: null, track_id: null, reason: 'not_found' }), 4],
	['for another song', (_s, r) => ({ ...r(), for_track_id: 'x' }), 4],
	['the current song itself', (_s, r) => ({ ...r(), track_id: r().for_track_id }), 4],
	['a type this browser cannot play', (_s, r) => ({ ...r(), content_type: 'audio/unplayable' }), 4]
];
for (const [name, answer, asks] of answers) {
	await scenario(`/next: ${name}`, async (s) => {
		s.answer = (kind, reply) => (kind === 'next' ? answer(s, reply) : reply());
		await s.mount('A', s.songs.A - 43_000);
		await s.join();
		await s.run(55_000);
		assert.equal(s.player.joined, true);
		assert.equal(s.song, 'B', 'loaded the normal way');
		const n = s.requests.filter((r) => r.kind === 'next' && r.key === 'A').length;
		assert.equal(n, asks);
		return `gap ${s.gap('A', 'B')} ms, ${n} /next, ${s.count('audio')} /audio`;
	});
}

await scenario('/next: 404 listen_disabled ends it, as /audio does', async (s) => {
	s.answer = (kind, reply) => (kind === 'next' ? new ApiError(404, 'listen_disabled') : reply());
	await s.mount('A', s.songs.A - 43_000);
	await s.join();
	await s.run(6000);
	assert.equal(s.player.status, 'off');
});

await scenario('/next: the confirm ask fails: not predicted, still adopted', async (s) => {
	s.answer = (kind, reply) =>
		kind === 'next' && s.count('next') > 1 ? new ApiError(500, 'http_error') : reply();
	await s.mount('A', s.songs.A - 52_000);
	await s.join();
	await s.run(60_000);
	assert.equal(s.song, 'B');
	assert.equal(s.count('audio'), 1);
	return `gap ${s.gap('A', 'B')} ms`;
});

// ---------- the swapped element ----------

await scenario('standby file fails to load: as today', async (s) => {
	s.files.B = { error: true };
	await s.mount('A', s.songs.A - 43_000);
	await s.join();
	await s.toEnd(2000);
	assert.equal(s.song, 'A');
	s.files.B = {};
	await s.run(10_000);
	assert.equal(s.song, 'B');
	return `gap ${s.gap('A', 'B')} ms`;
});

await scenario('standby file fails once: loaded again at the next ask', async (s) => {
	s.files.B = { error: true };
	await s.mount('A', s.songs.A - 43_000);
	await s.join();
	await s.toEnd(35_000);
	s.files.B = {};
	await s.run(40_000);
	assert.equal(s.song, 'B');
	assert.equal(s.count('audio'), 1);
	assert.ok(s.gap('A', 'B') < 50);
	return `gap ${s.gap('A', 'B')} ms, ${s.count('next')} /next`;
});

await scenario('a slow /audio reply for the old song after a swap', async (s) => {
	await s.mount('A', s.songs.A - 32_000);
	await s.join();
	await s.toEnd(20_000);
	s.answer = (kind, reply) => (kind === 'audio' ? { delayMs: 8000, body: reply() } : reply());
	s.els[0].fail(); // asks again in 5 s
	await s.run(7000);
	assert.equal(s.count('audio'), 2);
	s.next();
	await s.run(10_000);
	assert.equal(s.song, 'B', 'the late reply loads nothing');
	assert.equal(s.loads.length, 2);
});

await scenario('the swapped song has its own URL expiry', async (s) => {
	const at = (/** @type {number} */ ms) => new Date(s.clock.now + ms).toISOString();
	s.answer = (kind, reply) => ({
		...reply(),
		expires_at: at(kind === 'next' ? 300_000 : 36_000_000)
	});
	await s.mount('A', s.songs.A - 32_000);
	await s.join();
	await s.toEnd(-5000);
	s.pause();
	await s.run(400_000);
	s.resume();
	await s.run(6000);
	assert.equal(s.song, 'B');
	assert.equal(s.count('audio'), 2);
});

await scenario('standby file never loads: as today', async (s) => {
	s.files.B = { hang: true };
	await s.mount('A', s.songs.A - 43_000);
	await s.join();
	await s.toEnd(100);
	s.files.B = {};
	await s.run(10_000);
	assert.equal(s.song, 'B');
	assert.equal(s.count('audio'), 2);
	return `gap ${s.gap('A', 'B')} ms`;
});

await scenario('predicted start refused: today’s path on the old element, once', async (s) => {
	Object.assign(s.songs, { B: 60_000 });
	await nearEnd(s);
	s.refused.add(s.els[1]);
	await s.toEnd(-6000);
	assert.equal(s.song, 'B');
	assert.equal(s.player.joined, true);
	assert.equal(s.sounding[0], s.els[0]);
	const gap = s.gap('A', 'B');
	const asks = s.count('next');
	await s.toEnd(-6000);
	assert.equal(s.song, 'C');
	assert.equal(s.count('next'), asks, 'no prefetch for the rest of the visit');
	return `gap ${gap} ms, ${s.count('audio')} /audio for 3 songs`;
});

await scenario('adopted start refused: loaded on the old element', async (s) => {
	await nearEnd(s);
	s.refused.add(s.els[1]);
	s.next();
	await s.run(5000);
	assert.equal(s.song, 'B');
	assert.equal(s.sounding[0], s.els[0]);
	assert.equal(s.player.joined, true);
	return `gap ${s.gap('A', 'B')} ms, ${s.count('audio')} /audio`;
});

await scenario('refused on both elements: leaves', async (s) => {
	await nearEnd(s);
	for (const el of s.els) s.refused.add(el);
	s.next();
	await s.run(6000);
	assert.equal(s.player.joined, false);
	assert.equal(s.song, null);
});

await scenario('network error in the predicted song', async (s) => {
	await predicting(s);
	s.sounding[0].fail();
	await s.run(100);
	assert.equal(s.song, null);
	assert.equal(s.player.joined, true);
	s.silent = false;
	await s.run(5000);
	assert.equal(s.song, 'B', 'loaded the normal way');
	return `${s.count('audio')} /audio`;
});

await scenario('network error in an adopted song: loads again after 5 s', async (s) => {
	await nearEnd(s);
	s.next();
	await s.run(5000);
	s.sounding[0].fail();
	await s.run(7000);
	assert.equal(s.song, 'B');
	assert.equal(s.count('audio'), 2);
});

await scenario('old file fails while predicting, then a revert', async (s) => {
	await nearEnd(s);
	s.silent = true;
	s.snapshot();
	await s.run(600);
	s.play('A', 60_000);
	await s.run(1400);
	assert.equal(s.song, 'B');
	s.els[0].fail();
	s.silent = false;
	await s.run(12_000);
	assert.equal(s.song, 'A', 'loaded again');
	return `${s.count('audio')} /audio`;
});

await scenario('iOS: a spare unlocked by Join may play', async (s) => {
	s.ios = true;
	await nearEnd(s);
	await s.toEnd(-5000);
	assert.equal(s.song, 'B');
	assert.ok(s.gap('A', 'B') < 50);
	return `gap ${s.gap('A', 'B')} ms`;
});

await scenario('Join leaves the spare paused: a source set later does not start', async (s) => {
	await s.mount('A', 30_000);
	await s.join();
	assert.equal(s.els[1].paused, true);
	await s.toEnd(20_000);
	assert.equal(s.els[1].readyState, 4);
	assert.equal(s.els[1].paused, true);
});

// ---------- history, sound, listeners ----------

await scenario('nothing credited while predicting', async (s) => {
	// The old file is still playing, in sync, when B starts.
	s.files.A = { durationMs: s.songs.A + 5000 };
	await nearEnd(s);
	s.silent = true;
	s.snapshot();
	await s.toEnd(1);
	await s.toEnd(-100);
	const before = s.credited('A');
	for (let i = 0; i < 7; i++) {
		await s.run(1000);
		assert.equal(s.song, 'B');
		const { joined, status } = s.player;
		const ahead = s.sounding[0].currentTime * 1000 - s.pos;
		assert.ok(Math.abs(ahead) < 300, `B plays on undisturbed: ${ahead}`);
		assert.notEqual(presenceState({ joined, status, hidden: false }), 'listening');
	}
	assert.equal(s.credited('A'), before);
	assert.equal(s.credited('B'), 0);
	assert.ok(before <= s.heardMs('A') + 1);
	s.silent = false;
	await s.run(20_000);
	assert.equal(s.credited('A'), before);
	assert.ok(s.credited('B') > 0);
	return `A heard ${s.heardMs('A')} ms, credited ${before} ms`;
});

await scenario('volume and mute follow the swap', async (s) => {
	await s.mount('A', s.songs.A - 43_000);
	s.player.sound.setVolume(0.3);
	await s.join();
	s.player.sound.toggleMute();
	for (const el of s.els) assert.deepEqual([el.volume, el.muted], [0.3, true]);
	await s.toEnd(-5000);
	assert.equal(s.song, 'B');
	assert.equal(s.sounding[0].muted, true);
	s.player.sound.setVolume(0.6);
	for (const el of s.els) assert.deepEqual([el.volume, el.muted], [0.6, false]);
});

await scenario('Bao pauses right after a swap: pauses are ours, still joined', async (s) => {
	await nearEnd(s);
	await s.toEnd(-3500);
	s.pause();
	await s.run(4000);
	assert.equal(s.player.status, 'paused-by-owner');
	assert.equal(s.player.joined, true);
	s.resume();
	await s.run(5000);
	assert.equal(s.song, 'B');
	s.osPause();
	await s.run(1000);
	assert.equal(s.player.joined, false, 'a real pause still leaves');
});

await scenario('an hour of songs: steady requests', async (s) => {
	s.queue = Array.from({ length: 24 }, (_, i) => ['B', 'C', 'D'][i % 3]);
	await s.mount('A', 0);
	await s.join();
	await s.run(3_600_000);
	assert.equal(s.count('audio'), 1);
	const songs = new Set(s.segments.map((x) => x.from)).size;
	assert.ok(s.count('next') <= songs * 2);
	const heard = ['A', 'B', 'C', 'D'].reduce((n, k) => n + s.heardMs(k), 0);
	assert.ok(heard > 3_600_000 - 2000, `${heard}`);
	return `${songs} songs, ${s.count('audio')} /audio, ${s.count('next')} /next, ${s.now - 1000 - heard} ms silent`;
});
