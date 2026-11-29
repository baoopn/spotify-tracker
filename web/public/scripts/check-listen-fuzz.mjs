// The real listen-along player under random use, network and browser trouble, run
// by `pnpm check` with fixed seeds. More: check-listen-fuzz.mjs FROM TO
import assert from 'node:assert/strict';
import { ApiError, Sim } from './listen-sim/sim.mjs';

const FROM = Number(process.argv[2] ?? 1);
const TO = Number(process.argv[3] ?? 60);
const KEYS = ['A', 'B', 'C', 'D', 'E', 'F'];
/** Positions and ages are unsound this long after the system clock was set. */
const SETTLE_MS = 70_000;

/** A seeded random number generator (mulberry32). @param {number} a */
function random(a) {
	return () => {
		a = (a + 0x6d2b79f5) | 0;
		let t = Math.imul(a ^ (a >>> 15), 1 | a);
		t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
		return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
	};
}

/** @param {number} seed */
async function run(seed) {
	const r = random(seed * 7919);
	const int = (/** @type {number} */ n) => Math.floor(r() * n);
	const chance = (/** @type {number} */ p) => r() < p;
	const song = () => KEYS[int(KEYS.length)];
	const s = new Sim();
	/** @type {string[]} */
	const log = [];
	/** @type {string[]} */
	const bad = [];
	const note = (/** @type {string} */ m) => log.push(`${s.now} ${m}`);
	const fail = (/** @type {string} */ m) => bad.length < 20 && bad.push(`${s.now} ${m}`);

	s.songs = {};
	for (const k of KEYS) {
		s.songs[k] = chance(0.2) ? 3000 + int(12_000) : 30_000 + int(60_000);
		if (chance(0.4)) {
			const durationMs = Math.max(500, s.songs[k] + int(6000) - 3000);
			s.files[k] = { durationMs, metaMs: 20 + int(400), dataMs: 20 + int(1500) };
		}
		if (chance(0.07)) s.files[k] = null;
	}
	s.queue = Array.from({ length: 60 }, song);
	s.ios = chance(0.2);
	s.serverOffsetMs = int(20_000) - 10_000;
	let calm = false;
	let jumpedAt = -Infinity;
	/** The listener wants to hear it. */
	let wants = false;
	let finished = false;

	s.answer = (kind, reply) => {
		const x = calm ? 1 : r();
		if (x < 0.06) return new ApiError(500, 'http_error');
		if (x < 0.1) return new ApiError(0, 'network');
		if (x < 0.4) return { delayMs: int(6000), body: reply() };
		if (x < 0.43 && kind === 'next') {
			return { ...reply(), url: null, track_id: null, reason: 'none' };
		}
		return reply();
	};
	s.onEnd = () => {
		if (chance(0.15) && s.owner) s.play(s.owner.key);
		else s.next();
	};

	await s.mount('A', int(s.songs.A - 1000));
	const { clock } = s;
	const watch = clock.onStep;
	/** The song heard that the page's snapshot does not name, and since when. */
	let unnamed = { key: '', since: 0 };
	clock.onStep = () => {
		watch();
		const key = s.song;
		if (key && !wants && s.enabled) fail('audible, not wanted');
		if (wants && !s.player.joined && !finished) {
			fail('left by itself');
			wants = false;
		}
		const named = s.np?.track?.name ?? null;
		if (!key || key === named) unnamed = { key: '', since: s.now };
		else if (key !== unnamed.key) unnamed = { key, since: s.now };
		else if (s.now - unnamed.since > 8300) fail('unnamed song for over 8 s');
		if (!s.player.joined && s.sources > 1) fail('spare loaded, not joined');
	};

	let newest = -Infinity;
	const deliver = s.deliver.bind(s);
	s.deliver = (np) => {
		const [heard, before] = [s.segments.at(-1), s.song];
		deliver(np);
		if (!np) return;
		const at = Date.parse(np.fetched_at) - s.serverOffsetMs - (clock.now - s.now);
		const name = np.track?.name ?? null;
		const ending = np.is_playing && np.progress_ms >= s.songs[name] - 1500;
		const settled = s.now - jumpedAt > SETTLE_MS && at >= newest;
		if (
			s.song &&
			s.song === before &&
			s.song !== name &&
			heard &&
			at > heard.from + 700 &&
			!ending &&
			settled
		) {
			fail(`contradiction ignored: ${s.song} heard, ${name} named`);
		}
		newest = Math.max(newest, at);
	};

	const join = () => {
		// A click lets what it plays play from then on.
		if (s.player.ready) {
			for (const el of s.els) if (el.getAttribute('src') != null) s.refused.delete(el);
		}
		s.click(() => s.player.join());
		if (s.player.joined) wants = true;
	};
	const near = (/** @type {number} */ ms) => {
		if (s.owner?.playing) s.play(s.owner.key, Math.max(0, s.songs[s.owner.key] - ms));
	};
	/** Runs `act` only when the listener's own action is meant. @param {() => void} act */
	const leave = (act) => {
		wants = false;
		act();
	};
	/** @type {Record<string, () => void>} */
	const acts = {
		join: () => wants || join(),
		joinAgain: () => wants || join(),
		mediaPlay: join,
		stop: () => chance(0.5) && leave(() => s.player.stop()),
		osPause: () => chance(0.5) && s.song && s.np?.is_playing && leave(() => s.osPause()),
		mediaPause: () => chance(0.3) && leave(() => s.media.pause()),
		skip: () => s.next(),
		jump: () => {
			const k = song();
			s.play(k, int(s.songs[k]));
		},
		atEnd: () => near(int(5000)),
		nearEnd: () => near(15_000 + int(15_000)),
		nearEnd2: () => near(15_000 + int(15_000)),
		back: () => s.owner?.playing && s.play(s.owner.key),
		pause: () => s.pause(),
		resume: () => s.resume(),
		queue: () => s.queue.unshift(song()),
		claim: () => (s.claimed = chance(0.6) ? undefined : song()),
		silent: () => {
			s.silent = true;
			clock.after(int(20_000), () => (s.silent = false));
		},
		delay: () => (s.sseDelayMs = chance(0.5) ? 0 : int(2500)),
		outOfOrder: () => {
			const np = s.makeSnapshot();
			clock.after(int(6000), () => s.deliver(np));
		},
		stream: () => {
			s.connection = 'reconnecting';
			clock.after(int(15_000), () => (s.connection = 'live'));
		},
		lag: () => s.song && s.lag(int(400)),
		fileFails: () => {
			const el = s.els[int(s.els.length)];
			if (el.readyState) el.fail();
		},
		refuse: () => {
			for (const el of s.els) if (el.getAttribute('src') == null && s.song) s.refused.add(el);
		},
		clock: () => {
			clock.wallOffsetMs += int(20_000) - 10_000;
			jumpedAt = s.now;
		},
		throttle: () => {
			s.document.hidden = chance(0.5);
			clock.throttleMs = chance(0.5) ? 1 : 1000;
		},
		remount: () => {
			if (chance(0.8)) return;
			leave(() => s.unmount());
			const el = s.element();
			el.preload = 'auto';
			s.unmount = s.player.attach(el);
			s.deliver(s.np);
		},
		signOut: () => {
			if (chance(0.7)) return;
			leave(() => s.setEnabled(false));
			clock.after(3000, () => s.setEnabled(true));
		},
		nothing: () => chance(0.5) && s.stopPlayback()
	};
	const names = Object.keys(acts);
	try {
		for (let i = 0; i < 40; i++) {
			const name = names[int(names.length)];
			note(name);
			acts[name]();
			const x = r();
			if (s.owner?.playing && x < 0.5) await s.run(Math.max(1, s.left + int(3000) - 2000));
			else await s.run(x < 0.8 ? int(4000) : int(20_000));
		}
		// Calm again: the listener must end up hearing Bao's song.
		calm = true;
		s.silent = s.document.hidden = false;
		s.sseDelayMs = 0;
		s.connection = 'live';
		s.claimed = undefined;
		clock.throttleMs = 1;
		s.onEnd = () => s.next();
		s.stopPlayback();
		for (const k of KEYS) {
			s.songs[k] = Math.max(s.songs[k], 60_000);
			s.files[k] = { durationMs: s.songs[k] };
		}
		await s.run(30_000);
		s.play('E');
		await s.run(3200);
		s.play('F');
		await s.run(45_000);
		if (!s.player.joined) join();
		await s.run(5000);
		if (s.song !== s.owner?.key) fail(`stuck: ${s.song} heard, not ${s.owner?.key}`);
		finished = true;
		const asks = s.requests.filter((q) => q.kind === 'next');
		for (const { at } of asks) {
			const burst = asks.filter((q) => q.at >= at && q.at < at + 60_000).length;
			if (burst > 12) fail(`${burst} /next in a minute`);
		}
		s.countedPerSong = false; // a song that comes back is the same one for its key
		await s.finish();
	} catch (err) {
		fail(String(/** @type {Error} */ (err).stack));
	}
	if (bad.length) console.error([`seed ${seed}`, ...log, s.trace(), ...bad].join('\n'));
	return bad.length === 0;
}

let ok = true;
for (let seed = FROM; seed <= TO; seed++) ok = (await run(seed)) && ok;
assert.ok(ok, 'see the seeds above');
console.log(`check-listen-fuzz: ok (seeds ${FROM}-${TO})`);
