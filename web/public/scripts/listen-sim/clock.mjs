// A fake clock: Date.now() and every timer run on simulated time.

const realImmediate = setImmediate;
/** Let every pending promise callback run. */
export const drain = () => new Promise((r) => realImmediate(r));

/** @typedef {{ id: number, at: number, every: number, fn: () => void, owner: string }} Job */

export class Clock {
	now = Date.parse('2026-11-26T12:00:00Z');
	/** @type {Map<number, Job>} */
	#jobs = new Map();
	#id = 1;
	/** Browsers run a hidden tab's timers only this often. */
	throttleMs = 1;
	/** Runs after every step. */
	onStep = () => {};

	/** @param {number} at @param {() => void} fn @param {string} owner @param {number} every */
	add(at, fn, owner = 'world', every = 0) {
		const id = this.#id++;
		this.#jobs.set(id, { id, at: Math.max(at, this.now), every, fn, owner });
		return id;
	}

	/** @param {number} ms @param {() => void} fn @param {string} owner */
	after(ms, fn, owner = 'world') {
		return this.add(this.now + ms, fn, owner);
	}

	/** @param {number | undefined} id */
	cancel(id) {
		if (id != null) this.#jobs.delete(id);
	}

	/** @param {number} ms */
	sleep(ms) {
		return /** @type {Promise<void>} */ (new Promise((r) => this.after(ms, r, 'net')));
	}

	/** The player's own timers still running. */
	get appTimers() {
		return [...this.#jobs.values()].filter((j) => j.owner === 'app').length;
	}

	/** @param {number} ms */
	async advance(ms) {
		const end = this.now + ms;
		await drain();
		for (;;) {
			const next = this.#due(end);
			if (!next) break;
			this.now = next.at;
			if (next.every) next.at += next.every;
			else this.#jobs.delete(next.id);
			next.fn();
			await drain();
			this.onStep();
		}
		this.now = end;
		this.onStep();
	}

	/** @param {number} end */
	#due(end) {
		/** @type {Job | null} */
		let next = null;
		for (const j of this.#jobs.values()) {
			if (j.at <= end && (!next || j.at < next.at)) next = j;
		}
		return next;
	}

	/** @param {number} at */
	#slow(at) {
		return Math.ceil(at / this.throttleMs) * this.throttleMs;
	}

	/** Replace the global clock and timers. */
	install() {
		const g = /** @type {any} */ (globalThis);
		Date.now = () => this.now;
		g.setTimeout = (/** @type {() => void} */ fn, ms = 0) =>
			this.add(this.#slow(this.now + Math.max(1, Math.trunc(ms))), fn, 'app');
		g.setInterval = (/** @type {() => void} */ fn, ms = 0) =>
			this.add(this.#slow(this.now + ms), fn, 'app', Math.max(ms, this.throttleMs));
		g.clearTimeout = g.clearInterval = (/** @type {number} */ id) => this.cancel(id);
	}
}
