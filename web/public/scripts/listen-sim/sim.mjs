// One simulated listener: Bao's Spotify, the server's answers, the stream of
// snapshots, two fake audio elements and the real player on a fake clock.
// Every step checks what must never happen (see #watch).
import assert from 'node:assert/strict';
import './hooks.mjs';
import { Clock, drain } from './clock.mjs';
import { FakeAudio, FakeTarget } from './audio.mjs';
import { ApiError } from './stubs.mjs';

/**
 * @typedef {'audio' | 'next'} Kind
 * @typedef {{ key: string, baseMs: number, at: number, playing: boolean, changedAt: number }} Owner
 * @typedef {{ key: string, from: number, to: number }} Segment
 */

const POLL_MS = 3000;
const LATENCY_MS = 100;
const NEXT_WINDOW_MS = 45_000;
const PREFIX = 'https://files.example/';

/** A Spotify-like id. @param {string} key */
export const idOf = (key) => key.padEnd(22, '0');
const keyOf = (/** @type {string} */ id) => id.replace(/0+$/, '');

export class Sim {
	clock = new Clock();
	connection = 'live';
	/** The page's estimate (live.svelte.ts): the smallest of the last 20 samples. */
	skewMs = 0;
	/** @type {number[]} */
	#skewSamples = [];
	/** How far the server's clock is off. */
	serverOffsetMs = 0;
	inGesture = false;
	/** iOS: an element plays only after play() or load() inside a click. */
	ios = false;
	/** Elements whose play() the browser refuses. @type {Set<FakeAudio>} */
	refused = new Set();
	/** The refusal comes this much later. */
	refuseDelayMs = 0;
	/** Check the requests for each song, by the order they were made in. */
	countedPerSong = true;
	/** No timeupdate events. */
	noTimeupdate = false;
	/** What the page stored on the device. @type {Map<string, string>} */
	stored = new Map();
	/** Durations in ms. @type {Record<string, number>} */
	songs = { A: 180_000, B: 200_000, C: 190_000, D: 170_000 };
	/** @type {Record<string, Partial<import('./audio.mjs').FakeFile> | null>} */
	files = {};
	/** @type {string[]} What Spotify really plays next. */
	queue = ['B', 'C', 'D'];
	/** What the server thinks is next; undefined: the real one. @type {string | null | undefined} */
	claimed = undefined;
	/** @type {Owner | null} */
	owner = null;
	/** Snapshots stop arriving (the stream is silent). */
	silent = false;
	/** The page gets null snapshots. */
	nullSnapshots = false;
	/** When snapshots arrived. @type {number[]} */
	snapshots = [];
	/** What Bao's player does at the end of a song. */
	onEnd = () => this.next();
	/** Snapshot fetch to page. */
	sseDelayMs = 0;
	latencyMs = LATENCY_MS;
	enabled = true;
	/** @type {(kind: Kind, reply: () => any) => any} Replace an answer. */
	answer = (_kind, reply) => reply();
	check = () => 'ok';
	/** @type {{ kind: Kind, at: number, key: string | undefined }[]} */
	requests = [];
	/** @type {{ key: string, heardMs: number, at: number, keepalive: boolean }[]} */
	progress = [];
	/** @type {Segment[]} */
	segments = [];
	/** Every source set on an element. @type {string[]} */
	loads = [];
	/** @type {FakeAudio[]} */
	els = [];
	/** @type {string[]} */
	violations = [];
	/** @type {{ at: number, status: string }[]} */
	statuses = [];
	document = Object.assign(new FakeTarget(), {
		hidden: false,
		visibilityState: 'visible',
		createElement: () => this.element()
	});
	window = new FakeTarget();
	/** @type {Record<string, () => void>} */
	media = {};
	/** @type {{ metadata: { title: string } | null, setActionHandler: Function }} */
	mediaSession = {
		metadata: null,
		setActionHandler: (/** @type {string} */ a, /** @type {() => void} */ fn) =>
			(this.media[a] = fn)
	};
	/** @type {any} */
	np = null;
	/** @type {any} */
	player = null;
	/** @type {() => void} */
	unmount = () => {};
	/** @type {number | undefined} */
	#endJob;
	/** @type {Segment | null} */
	#open = null;
	#start = 0;
	static #n = 0;

