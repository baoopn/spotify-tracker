// The real listen-along player against a simulated Bao, server and browser,
// run by `pnpm check` (add --verbose for the table of results). What must never
// happen, in any scenario, is checked by listen-sim/sim.mjs after every step.
import assert from 'node:assert/strict';
import { presenceState } from '../src/lib/listen/presence.ts';
import { scenario, report } from './listen-sim/run.mjs';
import { idOf } from './listen-sim/sim.mjs';
import './listen-sim/basics.mjs';

/** @typedef {import('./listen-sim/sim.mjs').Sim} Sim */

/** Joined to A with `ms` left. @param {Sim} s @param {number} ms */
async function joinNear(s, ms = 50_000) {
	await s.mount('A', s.songs.A - ms - 2000);
	await s.join();
}

/**
 * Joined, and 300 ms into the predicted B. The snapshots stop before the end,
 * so only the test decides what the page hears next.
 * @param {Sim} s
 */
async function predictB(s) {
	await joinNear(s, 30_000);
	await s.toEnd(1000);
	s.silent = true;
	s.snapshot();
	await s.toEnd(-300);
	assert.equal(s.song, 'B', 'B starts on time');
}

/** Presence while the page waits for a snapshot: never listening. @param {Sim} s */
const listening = (s) =>
	presenceState({ joined: s.player.joined, status: s.player.status, hidden: false }) ===
	'listening';

// ---------- natural ends ----------

await scenario('natural end: no gap, right song, old source dropped', async (s) => {
	await joinNear(s);
	await s.toEnd(-100);
	assert.equal(s.song, 'B');
	assert.equal(s.sources, 2, 'old source kept until the snapshot');
	assert.equal(listening(s), false);
	await s.run(4000);
	assert.equal(s.sources, 1);
	assert.equal(s.player.status, 'in-sync');
	assert.ok(listening(s));
	assert.equal(s.count('audio'), 1);
	assert.equal(s.count('next'), 2);
	assert.equal(s.loads.length, 2, 'the confirm ask loads nothing again');
	assert.ok(s.gap('A', 'B') < 50);
	return `gap ${s.gap('A', 'B')} ms, 1 /audio, 2 /next`;
});

await scenario('four songs in a row', async (s) => {
	Object.assign(s.songs, { B: 60_000, C: 60_000, D: 60_000 });
	await joinNear(s);
	await s.run(170_000);
	assert.deepEqual([...new Set(s.segments.map((x) => x.key))], ['A', 'B', 'C', 'D']);
	const gaps = [s.gap('A', 'B'), s.gap('B', 'C'), s.gap('C', 'D')];
	assert.ok(Math.max(...gaps) < 50, `${gaps}`);
	assert.equal(s.count('audio'), 1);
	assert.ok(s.credited('C') > 45_000);
	return `gaps ${gaps.join(', ')} ms, 1 /audio, ${s.count('next')} /next`;
});

await scenario('slow stream: boundary follows the snapshots', async (s) => {
	s.sseDelayMs = 400;
	await joinNear(s);
	await s.run(60_000);
	assert.ok(s.gap('A', 'B') < 50);
	return `gap ${s.gap('A', 'B')} ms`;
});

await scenario('timers throttled to 1 s (hidden tab)', async (s) => {
	s.document.hidden = true;
	s.clock.throttleMs = 1000;
	await joinNear(s);
	await s.run(60_000);
	assert.equal(s.song, 'B');
	assert.ok(s.gap('A', 'B') < 1100);
	return `gap ${s.gap('A', 'B')} ms`;
});

await scenario('file shorter than the song (200 ms): next starts at once', async (s) => {
	s.files.A = { durationMs: s.songs.A - 200 };
	await joinNear(s);
	await s.run(60_000);
	assert.ok(s.gap('A', 'B') < 50);
	return `gap ${s.gap('A', 'B')} ms`;
});

await scenario('file shorter than the song (2 s): next starts on time', async (s) => {
	s.files.A = { durationMs: s.songs.A - 2000 };
	await joinNear(s);
	await s.toEnd(1);
	assert.equal(s.song, null);
	await s.toEnd(-1000);
	assert.equal(s.song, 'B');
	const early = s.segments.find((x) => x.key === 'B');
	assert.equal(early?.from, 52_000, 'at the end of the song');
	return `gap ${s.gap('A', 'B')} ms (2 s of it is the file)`;
});

