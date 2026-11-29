// The active <audio>: the one the listener hears. Wires its events, the drift
// correction and the history tracker to it, and to no other element.

import { listenAuth } from './auth.svelte';
import { postListenProgress } from './api';
import { DriftController } from './drift';
import { ProgressTracker } from './progress';

export type DeckEvents = {
	metadata: () => void;
	playing: () => void;
	time: () => void;
	/** Paused by the OS, a headset or the lock screen, not by the page. */
	paused: () => void;
	ended: () => void;
	error: () => void;
	/** The song whose heard time counts now, else null. */
	counting: () => string | null;
	/** Where the audio should be (ms) while it follows Bao, else null. */
	follow: () => number | null;
};

const HAVE_METADATA = 1;

export class Deck {
	el: HTMLAudioElement | null = null;
	/** When the audio was last moved (client time). */
	lastSeek = 0;
	readonly drift = new DriftController();
	#progress = new ProgressTracker((track_id, heard_ms, keepalive) =>
		listenAuth.withToken(keepalive, (t) => postListenProgress(t, { track_id, heard_ms }, keepalive))
	);
	#on: DeckEvents;
	/** Pause events we caused ourselves (not the OS or a headset button). */
	#quietPauses = 0;
	#unwire: () => void = () => {};

	constructor(on: DeckEvents) {
		this.#on = on;
	}

	/** Make `el` the active element. */
	use(el: HTMLAudioElement): void {
		this.flush();
		this.#unwire();
		this.el = el;
		this.#quietPauses = 0;
		this.#unwire = this.#wire(el);
		this.drift.noteSeek();
	}

	#wire(el: HTMLAudioElement): () => void {
		const on = <K extends keyof HTMLMediaElementEventMap>(type: K, fn: () => void) => {
			el.addEventListener(type, fn);
			return () => el.removeEventListener(type, fn);
		};
		const offs = [
			on('loadedmetadata', this.#on.metadata),
			on('playing', this.#on.playing),
			on('timeupdate', this.#on.time),
			on('pause', () => this.#onPause(el)),
			on('ended', this.#on.ended),
			on('error', this.#on.error),
			// History: only time heard while joined and in sync counts.
			this.#progress.attach(el, this.#on.counting),
			// Small gaps: a gentle playbackRate nudge; big ones still seek.
			this.drift.attach(el, this.#on.follow, () => (this.lastSeek = Date.now()))
		];
		return () => {
			for (const off of offs) off();
		};
	}

	/** Stop listening to its events (the heard time is sent). */
	unwire(): void {
		this.#unwire();
		this.#unwire = () => {};
	}

	/** Leaving the page. */
	release(): void {
		this.unwire();
		this.el = null;
	}

	/** Send the heard time now. */
	flush(): void {
		this.#progress.flush();
	}

	/** A source with metadata is loaded. */
	get ready(): boolean {
		return this.hasSource && (this.el?.readyState ?? 0) >= HAVE_METADATA;
	}

	get hasSource(): boolean {
		return !!this.el?.getAttribute('src');
	}

	seek(ms: number): void {
		if (!this.el) return;
		this.el.currentTime = ms / 1000;
		this.lastSeek = Date.now();
	}

	/** Pause without leaving: the pause event is ours. */
	pause(): void {
		const el = this.el;
		if (!el || el.paused) return;
		this.#quietPauses++;
		el.pause();
	}

	load(url: string): void {
		const el = this.el;
		if (!el) return;
		this.pause();
		el.src = url;
		el.load();
		// load() drops queued media events, our pause event included.
		this.#quietPauses = 0;
	}

	/** Drop the source. */
	empty(): void {
		const el = this.el;
		if (!el) return;
		this.pause();
		if (el.getAttribute('src') == null) return;
		el.removeAttribute('src');
		el.load();
		this.#quietPauses = 0;
	}

	#onPause(el: HTMLAudioElement): void {
		if (this.#quietPauses > 0) {
			this.#quietPauses--;
			return;
		}
		// A late event of an element that plays again is not a pause.
		if (!el.ended && el.paused) this.#on.paused();
	}
}
