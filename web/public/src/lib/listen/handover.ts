// From one song to the next without a pause: swaps the active element with the
// standby's, either when a snapshot names the loaded song (adopt) or on time at
// the predicted end (predict), and swaps back when a snapshot disagrees.

import type { NowPlaying } from '../types';
import { mono } from './clock.ts';
import type { Deck } from './deck';
import { PREDICT_MAX_MS, predictionVerdict } from './next.ts';
import { Standby, type Look, type NextSong } from './standby';
import { seekTarget, type ListenStatus } from './sync.ts';

/** A start less late than this plays from the beginning. */
const START_SEEK_MS = 300;

/** The next song plays, but no snapshot has named it yet. */
type Prediction = {
	song: NextSong;
	/** The element with the old song, its source kept in case it was wrong. */
	old: HTMLAudioElement;
	oldId: string;
	oldDurationMs: number;
	/** The snapshot it was made on: its time, and the old song's end (server clock). */
	baseFetchedAtMs: number;
	endsAtMs: number;
	/** When it started (monotonic). */
	startedAt: number;
	/** The system clock jumped since: nothing can be timed. */
	shaky: boolean;
};

/** What the player does for a handover. */
export type HandoverHost = {
	np: () => NowPlaying | null;
	trackId: () => string | null;
	/** Bao's position in the snapshot's song (ms). */
	target: () => number | null;
	setStatus: (status: ListenStatus) => void;
	/** Another element is active now. */
	swapped: () => void;
	/** Replies on their way for the old song's audio no longer count. */
	expire: () => void;
	/** A snapshot named this song: it is the current one. */
	own: (song: NextSong) => void;
	/** Load a song the normal way. */
	changeTrack: (id: string | null) => void;
	/** Play the active element. */
	play: () => void;
	tick: () => void;
	/** The active element failed (its error event came while it was not active). */
	error: () => void;
	endAccess: (off: boolean) => void;
};

export class Handover {
	#deck: Deck;
	#host: HandoverHost;
	#standby: Standby;
	#prediction: Prediction | null = null;
	/** Swapped-in elements the browser has not let play yet. */
	#unproven = new Set<HTMLAudioElement>();

	constructor(deck: Deck, host: HandoverHost) {
		this.#deck = deck;
		this.#host = host;
		this.#standby = new Standby(host.tick, host.endAccess);
	}

	/** Both elements: the active one and the spare. */
	attach(active: HTMLAudioElement, spare: HTMLAudioElement): () => void {
		this.#unproven.clear();
		this.#use(active);
		return this.#standby.attach(active, spare);
	}

	/** Inside the Join click. */
	unlock(): void {
		this.#standby.unlock();
	}

	/** The active element plays. */
	proven(): void {
		if (this.#deck.el) this.#unproven.delete(this.#deck.el);
	}

	/** A song plays that no snapshot has named yet. */
	get predicting(): boolean {
		return !!this.#prediction;
	}

	#use(el: HTMLAudioElement): void {
		this.#deck.use(el);
		this.#host.swapped();
	}

	/** Every tick: get the next song ready, start it on time. True: it started. */
	look(c: Omit<Look, 'activeEnded'>): boolean {
		const old = this.#deck.el;
		return !!old && this.#standby.look({ ...c, activeEnded: old.ended }) && this.#predict(old);
	}