await scenario('file longer than the song: cut at the end', async (s) => {
	s.files.A = { durationMs: s.songs.A + 5000 };
	await joinNear(s);
	await s.run(60_000);
	assert.ok(
		s.progress.every((p) => !p.keepalive),
		'a swap sends with a fresh token'
	);
	assert.ok(s.gap('A', 'B') < 50);
	return `gap ${s.gap('A', 'B')} ms`;
});

await scenario('two very short songs', async (s) => {
	Object.assign(s.songs, { B: 12_000, C: 9000 });
	await joinNear(s);
	await s.run(80_000);
	assert.equal(s.song, 'D');
	assert.ok(Math.max(s.gap('A', 'B'), s.gap('B', 'C'), s.gap('C', 'D')) < 50);
	return `gaps < 50 ms, ${s.count('next')} /next`;
});

// ---------- wrong predictions (each row of the design's edge cases) ----------

await scenario('wrong song, no snapshot at all: at most 8 s', async (s) => {
	s.claimed = 'C';
	await joinNear(s, 30_000);
	await s.toEnd(500);
	s.silent = true;
	s.snapshot();
	await s.run(40_000);
	const wrong = s.heardMs('C');
	assert.ok(wrong <= 8000 && wrong > 7000, `${wrong}`);
	assert.equal(s.player.status, 'ended');
	s.silent = false;
	await s.run(5000);
	assert.equal(s.song, 'B', 'back with the first snapshot');
	return `wrong for ${wrong} ms`;
});

await scenario('right song, no snapshot for 20 s: resumes when confirmed', async (s) => {
	await predictB(s);
	await s.run(20_000);
	assert.equal(s.song, null);
	s.snapshot();
	await s.run(200);
	assert.equal(s.song, 'B');
	s.silent = false;
	await s.run(3000);
	assert.equal(s.player.status, 'in-sync');
	assert.equal(s.count('audio'), 1, 'nothing loaded again');
});

await scenario('timed out, then Bao turns out to be on the old song', async (s) => {
	await joinNear(s, 30_000);
	await s.toEnd(700);
	s.silent = true;
	s.snapshot();
	await s.run(600);
	s.play('A', 40_000);
	await s.run(20_000);
	assert.equal(s.song, null);
	s.silent = false;
	await s.run(4000);
	assert.equal(s.song, 'A');
	assert.equal(s.count('audio'), 1);
	return `B heard ${s.heardMs('B')} ms`;
});

await scenario('queue edited after the last answer', async (s) => {
	s.claimed = 'C';
	await joinNear(s);
	await s.run(60_000);
	assert.equal(s.song, 'B');
	const wrong = s.heardMs('C');
	assert.ok(wrong > 0 && wrong <= 3100, `${wrong}`);
	const c = s.segments.find((x) => x.key === 'C');
	const news = s.snapshots.find((at) => at > (c?.from ?? 0));
	assert.equal(c?.to, news, 'stopped at the first snapshot that says so');
	assert.equal(s.credited('C'), 0);
	return `wrong for ${wrong} ms, then B after ${s.gap('C', 'B')} ms`;
});

await scenario('queue edited before the confirm ask: replaced', async (s) => {
	s.claimed = 'C';
	await joinNear(s);
	await s.toEnd(20_000);
	s.claimed = undefined;
	await s.run(30_000);
	assert.equal(s.heardMs('C'), 0);
	assert.ok(s.gap('A', 'B') < 50);
	return `gap ${s.gap('A', 'B')} ms`;
});

await scenario('queue emptied before the confirm ask: cleared', async (s) => {
	await joinNear(s);
	await s.toEnd(20_000);
	s.claimed = null;
	await s.toEnd(5000);
	assert.equal(s.sources, 1);
	await s.run(15_000);
	assert.equal(s.song, 'B');
	return `gap ${s.gap('A', 'B')} ms (as without a next song)`;
});

