// Late events, refusals, jumping clocks: what the guards around a swap are for.
import assert from 'node:assert/strict';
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

// ---------- our pauses and the OS's ----------

for (const lag of [20, 60, 100, 300]) {
	await scenario(`predicted start refused, audio ${lag} ms behind Bao`, async (s) => {
		await nearEnd(s);
		s.lag(lag);
		s.refused.add(s.els[1]);
		await s.toEnd(-5000);
		assert.equal(s.player.joined, true);
		assert.equal(s.song, 'B');
		return `gap ${s.gap('A', 'B')} ms`;
	});
}

await scenario('iOS, spare not unlocked, audio behind Bao', async (s) => {
	await nearEnd(s);
	s.lag(100);
	s.ios = true;
	s.els[1].unlocked = false;
	await s.toEnd(-5000);
	assert.equal(s.player.joined, true);
	assert.equal(s.song, 'B');
});

await scenario('adopted start refused: our late pause is not the listener’s', async (s) => {
	await nearEnd(s);
	s.refused.add(s.els[1]);
	s.next();
	s.snapshot();
	await s.run(5000);
	assert.equal(s.player.joined, true);
	assert.equal(s.song, 'B');
});

await scenario('revert right after the swap: our late pause is not the listener’s', async (s) => {
	await nearEnd(s);
	s.lag(100);
	s.silent = true;
	s.snapshot();
	await s.run(999);
	s.play('A', 60_000);
	while (s.song !== 'B') await s.run(1);
	s.snapshot(); // before the pause event of A is out
	await s.run(3000);
	assert.equal(s.player.joined, true);
	assert.equal(s.song, 'A');
});

/** @type {[string, (s: Sim) => void][]} */
const events = [
	['a snapshot of the same song', (s) => s.snapshot()],
	['the next song', (s) => (s.next(), s.snapshot())],
	['another song', (s) => (s.play('D'), s.snapshot())]
];
for (const [name, event] of events) {
	await scenario(`OS pause, its event still on the way, then ${name}: leaves`, async (s) => {
		await nearEnd(s);
		s.osPause();
		event(s);
		await s.run(10_000);
		assert.equal(s.player.joined, false);
		assert.equal(s.song, null);
	});
}

await scenario('OS pause at the very end of the song: no prediction', async (s) => {
	await nearEnd(s);
	s.lag(100);
	await s.toEnd(0.5);
	s.osPause();
	s.clock.now += 1; // the start is due before the event is out
	s.els[0].dispatch('ended');
	await s.run(10_000);
	assert.equal(s.player.joined, false);
	assert.equal(s.heardMs('B'), 0);
});

await scenario('late refusal of the predicted element after a revert', async (s) => {
	await nearEnd(s);
	s.refused.add(s.els[1]);
	s.refuseDelayMs = 5000;
	s.silent = true;
	s.snapshot();
	await s.run(700);
	s.play('A', 60_000);
	await s.run(1800);
	s.snapshot();
	await s.run(8000);
	assert.equal(s.player.joined, true);
	assert.equal(s.song, 'A');
});

await scenario('late refusal for the previous song', async (s) => {
	await s.mount('A', 30_000);
	await s.join();
	s.pause();
	await s.run(4000);
	s.refused.add(s.els[0]);
	s.refuseDelayMs = 2000;
	s.resume();
	s.snapshot();
	await s.run(500);
	s.refused.clear();
	s.play('D');
	s.snapshot();
	await s.run(8000);
	assert.equal(s.player.joined, true);
	assert.equal(s.song, 'D');
});

await scenario('a swapped element that has played is like any other', async (s) => {
	await nearEnd(s);
	s.next();
	await s.run(5000);
	const active = s.sounding[0];
	active.fail();
	await s.run(1000);
	assert.equal(s.count('audio'), 1, 'the normal 5 s wait');
	await s.run(6000);
	assert.equal(s.sounding[0], active, 'loaded again in place');
	s.pause();
	await s.run(4000);
	s.refused.add(active);
	s.resume();
	await s.run(4000);
	assert.equal(s.player.joined, false, 'refused: leaves');
});

await scenario('an /audio reply for the old song during the prediction', async (s) => {
	// A's file ends early; Bao goes back, and A's old URL is asked for again.
	s.files.A = { durationMs: s.songs.A - 6000 };
	s.answer = (kind, reply) =>
		kind === 'audio'
			? { ...reply(), expires_at: new Date(s.clock.now + 90_000).toISOString() }
			: reply();
	await s.mount('A', s.songs.A - 42_000);
	await s.join();
	await s.toEnd(5000);
	assert.equal(s.player.status, 'ended');
	s.answer = (kind, reply) => (kind === 'audio' ? { delayMs: 10_500, body: reply() } : reply());
	s.play('A', s.songs.A - 9000);
	s.snapshot();
	await s.run(10);
	assert.equal(s.count('audio'), 2);
	await s.toEnd(1000);
	s.silent = true;
	s.snapshot();
	await s.toEnd(-3000);
	assert.equal(s.song, 'B', 'the reply loads nothing');
});

