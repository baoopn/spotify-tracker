// The second audio element (no runes): holds the next song, ready to start the
// moment this one ends. It asks the server which song that is, and owns the one
// timer for the start (rules: next.ts). The player swaps the two elements; the
// spare never plays by itself.

import { ApiError } from '../api';
import { live } from '../live.svelte';
import type { ListenAudioNext } from './types';
import { fetchListenAudioNext } from './api';
import { listenAuth } from './auth.svelte';
import { handOff, nextAskDue, type HandOffContext } from './next.ts';
import { accessEnd, expiryMs, shouldRefreshUrl } from './sync.ts';

const HAVE_METADATA = 1;

export type NextSong = {
	trackId: string;
	/** The song it follows. */
	forId: string;
	expiresAt: number | null;
	/** When the server last named it. */
	answeredAt: number;
};

/** The current song, every tick. */
export type Look = Pick<HandOffContext, 'joined' | 'ownerPlaying' | 'activeOk' | 'activeEnded'> & {
	trackId: string | null;
	/** What is left of it while Bao plays, else null. */
	leftMs: number | null;
	/** The snapshot's time on the server. */
	fetchedAtMs: number;
};

function silence(el: HTMLAudioElement): void {
	el.pause();
	if (el.getAttribute('src') == null) return;
	el.removeAttribute('src');
	el.load();
}

export class Standby {
	/** False after a wrong prediction, until a snapshot confirms a loaded song. */
	trusted = true;
	/** The browser refused to play a swapped element: no more next songs this visit. */
	off = false;
	/** When the current song ends (client time); null when unknown. */
	endAt: number | null = null;
	#spare: HTMLAudioElement | null = null;
	#next: NextSong | null = null;
	/** The song playing now, and the requests made for it. */
	#current: string | null = null;
	#asks = 0;
	#lastAsk = -Infinity;
	/** Bumped when pending replies no longer count. */
	#gen = 0;
	/** Generation of the request in flight, if any. */
	#askingGen: number | null = null;
	#timer: ReturnType<typeof setTimeout> | null = null;
	#timerAt = 0;
	#onTimer: () => void;
	#onAccessEnd: (off: boolean) => void;

	constructor(onTimer: () => void, onAccessEnd: (off: boolean) => void) {
		this.#onTimer = onTimer;
		this.#onAccessEnd = onAccessEnd;
	}

	/** `spare` is the second element; the two trade places at every swap. */
	attach(active: HTMLAudioElement, spare: HTMLAudioElement): () => void {
		this.#spare = spare;
		this.trusted = true;
		this.off = false;
		this.#current = null;
		const offs = [active, spare].map((el) => {
			const onError = () => {
				if (el === this.#spare && this.#next) this.clear();
			};
			el.addEventListener('error', onError);
			return () => el.removeEventListener('error', onError);
		});
		return () => {
			for (const off of offs) off();
			this.clear();
			this.#spare = null;
		};
	}

	/** In the Join click: lets the spare play later (iOS). It has nothing to play yet. */
	unlock(): void {
		const el = this.#spare;
		if (!el || el.getAttribute('src') != null) return;
		el.load();
		void el.play().catch(() => {});
		// play() without a source counts as playing: a source set later would start.
		el.pause();
	}

	/** Every tick: get the next song ready. True: start it now. */
	look(c: Look, nowMs = Date.now()): boolean {
		this.#observe(c.trackId, c.leftMs, nowMs);
		this.#askIfDue(c, nowMs);
		const next = this.#usable(nowMs);
		const step = handOff({
			...c,
			nowMs,
			snapshotAgeMs: live.serverNow(nowMs) - c.fetchedAtMs,
			streamLive: live.connection === 'live',
			readyState: next && next.forId === this.#current ? (this.#spare?.readyState ?? 0) : 0,
			answerAgeMs: next ? nowMs - next.answeredAt : Infinity,
			trusted: this.trusted,
			endAtMs: this.endAt
		});
		if (step === 'arm' && this.endAt != null) this.arm(this.endAt, nowMs);
		else this.disarm();
		return step === 'start';
	}

	#observe(trackId: string | null, leftMs: number | null, nowMs: number): void {
		if (trackId !== this.#current) {
			this.clear();
			this.#current = trackId;
			this.#asks = 0;
			this.#lastAsk = -Infinity;
			this.endAt = null;
		}
		if (leftMs == null || !Number.isFinite(leftMs)) this.endAt = null;
		// At the end the position stays there: keep the moment it got there.
		else if (leftMs > 0) this.endAt = nowMs + leftMs;
	}