await scenario('seek back in the last second, unseen: revert', async (s) => {
	await joinNear(s, 30_000);
	await s.toEnd(700);
	s.silent = true;
	s.snapshot();
	await s.run(300);
	s.play('A', 60_000);
	await s.run(1500);
	assert.equal(s.song, 'B');
	s.silent = false;
	await s.run(3000);
	assert.equal(s.song, 'A');
	assert.equal(s.credited('B'), 0);
	await s.run(2000);
	assert.equal(s.player.status, 'in-sync');
	await s.toEnd(-3500);
	assert.equal(s.song, 'B', 'untrusted: adopted on the snapshot');
	assert.equal(s.count('audio'), 1, 'never loaded again');
	const b = s.segments.filter((x) => x.key === 'B');
	return `wrong for ${b[0].to - b[0].from} ms`;
});

await scenario('seek back near the end, seen: no prediction', async (s) => {
	await joinNear(s, 30_000);
	await s.toEnd(4000);
	s.play('A', 60_000);
	await s.run(10_000);
	assert.equal(s.heardMs('B'), 0);
	assert.equal(s.song, 'A');
});

await scenario('pause near the end, seen: no prediction', async (s) => {
	await joinNear(s, 30_000);
	await s.toEnd(4000);
	s.pause();
	await s.run(20_000);
	assert.equal(s.heardMs('B'), 0);
	assert.equal(s.player.status, 'paused-by-owner');
	s.resume();
	await s.run(12_000);
	assert.equal(s.song, 'B');
	return `gap ${s.gap('A', 'B')} ms`;
});

await scenario('pause in the last second, unseen: revert, silent', async (s) => {
	await joinNear(s, 30_000);
	await s.toEnd(700);
	s.silent = true;
	s.snapshot();
	await s.run(300);
	s.pause();
	await s.run(1500);
	assert.equal(s.song, 'B');
	s.silent = false;
	await s.run(3000);
	assert.equal(s.song, null);
	assert.equal(s.player.joined, true);
	const wrong = s.heardMs('B');
	s.resume();
	await s.run(6000);
	assert.equal(s.song, 'B', 'and on');
	return `wrong for ${wrong} ms`;
});

await scenario('Spotify reports the old song 2 s late, once', async (s) => {
	await joinNear(s, 30_000);
	await s.toEnd(500);
	s.silent = true;
	s.snapshot();
	await s.run(1200);
	const now = s.makeSnapshot();
	const track = { ...now.track, id: idOf('A'), duration_ms: s.songs.A };
	s.deliver({ ...now, track, progress_ms: s.songs.A - 2000 });
	await s.run(200);
	assert.equal(s.song, null, 'stopped; A is at its end too');
	s.silent = false;
	await s.run(5000);
	assert.equal(s.song, 'B');
	assert.equal(s.player.status, 'in-sync');
	assert.equal(s.count('audio'), 1);
});

await scenario('repeat-one, no next song', async (s) => {
	s.claimed = null;
	s.queue = ['A'];
	await joinNear(s, 30_000);
	await s.run(40_000);
	assert.equal(s.heardMs('B'), 0);
	assert.equal(s.song, 'A');
	assert.equal(s.count('audio'), 1);
	return `${s.count('next')} /next`;
});

await scenario('repeat-one, server names another song: wrong once only', async (s) => {
	s.songs.A = 60_000;
	s.claimed = 'B';
	s.queue = ['A', 'A', 'A'];
	await joinNear(s, 30_000);
	await s.run(160_000);
	const wrong = s.segments.filter((x) => x.key === 'B');
	assert.equal(wrong.length, 1);
	assert.ok(wrong[0].to - wrong[0].from <= 4000);
	assert.equal(s.song, 'A');
	return `wrong for ${wrong[0].to - wrong[0].from} ms, once`;
});