	get now() {
		return this.clock.now - this.#start;
	}

	element() {
		const el = new FakeAudio(this);
		this.els.push(el);
		return el;
	}

	/** Mount the page with `key` playing at `posMs`. @param {string} key @param {number} posMs */
	async mount(key = 'A', posMs = 0, saveData = false) {
		const g = /** @type {any} */ (globalThis);
		g.__listenSim = this;
		this.#start = this.clock.now;
		this.clock.install();
		this.clock.onStep = () => this.#watch();
		g.document = this.document;
		g.window = this.window;
		g.localStorage = {
			getItem: (/** @type {string} */ k) => this.stored.get(k) ?? null,
			setItem: (/** @type {string} */ k, /** @type {string} */ v) => this.stored.set(k, v)
		};
		g.MediaMetadata = class {
			constructor(/** @type {object} */ init) {
				Object.assign(this, init);
			}
		};
		const navigator = { connection: { saveData }, mediaSession: this.mediaSession };
		Object.defineProperty(g, 'navigator', { value: navigator, configurable: true });
		// The query gives every scenario a fresh player; its helpers keep no state.
		const url = new URL('../../src/lib/listen/player.svelte.ts', import.meta.url);
		this.player = (await import(`${url.href}?run=${++Sim.#n}`)).listenPlayer;
		const el = this.element();
		el.preload = 'auto';
		this.unmount = this.player.attach(el);
		this.play(key, posMs);
		const poll = () => {
			if (!this.silent) this.snapshot();
			this.clock.after(POLL_MS, poll);
		};
		poll();
		await this.run(1000);
	}

	// ---------- Bao ----------

