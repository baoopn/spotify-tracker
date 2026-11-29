// A fake <audio>: loads, plays, pauses, seeks and ends on the simulated clock,
// with the browser's event order and play() promises.

/** @typedef {import('./clock.mjs').Clock} Clock */
/**
 * @typedef {{ durationMs: number, metaMs?: number, dataMs?: number, error?: boolean,
 *   hang?: boolean, metadataOnly?: boolean }} FakeFile
 */

export class FakeTarget {
	/** @type {Map<string, Set<() => void>>} */
	#listeners = new Map();

	/** @param {string} type @param {() => void} fn */
	addEventListener(type, fn) {
		const set = this.#listeners.get(type) ?? new Set();
		this.#listeners.set(type, set.add(fn));
	}

	/** @param {string} type @param {() => void} fn */
	removeEventListener(type, fn) {
		this.#listeners.get(type)?.delete(fn);
	}

	/** @param {string} type */
	dispatch(type) {
		for (const fn of [...(this.#listeners.get(type) ?? [])]) fn();
	}

	get listenerCount() {
		return [...this.#listeners.values()].reduce((n, s) => n + s.size, 0);
	}
}

const TIMEUPDATE_MS = 250;
const SEEK_MS = 10;

export class FakeAudio extends FakeTarget {
	preload = 'none';
	volume = 1;
	muted = false;
	paused = true;
	seeking = false;
	ended = false;
	preservesPitch = true;
	readyState = 0;
	/** @type {{ code: number } | null} */
	error = null;
	duration = NaN;
	/** play() or load() was called inside a click (matters in the iOS model). */
	unlocked = false;
	#rate = 1;
	/** @type {string | null} */
	#src = null;
	#loaded = false;
	#pos = 0;
	#since = 0;
	/** Bumped by load(): queued events of the old source are dropped. */
	#gen = 0;
	/** @type {number | undefined} */
	#endJob;
	/** @type {number | undefined} */
	#beatJob;
	/** @type {{ resolve: () => void, reject: (e: unknown) => void }[]} */
	#plays = [];
	/** @type {any} */
	#sim;

	/** @param {any} sim */
	constructor(sim) {
		super();
		this.#sim = sim;
	}

	/** @returns {Clock} */
	get #clock() {
		return this.#sim.clock;
	}

	get src() {
		return this.#src ?? '';
	}

	set src(url) {
		this.#src = url;
		this.#sim.loads.push(url);
		this.load();
	}

	/** @param {string} name */
	getAttribute(name) {
		return name === 'src' ? this.#src : null;
	}

	/** @param {string} name */
	removeAttribute(name) {
		if (name === 'src') this.#src = null;
	}

	/** @param {string} type */
	canPlayType(type) {
		return type === 'audio/unplayable' ? '' : 'maybe';
	}

	/** Sound comes out of this element (mute and volume aside). */
	get sounding() {
		return !this.paused && !this.ended && this.readyState >= 3;
	}

	get #nowPos() {
		const gone = this.sounding ? (this.#clock.now - this.#since) * this.#rate : 0;
		return Math.min(this.#pos + gone, this.duration * 1000 || Infinity);
	}

	get currentTime() {
		return this.#nowPos / 1000;
	}

	set currentTime(sec) {
		if (this.readyState < 1) return;
		this.#pos = Math.min(Math.max(0, sec * 1000), this.duration * 1000);
		this.#since = this.#clock.now;
		this.ended = false;
		this.seeking = true;
		this.#queue('seeking');
		this.#later(SEEK_MS, () => {
			this.seeking = false;
			this.dispatch('seeked');
		});
		this.#schedule();
	}

	get playbackRate() {
		return this.#rate;
	}

	set playbackRate(rate) {
		this.#hold();
		this.#rate = rate;
		this.#schedule();
	}

	load() {
		this.#gen++;
		if (this.#sim.inGesture) this.unlocked = true;
		this.#clock.cancel(this.#endJob);
		this.#clock.cancel(this.#beatJob);
		this.#rejectPlays('AbortError');
		const had = this.#loaded;
		this.#loaded = this.#src != null;
		this.readyState = 0;
		this.error = null;
		this.ended = false;
		this.seeking = false;
		this.duration = NaN;
		this.#pos = 0;
		if (had) {
			this.paused = true;
			this.#queue('emptied');
		}
		if (this.#src == null) return;
		const file = this.#file();
		if (file.hang) return;
		this.#later(file.metaMs ?? 80, () => {
			if (file.error) return this.fail();
			this.readyState = 1;
			this.duration = file.durationMs / 1000;
			this.dispatch('loadedmetadata');
			this.#buffer();
		});
	}

	/** @returns {FakeFile} */
	#file() {
		return this.#sim.file(this.#src);
	}

	/** Load the data when it is wanted: preload auto, or a play() call. */
	#buffer() {
		if (this.readyState !== 1) return;
		const file = this.#file();
		if (this.paused && (this.preload !== 'auto' || file.metadataOnly)) return;
		this.#later(file.dataMs ?? 120, () => {
			if (this.readyState !== 1) return;
			this.readyState = 4;
			this.dispatch('canplay');
			if (!this.paused) this.#begin();
		});
	}

	#begin() {
		this.#hold();
		this.#schedule();
		for (const p of this.#plays.splice(0)) p.resolve();
		this.dispatch('playing');
		this.#clock.cancel(this.#beatJob);
		this.#beat();
	}

	#beat() {
		this.#beatJob = this.#later(TIMEUPDATE_MS, () => {
			if (!this.sounding) return;
			if (!this.#sim.noTimeupdate) this.dispatch('timeupdate');
			this.#beat();
		});
	}

	play() {
		if (this.#sim.inGesture) this.unlocked = true;
		if (!this.#sim.allowPlay(this)) {
			const no = new DOMException('not allowed', 'NotAllowedError');
			const { refuseDelayMs } = this.#sim;
			if (!refuseDelayMs) return Promise.reject(no);
			return this.#clock.sleep(refuseDelayMs).then(() => Promise.reject(no));
		}
		if (this.error) return Promise.reject(new DOMException('no source', 'NotSupportedError'));
		if (this.ended) this.currentTime = 0;
		/** @type {Promise<void>} */
		const promise = new Promise((resolve, reject) => this.#plays.push({ resolve, reject }));
		if (this.paused) {
			this.#hold();
			this.paused = false;
			this.#queue('play');
			if (this.readyState >= 3) {
				this.#schedule();
				this.#later(0, () => {
					if (this.sounding) this.#begin();
				});
			} else this.#buffer();
		} else if (this.readyState >= 3) {
			for (const p of this.#plays.splice(0)) p.resolve();
		}
		return promise;
	}

	pause() {
		if (this.paused) return;
		this.#hold();
		this.paused = true;
		this.#clock.cancel(this.#endJob);
		this.#queue('timeupdate');
		this.#queue('pause');
		this.#rejectPlays('AbortError');
	}

	/** The file failed (a bad answer, or the network under a playing file). */
	fail() {
		this.#hold();
		this.error = { code: 2 };
		this.readyState = 0;
		this.#clock.cancel(this.#endJob);
		this.#rejectPlays('NotSupportedError');
		this.dispatch('error');
	}

	/** Keep the position reached so far. */
	#hold() {
		this.#pos = this.#nowPos;
		this.#since = this.#clock.now;
	}

	#schedule() {
		this.#clock.cancel(this.#endJob);
		if (!this.sounding) return;
		const left = (this.duration * 1000 - this.#nowPos) / this.#rate;
		this.#endJob = this.#clock.after(left, () => this.#finish(), 'media');
	}

	#finish() {
		this.#pos = this.duration * 1000;
		this.ended = true;
		this.paused = true;
		this.#rejectPlays('AbortError');
		// The browser's order at the end of a file.
		this.dispatch('timeupdate');
		this.dispatch('pause');
		this.dispatch('ended');
	}

	/** @param {string} name */
	#rejectPlays(name) {
		for (const p of this.#plays.splice(0)) p.reject(new DOMException(name, name));
	}

	/** @param {string} type */
	#queue(type) {
		this.#later(0, () => this.dispatch(type));
	}

	/** @param {number} ms @param {() => void} fn */
	#later(ms, fn) {
		const gen = this.#gen;
		return this.#clock.after(
			ms,
			() => {
				if (gen === this.#gen) fn();
			},
			'media'
		);
	}
}
