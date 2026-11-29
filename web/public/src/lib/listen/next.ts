// When to get the next song ready, and when to trust it (pure, no runes;
// tested by scripts/check-listen-next.mjs). The next song is asked for near the
// end of this one, starts on time at the predicted end, and stops again as soon
// as a snapshot says Bao hears something else. Times are monotonic (clock.ts),
// except where they are the server's own.

/** Ask for the next song with this much of the current one left. */
export const NEXT_WINDOW_MS = 40_000;
/** Ask again here: is it still next? */
export const NEXT_CONFIRM_LEFT_MS = 12_000;
/** A predicted start needs an answer at most this old. */
export const NEXT_CONFIRM_MAX_AGE_MS = 15_000;
/** Never ask sooner than this after the last request. */
export const NEXT_RETRY_MS = 10_000;
/** Requests per song, until NEXT_COUNT_MS pass without one. */
export const NEXT_MAX_ASKS = 5;
export const NEXT_COUNT_MS = 60_000;
/** No point asking with less left. */
export const NEXT_MIN_LEFT_MS = 2_000;
/** Set the one-shot timer for the start this long before it. */
export const HANDOFF_ARM_MS = 1_500;
/** The file ended this much before the song: start the next one now. */
export const HANDOFF_EARLY_MS = 400;
/** A predicted song plays at most this long without a snapshot naming it. */
export const PREDICT_MAX_MS = 8_000;
/** Predict only on a snapshot at most this old. */
export const PREDICT_SNAPSHOT_MAX_AGE_MS = 8_000;
/** The client's idea of a snapshot's age may differ this much from its time here. */
export const SNAPSHOT_AGE_SLACK_MS = 2_000;
/** The old song this close to its end is not a contradiction. */
export const END_REPORT_SLACK_MS = 1_500;

/** HTMLMediaElement.HAVE_FUTURE_DATA */
const HAVE_FUTURE_DATA = 3;

export type NextAskContext = {
	nowMs: number;
	joined: boolean;
	ownerPlaying: boolean;
	saveData: boolean;
	/** The current song plays well (nothing to slow down by loading more). */
	activeHealthy: boolean;
	/** What is left of the current song; null or Infinity when unknown. */
	leftMs: number | null;
	/** Requests made for the current song. */
	asks: number;
	lastAskMs: number;
	/** A next song is loaded. */
	loaded: boolean;
	/** When the server last named the loaded song. */
	answeredAtMs: number;
};

/** Ask the server for the next song now? */
export function nextAskDue(c: NextAskContext): boolean {
	if (!c.joined || !c.ownerPlaying || c.saveData || !c.activeHealthy) return false;
	if (c.asks >= NEXT_MAX_ASKS || c.nowMs - c.lastAskMs < NEXT_RETRY_MS) return false;
	if (c.leftMs == null || c.leftMs < NEXT_MIN_LEFT_MS || c.leftMs > NEXT_WINDOW_MS) return false;
	return (
		!c.loaded ||
		(c.leftMs <= NEXT_CONFIRM_LEFT_MS && c.nowMs - c.answeredAtMs > NEXT_CONFIRM_LEFT_MS)
	);
}

export type HandOffContext = {
	nowMs: number;
	joined: boolean;
	/** The snapshot says playing. */
	ownerPlaying: boolean;
	/** The snapshot's age by the server's clock (estimated), and since it came. */
	snapshotAgeMs: number;
	arrivedAgoMs: number;
	/** The system clock has not jumped lately. */
	steady: boolean;
	/** The snapshots come from the open stream. */
	streamLive: boolean;
	/** The loaded next song's readyState; 0 when none is loaded for this song. */
	readyState: number;
	/** How old the server's answer naming it is. */
	answerAgeMs: number;
	/** The last prediction was right. */
	trusted: boolean;
	/** The current song was in sync, or its file ended. */
	activeOk: boolean;
	activeEnded: boolean;
	/** When the current song ends; null when unknown. */
	endAtMs: number | null;
};

/** Start the next song now, set the timer for it, or leave it to the snapshot. */
export function handOff(c: HandOffContext): 'no' | 'arm' | 'start' {
	if (!c.joined || !c.ownerPlaying || !c.streamLive || !c.trusted || !c.activeOk) return 'no';
	if (!c.steady) return 'no';
	if (!(Math.max(c.snapshotAgeMs, c.arrivedAgoMs) <= PREDICT_SNAPSHOT_MAX_AGE_MS)) return 'no';
	if (Math.abs(c.snapshotAgeMs - c.arrivedAgoMs) > SNAPSHOT_AGE_SLACK_MS) return 'no';
	if (c.readyState < HAVE_FUTURE_DATA || !(c.answerAgeMs <= NEXT_CONFIRM_MAX_AGE_MS)) return 'no';
	if (c.endAtMs == null) return 'no';
	const left = c.endAtMs - c.nowMs;
	// Long past the end (a frozen tab): only a snapshot knows what plays now.
	if (left < -PREDICT_MAX_MS) return 'no';
	if (left <= 0 || (c.activeEnded && left <= HANDOFF_EARLY_MS)) return 'start';
	return left <= HANDOFF_ARM_MS ? 'arm' : 'no';
}

export type VerdictContext = {
	/** The snapshot's song; null when nothing plays. */
	trackId: string | null;
	playing: boolean;
	progressMs: number | null;
	fetchedAtMs: number;
	predictedId: string;
	oldId: string;
	oldDurationMs: number;
	/** The snapshot the prediction was made on. */
	baseFetchedAtMs: number;
	/** When the old song ends by that snapshot (the server's clock). */
	endsAtMs: number;
	/** How long ago the predicted song started; Infinity when the clock jumped. */
	elapsedMs: number;
};

/** What the latest snapshot says about the predicted song. */
export function predictionVerdict(
	c: VerdictContext
): 'pending' | 'confirmed' | 'revert' | 'drop' | 'timeout' {
	if (c.trackId === c.predictedId) return 'confirmed';
	if (c.trackId !== c.oldId) return 'drop';
	// Only newer snapshots are news, by the server's clock alone.
	if (c.fetchedAtMs > c.baseFetchedAtMs) {
		if (!c.playing) return 'revert';
		// Looped, or sought back: it ends later than thought.
		const leftMs = c.progressMs == null ? 0 : c.oldDurationMs - c.progressMs;
		const endsAtMs = c.fetchedAtMs + leftMs;
		if (leftMs > END_REPORT_SLACK_MS && endsAtMs > c.endsAtMs + END_REPORT_SLACK_MS) {
			return 'revert';
		}
	}
	return c.elapsedMs >= PREDICT_MAX_MS ? 'timeout' : 'pending';
}