// ---------- clocks ----------

for (const step of [-3_600_000, -60_000, -5000, 5000, 3_600_000]) {
	await scenario(`clock set by ${step / 1000} s while predicting: at most 8 s`, async (s) => {
		await predicting(s);
		s.clock.wallOffsetMs += step;
		await s.run(60_000);
		const wrong = s.heardMs('B');
		assert.ok(wrong <= 8000, `${wrong}`);
		s.silent = false;
		await s.run(70_000); // the skew estimate recovers (live.svelte.ts)
		assert.equal(s.song, 'B', 'and on');
		return `B unconfirmed for ${wrong} ms`;
	});
}

for (const step of [-3_600_000, -5000, -1500, 1500, 5000, 3_600_000]) {
	await scenario(`clock set by ${step / 1000} s near the end: no prediction`, async (s) => {
		await nearEnd(s);
		s.clock.wallOffsetMs += step;
		s.silent = true;
		await s.run(9000);
		assert.equal(s.heardMs('B'), 0);
		s.silent = false;
		await s.run(100_000);
		assert.equal(s.song, 'B');
		assert.equal(s.player.status, 'in-sync');
	});
}

for (const offset of [-7_200_000, -900, 900, 7_200_000]) {
	await scenario(`server clock off by ${offset} ms`, async (s) => {
		s.serverOffsetMs = offset;
		s.sseDelayMs = 250;
		await s.mount('A', s.songs.A - 40_000);
		await s.join();
		await s.toEnd(-1000);
		assert.equal(s.song, 'B');
		await s.run(5000);
		assert.equal(s.player.status, 'in-sync');
		assert.ok(s.gap('A', 'B') < 50);
		return `gap ${s.gap('A', 'B')} ms`;
	});
}

await scenario('skew estimate 5 s off: first contradicting snapshot still counts', async (s) => {
	await predicting(s);
	s.play('A', 60_000);
	s.skewMs -= 5000;
	const np = s.makeSnapshot();
	s.np = np;
	s.player.update(np, true);
	await s.run(100);
	assert.equal(s.song, 'A');
});

await scenario('paused before the end, told after it', async (s) => {
	await nearEnd(s);
	s.silent = true;
	s.snapshot();
	await s.run(500);
	s.pause();
	const np = s.makeSnapshot();
	await s.run(800);
	assert.equal(s.song, 'B');
	s.deliver(np);
	assert.equal(s.song, null);
	return `wrong for ${s.heardMs('B')} ms`;
});

await scenario('a tab frozen across the end: not started late', async (s) => {
	await nearEnd(s);
	s.silent = true;
	s.snapshot();
	s.clock.freeze(20_000);
	await s.run(5000);
	assert.equal(s.heardMs('B'), 0);
});

await scenario('a tab frozen while predicting: silent on waking', async (s) => {
	await predicting(s);
	s.clock.freeze(20_000);
	await s.run(300);
	assert.equal(s.song, null);
});

await scenario('slept while predicting: silent on waking, until a snapshot', async (s) => {
	await predicting(s);
	s.clock.wallOffsetMs += 600_000; // the monotonic clock may stand still meanwhile
	await s.run(300);
	assert.equal(s.song, null);
});

await scenario('no timeupdate: the timer keeps the 8 s', async (s) => {
	s.noTimeupdate = true;
	await predicting(s);
	await s.run(20_000);
	assert.equal(s.heardMs('B'), 8000);
});

await scenario('timers once a minute: timeupdate keeps the 8 s', async (s) => {
	await nearEnd(s);
	s.silent = true;
	s.snapshot();
	s.clock.throttleMs = 60_000;
	await s.toEnd(-100);
	if (s.song !== 'B') s.els[0].dispatch('ended'); // at the latest when the file ends
	assert.equal(s.song, 'B');
	s.clock.cancelApp();
	await s.run(20_000);
	assert.ok(s.heardMs('B') <= 8250, `${s.heardMs('B')}`);
});

// ---------- the rest of the page ----------

await scenario(
	'a slow confirm reply during the prediction leaves the old song alone',
	async (s) => {
		await s.mount('A', s.songs.A - 16_000);
		await s.join();
		s.answer = (kind, reply) =>
			kind === 'next' && s.count('next') > 1 ? { delayMs: 4000, body: reply() } : reply();
		await s.toEnd(700);
		assert.equal(s.count('next'), 2);
		s.silent = true;
		s.snapshot();
		await s.run(300);
		s.play('A', 60_000);
		await s.run(3500);
		assert.equal(s.song, 'B');
		s.snapshot();
		await s.run(500);
		assert.equal(s.song, 'A');
		assert.equal(s.count('audio'), 1);
	}
);