	#askIfDue(c: Look, nowMs: number): void {
		const id = this.#current;
		if (this.off || !id || this.#askingGen === this.#gen) return;
		const { connection } = navigator as Navigator & { connection?: { saveData?: boolean } };
		const due = nextAskDue({
			...c,
			nowMs,
			saveData: !!connection?.saveData,
			activeHealthy: c.activeOk,
			asks: this.#asks,
			lastAskMs: this.#lastAsk,
			loaded: !!this.#next,
			answeredAtMs: this.#next?.answeredAt ?? 0
		});
		if (!due) return;
		this.#asks++;
		this.#lastAsk = nowMs;
		void this.#ask(id, this.#gen);
	}

	async #ask(id: string, gen: number): Promise<void> {
		this.#askingGen = gen;
		let res: ListenAudioNext | null = null;
		let end: 'forbidden' | 'disabled' | null = null;
		try {
			res = await fetchListenAudioNext(await listenAuth.getToken());
		} catch (err) {
			// A failed request (or an older API) keeps the file: its answer just ages.
			end = err instanceof ApiError ? accessEnd(err) : null;
		}
		if (this.#askingGen === gen) this.#askingGen = null;
		if (gen !== this.#gen || id !== this.#current) return;
		if (end) this.#onAccessEnd(end === 'disabled');
		else if (res?.for_track_id === id) this.#onAnswer(res, id);
	}

	#onAnswer(res: ListenAudioNext, id: string): void {
		const el = this.#spare;
		if (!el || res.reason === 'unavailable') return;
		const playable = !res.content_type || el.canPlayType(res.content_type) !== '';
		if (!res.url || !res.track_id || res.track_id === id || !playable) {
			this.clear();
			return;
		}
		if (this.#next?.trackId === res.track_id) {
			this.#next.answeredAt = Date.now();
			return;
		}
		this.clear();
		this.#next = {
			trackId: res.track_id,
			forId: id,
			expiresAt: expiryMs(res.expires_at),
			answeredAt: Date.now()
		};
		el.preload = 'auto';
		el.src = res.url;
		el.load();
	}

	/** The loaded song, when it can be played now. */
	#usable(nowMs: number): NextSong | null {
		const next = this.#next;
		const el = this.#spare;
		if (!next || !el || this.off || el.readyState < HAVE_METADATA) return null;
		return shouldRefreshUrl(next.expiresAt, nowMs) ? null : next;
	}

	/** This song is loaded and can be played now. */
	has(trackId: string | null): boolean {
		return trackId != null && this.#usable(Date.now())?.trackId === trackId;
	}

	/**
	 * Trade places: `active` becomes the spare and keeps its source until
	 * clear(). Returns the other element and the song it holds.
	 */
	trade(active: HTMLAudioElement): { el: HTMLAudioElement; song: NextSong | null } | null {
		const el = this.#spare;
		if (!el) return null;
		const song = this.#next;
		this.#spare = active;
		this.#next = null;
		this.#gen++;
		this.disarm();
		return { el, song };
	}

	/** After trading back: the spare still holds this song. */
	keep(song: NextSong): void {
		this.#next = song;
	}

	/** Run the player's tick at `atMs` (one timer at a time). */
	arm(atMs: number, nowMs = Date.now()): void {
		if (this.#timer && this.#timerAt === atMs) return;
		this.disarm();
		this.#timerAt = atMs;
		const wait = Math.max(0, atMs - nowMs);
		this.#timer = setTimeout(() => {
			this.#timer = null;
			this.#onTimer();
		}, wait);
	}

	disarm(): void {
		if (this.#timer) clearTimeout(this.#timer);
		this.#timer = null;
	}

	/** Nothing loaded, nothing pending, the spare silent and empty. */
	clear(): void {
		this.#gen++;
		this.disarm();
		this.#next = null;
		if (this.#spare) silence(this.#spare);
	}
}
