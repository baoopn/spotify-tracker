// What the player did before the next song was loaded ahead, and must still do.
import assert from 'node:assert/strict';
import { scenario } from './run.mjs';
import { ApiError } from './sim.mjs';

/** @typedef {import('./sim.mjs').Sim} Sim */

/** When the audio was asked for (ms since the page opened). @param {Sim} s */
const asked = (s) => s.requests.filter((r) => r.kind === 'audio').map((r) => r.at);

await scenario('not joined: loads, asks for no next song, never plays', async (s) => {
	await s.mount('A', 130_000);
	await s.run(70_000);
	assert.equal(s.segments.length, 0);
	assert.equal(s.count('next'), 0);
	assert.equal(s.count('audio'), 2);
	assert.equal(s.player.ready, true);
});

await scenario('no next song known: today’s gap', async (s) => {
	s.claimed = null;
	await s.mount('A', 130_000);
	await s.join();
	await s.run(60_000);
	assert.equal(s.song, 'B');
	assert.equal(s.count('next'), 4);
	return `gap ${s.gap('A', 'B')} ms (${s.count('next')} /next, none found)`;
});

await scenario('Stop, then Join: live again', async (s) => {
	await s.mount('A', 30_000);
	await s.join();
	await s.run(10_000);
	s.player.stop();
	assert.equal(s.song, null);
	assert.equal(s.player.stopped, true);
	await s.run(5000);
	await s.join();
	await s.run(3000);
	assert.equal(s.player.status, 'in-sync');
});

await scenario('OS pause leaves; OS play joins; OS stop stops', async (s) => {
	await s.mount('A', 30_000);
	await s.join();
	s.osPause();
	await s.run(3000);
	assert.equal(s.player.joined, false);
	s.click(() => s.media.play());
	await s.run(3000);
	assert.equal(s.song, 'A');
	s.media.pause();
	assert.equal(s.player.joined, false);
	s.click(() => s.media.play());
	s.media.stop();
	await s.run(3000);
	assert.equal(s.song, null);
});

await scenario('Bao pauses and resumes, seeks', async (s) => {
	await s.mount('A', 30_000);
	await s.join();
	s.pause();
	await s.run(5000);
	assert.equal(s.player.status, 'paused-by-owner');
	assert.equal(s.player.joined, true);
	s.resume();
	await s.run(5000);
	s.play('A', 90_000);
	await s.run(6000);
	assert.equal(s.player.status, 'in-sync');
	assert.ok(Math.abs(s.sounding[0].currentTime * 1000 - s.pos) < 500);
});

await scenario('no file: again every 60 s', async (s) => {
	s.files.A = null;
	await s.mount('A', 30_000);
	await s.run(130_000);
	assert.deepEqual(asked(s), [0, 61_000, 122_000]);
});

await scenario('no file, Bao paused: every 5 minutes', async (s) => {
	s.files.A = null;
	await s.mount('A', 30_000);
	s.pause();
	await s.run(310_000);
	assert.deepEqual(asked(s), [0, 301_000]);
});

await scenario('no file, hidden tab, not joined: not asked until seen', async (s) => {
	s.files.A = null;
	s.document.hidden = true;
	await s.mount('A', 30_000);
	await s.run(100_000);
	assert.equal(s.count('audio'), 1);
	s.document.hidden = false;
	await s.run(1500);
	assert.equal(s.count('audio'), 2);
});

await scenario('file uploaded mid-song: joined listener hears it', async (s) => {
	await s.mount('A', 140_000);
	await s.join();
	s.files.B = null;
	await s.run(60_000);
	assert.equal(s.player.status, 'no-audio');
	s.files.B = {};
	await s.run(62_000);
	assert.equal(s.song, 'B');
});

await scenario('storage unavailable: again every 30 s', async (s) => {
	s.answer = (kind, reply) =>
		kind === 'audio' ? { ...reply(), url: null, reason: 'unavailable' } : reply();
	await s.mount('A', 30_000);
	await s.run(70_000);
	assert.deepEqual(asked(s), [0, 31_000, 62_000]);
});

await scenario('request failing: again every 30 s', async (s) => {
	s.answer = () => new ApiError(503, 'http_error');
	await s.mount('A', 30_000);
	await s.run(70_000);
	assert.deepEqual(asked(s), [0, 31_000, 62_000]);
});

await scenario('server still on the previous song: 3 quick repeats, then calm', async (s) => {
	const stale = { track_id: 'other0000000000000000x', reason: 'not_found', url: null };
	s.answer = (kind, reply) => (kind === 'audio' ? { ...reply(), ...stale } : reply());
	await s.mount('A', 30_000);
	await s.run(20_000);
	assert.equal(s.count('audio'), 4);
	assert.equal(s.player.status, 'no-audio');
});

await scenario('unplayable type', async (s) => {
	s.answer = (_kind, reply) => ({ ...reply(), content_type: 'audio/unplayable' });
	await s.mount('A', 30_000);
	await s.run(60_000);
	assert.equal(s.player.status, 'cant-play');
	assert.equal(s.count('audio'), 1);
});

await scenario('401: one more try with a fresh token', async (s) => {
	s.answer = () => new ApiError(401, 'unauthorized');
	await s.mount('A', 30_000);
	await s.run(10_000);
	assert.equal(s.count('audio'), 2);
	assert.equal(s.player.status, 'no-audio');
});

for (const [status, code, want] of /** @type {const} */ ([
	[403, 'forbidden', 'access-ended'],
	[404, 'listen_disabled', 'off'],
	[404, 'http_error', 'no-audio']
])) {
	await scenario(`/audio ${status} ${code}: ${want}`, async (s) => {
		await s.mount('A', 30_000);
		await s.join();
		s.answer = () => new ApiError(status, code);
		s.next();
		await s.run(5000);
		assert.equal(s.player.status, want);
		assert.equal(s.song, null);
	});
}

await scenario('access check ends it', async (s) => {
	await s.mount('A', 30_000);
	await s.join();
	s.check = () => 'forbidden';
	await s.run(62_000);
	assert.equal(s.player.status, 'access-ended');
});

await scenario('signed out', async (s) => {
	await s.mount('A', 30_000);
	await s.join();
	s.setEnabled(false);
	await s.run(5000);
	assert.equal(s.player.status, 'waiting');
});

await scenario('Join refused by the browser', async (s) => {
	await s.mount('A', 30_000);
	s.refused.add(s.els[0]);
	s.click(() => s.player.join());
	await s.run(3000);
	assert.equal(s.player.joined, false);
	assert.equal(s.segments.length, 0);
});

await scenario('network error mid-song: loads again after 5 s', async (s) => {
	await s.mount('A', 30_000);
	await s.join();
	s.sounding[0].fail();
	await s.run(7000);
	assert.equal(s.song, 'A');
	assert.equal(s.count('audio'), 2);
});

await scenario('expired URL after a long pause', async (s) => {
	await s.mount('A', 30_000);
	await s.join();
	s.pause();
	await s.run(900_000);
	s.resume();
	await s.run(6000);
	assert.equal(s.song, 'A');
	assert.equal(s.count('audio'), 2);
});