	/** @param {string} key @param {number} posMs */
	play(key, posMs = 0) {
		const at = this.clock.now;
		this.owner = { key, baseMs: posMs, at, playing: true, changedAt: at };
		this.clock.cancel(this.#endJob);
		this.#endJob = this.clock.after(this.songs[key] - posMs, () => this.onEnd());
	}

	next() {
		const key = this.queue.shift();
		if (key) this.play(key);
		else if (this.owner) {
			const at = this.clock.now;
			const baseMs = this.songs[this.owner.key];
			this.owner = { ...this.owner, baseMs, at, playing: false, changedAt: at };
			this.clock.cancel(this.#endJob);
		}
	}

	pause() {
		if (!this.owner) return;
		const at = this.clock.now;
		this.owner = { ...this.owner, baseMs: this.pos, at, playing: false, changedAt: at };
		this.clock.cancel(this.#endJob);
	}

	resume() {
		if (this.owner) this.play(this.owner.key, this.owner.baseMs);
	}

	/** Playback stops: the player reports nothing (or a podcast). */
	stopPlayback() {
		this.owner = null;
		this.clock.cancel(this.#endJob);
	}

	get pos() {
		const o = this.owner;
		if (!o) return 0;
		const p = o.baseMs + (o.playing ? this.clock.now - o.at : 0);
		return Math.min(p, this.songs[o.key]);
	}

	get left() {
		return this.owner ? this.songs[this.owner.key] - this.pos : 0;
	}

	// ---------- the server ----------

	/** Bao's state now, as the page gets it. */
	makeSnapshot() {
		const o = this.owner;
		const now = this.clock.now;
		return {
			is_playing: !!o?.playing,
			progress_ms: o ? Math.round(this.pos) : null,
			fetched_at: new Date(now + this.serverOffsetMs).toISOString(),
			changed_at: o ? new Date(o.changedAt).toISOString() : null,
			track: o
				? { id: idOf(o.key), name: o.key, duration_ms: this.songs[o.key], artists: [], album: null }
				: null
		};
	}

	snapshot() {
		const np = this.nullSnapshots ? null : this.makeSnapshot();
		if (this.sseDelayMs === 0) this.deliver(np);
		else this.clock.after(this.sseDelayMs, () => this.deliver(np));
	}

	/** @param {any} np */
	deliver(np) {
		this.np = np;
		if (np) {
			this.#skewSamples = [...this.#skewSamples, Date.now() - Date.parse(np.fetched_at)].slice(-20);
			this.skewMs = Math.min(...this.#skewSamples);
		}
		this.snapshots.push(this.now);
		this.player.update(np, this.enabled);
		this.#watch();
	}

	/** A change of sign-in or access. @param {boolean} enabled */
	setEnabled(enabled) {
		this.enabled = enabled;
		this.player.update(this.np, enabled);
		this.#watch();
	}

	/** @param {string} key */
	#answerFor(key, extraMs = 0) {
		const file = this.files[key];
		if (file === null) return { url: null, expires_at: null, content_type: null };
		return {
			url: PREFIX + key,
			expires_at: new Date(this.clock.now + 900_000 + extraMs).toISOString(),
			content_type: 'audio/mpeg'
		};
	}

	#audio() {
		const o = this.owner;
		const a = o ? this.#answerFor(o.key) : { url: null, expires_at: null, content_type: null };
		return {
			track_id: o ? idOf(o.key) : null,
			...a,
			reason: a.url ? null : o ? 'not_found' : 'idle'
		};
	}

	#next() {
		const none = (/** @type {string} */ reason) => ({
			for_track_id: this.owner ? idOf(this.owner.key) : null,
			track_id: null,
			url: null,
			expires_at: null,
			content_type: null,
			reason
		});
		if (!this.owner) return none('idle');
		if (!this.owner.playing || this.left > NEXT_WINDOW_MS) return none('not_yet');
		const key = this.claimed === undefined ? this.queue[0] : this.claimed;
		if (!key) return none('none');
		const a = this.#answerFor(key, this.left);
		if (!a.url) return none('not_found');
		return { ...none(''), ...a, track_id: idOf(key), reason: null };
	}

	/** @param {Kind} kind */
	async request(kind) {
		this.requests.push({ kind, at: this.now, key: this.owner?.key });
		const reply = this.answer(kind, () => (kind === 'audio' ? this.#audio() : this.#next()));
		if (reply === 'hang') return new Promise(() => {});
		await this.clock.sleep(reply?.delayMs ?? this.latencyMs);
		if (reply instanceof Error) throw reply;
		return reply?.body ?? reply;
	}

	/** @param {Kind} kind */
	count(kind) {
		return this.requests.filter((r) => r.kind === kind).length;
	}

	/** @param {{ track_id: string, heard_ms: number }} body @param {boolean} keepalive */
	heard(body, keepalive) {
		const key = keyOf(body.track_id);
		this.progress.push({ key, heardMs: body.heard_ms, at: this.now, keepalive });
	}

	/** @param {string} url */
	file(url) {
		const key = url.slice(PREFIX.length);
		return { durationMs: this.songs[key], ...this.files[key] };
	}

	// ---------- the listener ----------

	/** @param {FakeAudio} el */
	allowPlay(el) {
		return !this.refused.has(el) && (!this.ios || el.unlocked || this.inGesture);
	}

	/** @param {() => void} fn */
	click(fn) {
		this.inGesture = true;
		fn();
		this.inGesture = false;
		this.#watch();
	}

	async join() {
		this.click(() => this.player.join());
		assert.equal(this.player.joined, true, 'joined');
		await this.run(1000);
	}

	/** The OS, a headset or the lock screen pauses what plays (no media key handler). */
	osPause() {
		for (const el of this.els) if (el.sounding) el.pause();
	}

	/** @param {number} ms */
	run(ms) {
		return this.clock.advance(ms);
	}

	/** Run until `ms` before (negative: after) the end of Bao's song. @param {number} ms */
	async toEnd(ms) {
		await this.run(this.left - ms);
	}

	/** The audio is this much behind Bao (a slow start, buffering). @param {number} ms */
	lag(ms) {
		this.sounding[0].currentTime = (this.pos - ms) / 1000;
	}

	// ---------- what was heard ----------

	get sounding() {
		return this.els.filter((el) => el.sounding);
	}

	/** The song heard now. */
	get song() {
		return this.sounding[0]?.src.slice(PREFIX.length) ?? null;
	}

	get sources() {
		return this.els.filter((el) => el.getAttribute('src') != null).length;
	}

	#watch() {
		const on = this.sounding;
		const p = this.player;
		if (on.length > 1) this.violations.push(`${this.now}: two elements audible`);
		if (on.length && !p.joined) this.violations.push(`${this.now}: audible, not joined`);
		if (on.length && (!this.enabled || ['access-ended', 'off'].includes(p.status))) {
			this.violations.push(`${this.now}: audible without access`);
		}
		if (this.statuses.at(-1)?.status !== p.status) {
			this.statuses.push({ at: this.now, status: p.status });
		}
		const key = this.song;
		if (this.#open && this.#open.key === key) {
			this.#open.to = this.now;
			return;
		}
		// The old song stopped somewhere between the last step and this one; a song
		// that ended by itself did so in this very step.
		if (this.#open) this.#open.to = this.now;
		this.#open = key ? { key, from: this.now, to: this.now } : null;
		if (this.#open) this.segments.push(this.#open);
	}

	/** ms a song was heard, between two times. @param {string} key */
	heardMs(key, from = 0, to = Infinity) {
		return this.segments
			.filter((s) => s.key === key)
			.reduce((n, s) => n + Math.max(0, Math.min(s.to, to) - Math.max(s.from, from)), 0);
	}

	/** Silence between the last sound of `a` and the next sound of `b`. @param {string} a @param {string} b */
	gap(a, b) {
		const i = this.segments.findIndex((s) => s.key === b);
		const before = this.segments.slice(0, i).findLast((s) => s.key === a);
		assert.ok(i > 0 && before, `${a} then ${b}`);
		return this.segments[i].from - before.to;
	}

	/** ms credited to a song's history. @param {string} key */
	credited(key) {
		return this.progress.filter((p) => p.key === key).reduce((n, p) => n + p.heardMs, 0);
	}

	/** What happened, for a failed scenario. */
	trace() {
		const line = (/** @type {Segment} */ x) => `${x.key} ${x.from}-${x.to}`;
		return [
			`now ${this.now}, joined ${this.player?.joined}, status ${this.player?.status}`,
			`heard: ${this.segments.map(line).join(', ')}`,
			`status: ${this.statuses.map((x) => `${x.at} ${x.status}`).join(', ')}`,
			`requests: ${this.requests.map((r) => `${r.at} ${r.kind}`).join(', ')}`,
			...this.violations
		].join('\n');
	}

	/** The checks every scenario must pass, then unmount and check nothing is left. */
	async finish() {
		for (const key of new Set(this.progress.map((p) => p.key))) {
			// Nothing credited beyond what was heard (rate nudges aside).
			const most = this.heardMs(key) * 1.05 + 300;
			assert.ok(this.credited(key) <= most, `${key}: ${this.credited(key)} > ${most}`);
		}
		const times = this.requests.filter((r) => r.kind === 'next');
		let run = 1;
		for (let i = 1; this.countedPerSong && i < times.length; i++) {
			const [a, b] = [times[i - 1], times[i]];
			run = a.key === b.key ? run + 1 : 1;
			assert.ok(run <= 5, 'next: at most 5 per song');
			if (run > 1) assert.ok(b.at - a.at >= 10_000, 'next: at least 10 s apart');
		}
		const audio = this.requests.filter((r) => r.kind === 'audio');
		for (const { at } of audio) {
			const burst = audio.filter((r) => r.at >= at && r.at < at + 10_000).length;
			assert.ok(burst <= 6, `audio: ${burst} requests in 10 s`);
		}
		this.unmount();
		await drain();
		this.#watch();
		const requests = this.requests.length;
		assert.equal(this.sounding.length, 0, 'silent after unmount');
		await this.run(60_000);
		assert.equal(this.requests.length, requests, 'no requests after unmount');
		assert.equal(this.clock.appTimers, 0, 'no timers left');
		const listeners = [...this.els, this.document, this.window];
		assert.equal(
			listeners.reduce((n, t) => n + t.listenerCount, 0),
			0,
			'no listeners left'
		);
		assert.equal(this.sources, 0, 'no sources left');
		assert.deepEqual(this.violations, []);
	}
}

export { ApiError };