	/** The old song is over: play the loaded one before any snapshot names it. */
	#predict(old: HTMLAudioElement): boolean {
		const { endAt } = this.#standby;
		const np = this.#host.np();
		if (!np || endAt == null) return false;
		const next = this.#standby.trade(old);
		if (!next?.song) return false;
		const { el, song } = next;
		const fetchedAtMs = Date.parse(np.fetched_at);
		const oldDurationMs = np.track?.duration_ms ?? 0;
		this.#host.expire();
		this.#prediction = {
			song,
			old,
			oldId: song.forId,
			oldDurationMs,
			baseFetchedAtMs: fetchedAtMs,
			endsAtMs: fetchedAtMs + oldDurationMs - (np.progress_ms ?? 0),
			startedAt: mono(),
			shaky: false
		};
		this.#use(el);
		this.#unproven.add(el);
		// Nobody is in sync until a snapshot says so (presence, history).
		this.#host.setStatus('loading');
		const lateMs = Math.max(0, mono() - endAt);
		if (Math.abs(el.currentTime * 1000 - lateMs) > START_SEEK_MS) this.#deck.seek(lateMs);
		this.#host.play();
		old.pause();
		this.#standby.arm(mono() + PREDICT_MAX_MS);
		return true;
	}

	/** Compare the prediction with the latest snapshot. True: there is none (any more). */
	settled(): boolean {
		const p = this.#prediction;
		if (!p) return true;
		const np = this.#host.np();
		if (!this.#standby.clock.check()) p.shaky = true;
		const verdict = predictionVerdict({
			trackId: np?.track?.id ?? null,
			playing: !!np?.is_playing,
			progressMs: np?.progress_ms ?? null,
			fetchedAtMs: Date.parse(np?.fetched_at ?? ''),
			predictedId: p.song.trackId,
			oldId: p.oldId,
			oldDurationMs: p.oldDurationMs,
			baseFetchedAtMs: p.baseFetchedAtMs,
			endsAtMs: p.endsAtMs,
			elapsedMs: p.shaky ? Infinity : mono() - p.startedAt
		});
		switch (verdict) {
			case 'confirmed':
				this.#prediction = null;
				this.#standby.clear();
				this.#own(p.song);
				return true;
			case 'revert':
				this.#standby.trusted = false;
				this.#swapBack(p);
				this.#standby.keep(p.song);
				if (p.old.error) this.#host.error();
				return true;
			case 'drop':
				this.#standby.trusted = false;
				this.#host.changeTrack(np?.track?.id ?? null);
				return true;
			case 'timeout':
				// Keeps both songs: a later snapshot may still settle it.
				this.#deck.pause();
				this.#host.setStatus('ended');
		}
		return false;
	}

	/** Bao's new song is the loaded one: play it at once. False: it is not. */
	adopt(id: string | null): boolean {
		const old = this.#deck.el;
		if (!old || this.#prediction || !this.#standby.has(id)) return false;
		const next = this.#standby.trade(old);
		if (!next?.song) return false;
		const { el, song } = next;
		this.#use(el);
		this.#unproven.add(el);
		this.#own(song);
		const target = this.#host.target();
		const durationMs = el.duration * 1000;
		if (this.#host.np()?.is_playing && target != null && target < durationMs) {
			this.#deck.seek(seekTarget(target, durationMs));
			this.#host.play();
		}
		this.#standby.clear();
		return true;
	}

	#own(song: NextSong): void {
		this.#standby.trusted = true;
		this.#host.own(song);
	}

	/** The old song's element again; the other one stops. */
	#swapBack(p: Prediction): void {
		const { el } = this.#deck;
		this.#prediction = null;
		if (!el) return;
		this.#standby.trade(el);
		this.#use(p.old);
		el.pause();
		this.#host.setStatus('loading');
	}

	/** Nothing predicted, nothing loaded. */
	drop(): void {
		if (this.#prediction) this.#swapBack(this.#prediction);
		this.#standby.clear();
	}

	/**
	 * The active element failed or may not play (`refused`). After a swap the
	 * old one takes over, as without a swap. False: there was no swap.
	 */
	failed(refused: boolean): boolean {
		const { el } = this.#deck;
		if (!el || !(this.#prediction || this.#unproven.has(el))) return false;
		// What takes over is the last resort: refused too, the listener leaves.
		this.#unproven.clear();
		if (refused) this.#standby.off = true;
		if (this.#prediction) {
			this.drop();
			this.#host.tick();
			return true;
		}
		const old = this.#standby.trade(el)?.el;
		if (old) this.#use(old);
		this.#host.changeTrack(this.#host.trackId());
		return true;
	}
}
