// Time that never jumps. Ages and deadlines of the next song use it; Date.now()
// moves when the system clock is set, and after a sleep.

export const mono = (): number => performance.now();

/** The two clocks may differ by this much from one check to the next. */
export const CLOCK_STEP_MS = 1000;
/**
 * After a jump, Bao's position is off until the skew estimate has only newer
 * samples (live.svelte.ts: 20 of them, one every 3 s).
 */
export const CLOCK_SETTLE_MS = 70_000;

/** Notices a system clock that was set, or a machine that slept. */
export class SteadyClock {
	#gap: number | null = null;
	#shakyUntil = -Infinity;

	/** Call often. False after a jump, until positions are sound again. */
	check(monoMs = mono(), wallMs = Date.now()): boolean {
		const gap = wallMs - monoMs;
		if (this.#gap != null && Math.abs(gap - this.#gap) > CLOCK_STEP_MS) {
			this.#shakyUntil = monoMs + CLOCK_SETTLE_MS;
		}
		this.#gap = gap;
		return monoMs >= this.#shakyUntil;
	}
}