await scenario('refused after a revert to an element that never played', async (s) => {
	s.songs.B = 60_000;
	s.files.B = { durationMs: 500 };
	await nearEnd(s);
	s.next();
	s.play('B', 45_000); // adopted past the end of its file, so never played
	s.snapshot();
	await s.run(2000);
	s.refused.add(s.els[1]);
	await s.toEnd(500);
	s.silent = true;
	s.snapshot();
	await s.toEnd(-100);
	assert.equal(s.song, 'C');
	s.play('B', 100);
	s.snapshot();
	await s.run(100);
	assert.equal(s.player.joined, true);
	s.silent = false;
	s.next();
	await s.run(6000);
	assert.equal(s.song, 'D');
});

await scenario('adopted past the end of its file: still joined', async (s) => {
	s.files.B = { durationMs: 500 };
	await nearEnd(s);
	s.play('B', 3000);
	s.snapshot();
	await s.run(3000);
	assert.equal(s.player.joined, true);
	assert.equal(s.player.status, 'ended');
});

await scenario('media key play with a song loaded: not loaded again', async (s) => {
	await nearEnd(s);
	s.click(() => s.media.play());
	assert.equal(s.els[1].readyState, 4);
});

await scenario('lock screen shows the song that is confirmed', async (s) => {
	await predicting(s);
	assert.equal(s.mediaSession.metadata?.title, 'A');
	s.silent = false;
	await s.run(3000);
	assert.equal(s.mediaSession.metadata?.title, 'B');
	await s.toEnd(20_000);
	s.next();
	await s.run(3000);
	assert.equal(s.mediaSession.metadata?.title, 'C', 'adopted too');
});

await scenario('adopted after the old file failed: Join works after leaving', async (s) => {
	await nearEnd(s);
	s.els[0].fail();
	assert.equal(s.player.ready, false);
	s.next();
	s.snapshot();
	await s.run(1000);
	assert.equal(s.song, 'B');
	s.osPause();
	await s.run(100);
	assert.equal(s.player.ready, true);
	await s.join();
	assert.equal(s.song, 'B');
});

await scenario('Stop while predicting: only metadata is loaded', async (s) => {
	await predicting(s);
	s.player.stop();
	s.silent = false;
	await s.run(5000);
	const on = s.els.filter((el) => el.getAttribute('src') != null);
	assert.deepEqual(
		on.map((el) => [el.preload, el.readyState]),
		[['metadata', 1]]
	);
});

await scenario('stored volume and mute', async (s) => {
	s.stored.set('st-public:listen-volume', '0.25').set('st-public:listen-muted', '1');
	await s.mount('A', 30_000);
	for (const el of s.els) assert.deepEqual([el.volume, el.muted], [0.25, true]);
});

await scenario('Join again by media key: one access check a minute', async (s) => {
	await s.mount('A', 30_000);
	let checks = 0;
	s.check = () => (checks++, 'ok');
	await s.join();
	s.click(() => s.media.play());
	await s.run(61_000);
	assert.equal(checks, 1);
});

await scenario('401 and signed out: the page waits for the sign-in', async (s) => {
	s.check = () => 'signed-out';
	s.answer = () => new ApiError(401, 'unauthorized');
	await s.mount('A', 30_000);
	await s.run(10_000);
	assert.equal(s.count('audio'), 1);
	assert.notEqual(s.player.status, 'no-audio');
});

await scenario('/next: idle clears the loaded song', async (s) => {
	s.answer = (kind, reply) =>
		kind === 'next' && s.count('next') > 1
			? { for_track_id: null, track_id: null, url: null, reason: 'idle' }
			: reply();
	await s.mount('A', s.songs.A - 45_000);
	await s.join();
	await s.toEnd(5000);
	assert.equal(s.sources, 1);
});

await scenario('a blip to nothing and back keeps the request count', async (s) => {
	s.claimed = null;
	await s.mount('A', s.songs.A - 43_000);
	await s.join();
	for (let i = 0; i < 12; i++) {
		s.nullSnapshots = i % 2 === 0;
		s.snapshot();
		await s.run(3000);
	}
	const asks = s.requests.filter((r) => r.kind === 'next').map((r) => r.at);
	for (let i = 1; i < asks.length; i++) assert.ok(asks[i] - asks[i - 1] >= 10_000, `${asks}`);
	return `${asks.length} /next`;
});