await scenario('trusted again after a confirmed song', async (s) => {
	Object.assign(s.songs, { B: 60_000, C: 60_000 });
	s.claimed = 'D';
	await joinNear(s, 30_000);
	await s.toEnd(-5000); // wrong: untrusted
	s.claimed = undefined;
	await s.toEnd(-5000); // C, adopted on the snapshot
	const adopted = s.gap('B', 'C');
	await s.toEnd(-5000); // D, predicted again
	assert.ok(adopted > 50 && s.song === 'D');
	const d = s.segments.filter((x) => x.key === 'D');
	const c = s.segments.findLast((x) => x.key === 'C');
	assert.ok(d.at(-1) && c && d[d.length - 1].from - c.to < 50);
	return `adopt gap ${adopted} ms, then ${d[d.length - 1].from - c.to} ms`;
});

for (const gone of ['a podcast (no track)', 'nothing (no snapshot data)']) {
	await scenario(`next is ${gone}: dropped`, async (s) => {
		await joinNear(s);
		s.onEnd = () => s.stopPlayback();
		await s.toEnd(1);
		if (gone.startsWith('nothing')) s.nullSnapshots = true;
		await s.run(10_000);
		assert.equal(s.song, null);
		assert.equal(s.sources, 0);
		assert.equal(s.player.status, 'waiting');
		assert.equal(s.credited('B'), 0);
		return `wrong for ${s.heardMs('B')} ms`;
	});
}

await scenario('last song, playback stops', async (s) => {
	s.queue = [];
	await joinNear(s);
	await s.run(70_000);
	assert.equal(s.song, null);
	assert.deepEqual([...new Set(s.segments.map((x) => x.key))], ['A']);
});

// ---------- snapshot first ----------

await scenario('skip in the last 40 s to the loaded song: at once', async (s) => {
	await joinNear(s);
	await s.toEnd(25_000);
	s.next();
	await s.run(3100);
	assert.equal(s.song, 'B');
	assert.equal(s.gap('A', 'B'), 0);
	assert.equal(s.count('audio'), 1);
	return 'gap 0 ms after the snapshot';
});

await scenario('skip in the last 40 s to another song: as today', async (s) => {
	await joinNear(s);
	await s.toEnd(25_000);
	s.play('D');
	await s.run(5000);
	assert.equal(s.song, 'D');
	assert.equal(s.sources, 1);
	return `gap ${s.gap('A', 'D')} ms`;
});

await scenario('skip early (over 40 s left): as today', async (s) => {
	await joinNear(s, 100_000);
	await s.run(10_000);
	s.next();
	await s.run(5000);
	assert.equal(s.count('next'), 0);
	assert.equal(s.song, 'B');
	return `gap ${s.gap('A', 'B')} ms`;
});

await scenario('crossfade: Spotify is 6 s early, then adopt', async (s) => {
	await joinNear(s);
	await s.toEnd(6000);
	s.next();
	await s.run(3500);
	assert.equal(s.song, 'B');
	assert.equal(s.gap('A', 'B'), 0);
});

await scenario('only metadata loaded (iPhone): adopt on the snapshot', async (s) => {
	s.files.B = { metadataOnly: true };
	await joinNear(s);
	await s.run(60_000);
	assert.equal(s.song, 'B');
	assert.equal(s.count('audio'), 1);
	return `gap ${s.gap('A', 'B')} ms`;
});

for (const connection of ['polling', 'reconnecting', 'connecting']) {
	await scenario(`stream ${connection}: no prediction`, async (s) => {
		s.connection = connection;
		await joinNear(s);
		await s.toEnd(1);
		s.silent = true;
		await s.run(3000);
		assert.equal(s.heardMs('B'), 0);
		s.silent = false;
		await s.run(4000);
		assert.equal(s.song, 'B');
	});
}

await scenario('snapshots stopped 9 s before the end: no prediction', async (s) => {
	await joinNear(s);
	await s.toEnd(10_000);
	s.silent = true;
	await s.run(15_000);
	assert.equal(s.heardMs('B'), 0);
});

await scenario('URL about to expire: loaded the normal way', async (s) => {
	s.answer = (kind, reply) =>
		kind === 'next'
			? { ...reply(), expires_at: new Date(s.clock.now + 61_000).toISOString() }
			: reply();
	await joinNear(s, 45_000);
	await s.run(60_000);
	assert.equal(s.song, 'B');
	assert.equal(s.count('audio'), 2);
});

await import('./listen-sim/failures.mjs');
await import('./listen-sim/guards.mjs');
report('check-listen-player');
