// The listen-along player: two <audio> elements that take turns following Bao's
// Spotify playback (rules: sync.ts, drift.ts, next.ts). Only the active one is
// heard and wired (deck.ts); the other gets the next song ready (handover.ts).
// Listeners only join, stop, mute and set the volume.

import { untrack } from 'svelte';
import { live } from '../live.svelte';
import type { NowPlaying } from '../types';
import { AccessWatch } from './access';
import { mono } from './clock.ts';
import { Deck } from './deck';
import { Handover } from './handover';
import { presenceTrackId } from './presence';
import {
	CHECK_MS,
	DRIFT_MS,
	askDue,
	askIn,
	audioNote,
	endNote,
	hasNoAudio,
	joinSeekMs,
	nextStatus,
	type Ask,
	type ListenStatus,
	seekTarget,
	shouldRefreshUrl,
	songLeftMs,
	syncAction
} from './sync.ts';
import { setMediaMetadata, setupMediaSession } from './media';
import { requestAudio } from './request';
import { Sound } from './sound.svelte';
import type { NextSong } from './standby';

export type { ListenStatus } from './sync.ts';

const ERROR_RETRIES = 3;
const ERROR_BACKOFF_MS = 5000;

class ListenPlayer {
	joined = $state(false);
	status = $state<ListenStatus>('waiting');
	note = $state<string | null>(null);
	/** A source with metadata is loaded: Join can play inside the click (iOS). */
	ready = $state(false);
	stopped = $state(false); // after Stop streaming: Join starts live again
	readonly sound = new Sound();

	#np: NowPlaying | null = null;
	#enabled = false;
	#accessEnded = false;
	/** Track whose audio is (being) loaded; undefined = none yet. */
	#trackId: string | null | undefined = undefined;
	/** Bumped on every track change, so stale replies are ignored. */
	#gen = 0;
	#expiresAt: number | null = null;
	/** Generation of the request in flight, if any. */
	#fetchingGen: number | null = null;
	/** The pending request for this song, if any (made by the tick). */
	#ask: Ask | null = null;
	#errors = 0;
	#loop: ReturnType<typeof setInterval> | null = null;
	#access = new AccessWatch(
		(off) => this.#endAccess(off),
		() => this.#reset()
	);
	#deck: Deck = new Deck({
		metadata: () => this.#onMetadata(),
		playing: () => {
			this.#handover.proven();
			this.#tick();
		},
		time: () => {
			if (this.#handover.predicting) this.#tick(); // also when timers are throttled
		},
		paused: () => {
			// Paused by the OS, a headset or the lock screen while Bao plays: leave.
			if (this.joined && this.#np?.is_playing) this.#leave();
		},
		ended: () => {
			if (this.joined && !this.#handover.predicting) this.status = 'ended';
			this.#tick();
		},
		error: () => this.#onError(),
		counting: () =>
			this.joined && !this.#handover.predicting && this.status === 'in-sync'
				? presenceTrackId(this.#trackId)
				: null,
		follow: () =>
			this.joined && !this.#handover.predicting && this.#np?.is_playing ? this.#target() : null
	});
	#handover: Handover = new Handover(this.#deck, {
		np: () => this.#np,
		trackId: () => this.#trackId ?? null,
		target: () => this.#target(),
		setStatus: (status) => (this.status = status),
		swapped: () => (this.ready = this.#deck.ready),
		expire: () => this.#gen++,
		own: (song) => this.#own(song),
		changeTrack: (id) => this.#changeTrack(id),
		play: () => this.#play(),
		tick: () => this.#tick(),
		error: () => this.#onError(),
		endAccess: (off) => this.#endAccess(off)
	});

	/** The <audio> attachment, untracked: reading volume or mute must not re-run it. */
	attach = (el: HTMLAudioElement) => untrack(() => this.#attach(el));

	#attach(el: HTMLAudioElement): () => void {
		const spare = document.createElement('audio');
		const detachSound = this.sound.attach([el, spare]);
		const detachHandover = this.#handover.attach(el, spare);
		this.#loop = setInterval(() => this.#tick(), CHECK_MS);
		setupMediaSession(
			() => this.join(),
			() => {
				this.#leave();
				this.#deck.pause();
			},
			() => this.stop()
		);

		return () => {
			this.#deck.unwire();
			this.#stopAll();
			this.#deck.release();
			detachHandover();
			detachSound();
		};
	}

	/** Called with every now-playing snapshot; `enabled` = signed in and allowed. */
	update(np: NowPlaying | null, enabled: boolean): void {
		this.#np = np;
		if (!enabled) {
			if (this.#enabled) this.#reset();
			this.#enabled = false;
			return;
		}
		this.#enabled = true;
		if (this.#accessEnded) return;
		this.#deck.notePause();
		const id = np?.track?.id ?? null;
		// While predicting, the tick compares the song instead.
		if (id !== this.#trackId && !this.#handover.predicting) {
			if (!this.joined || !this.#handover.adopt(id)) this.#changeTrack(id);
		}
		this.#tick();
	}

	/** The Join button: must call play() synchronously in the click (autoplay rules). */
	join(): void {
		const { el } = this.#deck;
		// Only with a loaded source, so play() runs inside the click (iOS).
		if (!el || this.#accessEnded || !this.ready || !el.src || this.#handover.predicting) return;
		this.joined = true;
		this.stopped = false;
		el.preload = 'auto';
		this.#access.start();
		const at = joinSeekMs(this.#target(), el.duration * 1000);
		if (at != null && this.#deck.ready) this.#deck.seek(at);
		// Play in the gesture (unlocks iOS); the next tick pauses again if Bao is paused.
		const gen = this.#gen;
		this.#deck.play().then(
			() => this.#tick(),
			(err) => this.#onPlayRejected(el, gen, err)
		);
		this.#handover.unlock();
	}

	/** Stop streaming (not a pause): drop the audio, reload only its metadata for Join. */
	stop(): void {
		if (!this.#deck.el || !this.joined) return;
		this.joined = false;
		this.stopped = true;
		this.#access.stop();
		this.#handover.drop();
		this.#deck.el.preload = 'metadata';
		this.#changeTrack(this.#trackId ?? null);
	}

	// ---------- track and audio URL ----------

	#target(): number | null {
		const np = this.#np;
		return this.#deck.drift.target(np, live.serverNow(), np?.track?.duration_ms ?? 0);
	}

	#changeTrack(id: string | null): void {
		this.#gen++;
		this.#trackId = id;
		this.#errors = 0;
		this.#ask = null;
		this.#clearSource();
		setMediaMetadata(this.#np?.track);
		if (!id) {
			this.status = 'waiting';
			this.note = audioNote('idle');
			return;
		}
		this.status = 'loading';
		this.note = null;
		void this.#loadAudio(this.#gen, 0, false);
	}

	/** A snapshot named the loaded song: it is the current one now. */
	#own(song: NextSong): void {
		this.#gen++;
		this.#trackId = song.trackId;
		this.#expiresAt = song.expiresAt;
		this.#errors = 0;
		this.#ask = null;
		this.status = 'loading';
		this.note = null;
		setMediaMetadata(this.#np?.track);
	}

	/**
	 * GET /listen/audio for the current track; `andPlay` resumes after a URL refresh.
	 * A repeat changes nothing on the page until its answer.
	 */
	async #loadAudio(gen: number, attempt: number, andPlay: boolean): Promise<void> {
		const { el } = this.#deck;
		if (!el || gen !== this.#gen || this.#fetchingGen === gen) return;
		this.#fetchingGen = gen;
		this.#ask = null;
		const res = await requestAudio({
			trackId: this.#trackId,
			attempt,
			canPlay: (type) => el.canPlayType(type) !== '',
			shown: () => ({ status: this.status, note: this.note }),
			stale: () => gen !== this.#gen
		});
		if (this.#fetchingGen === gen) this.#fetchingGen = null;
		if (!res || gen !== this.#gen || this.#accessEnded) return;
		if (res === 'forbidden' || res === 'disabled') {
			this.#endAccess(res === 'disabled');
			return;
		}
		this.status = res.status;
		this.note = res.note;
		this.#ask = res.ask;
		if (!res.url) return;
		this.#expiresAt = res.expiresAt;
		this.ready = false;
		this.#deck.load(res.url);
		if (andPlay && this.joined) this.#play();
	}

	#tick(): void {
		if (!this.#enabled || this.#accessEnded) return;
		this.#deck.notePause();
		if (!this.#handover.settled()) return;
		const { el } = this.#deck;
		if (!el) return;
		const np = this.#np;
		const target = this.#target();
		const ownerPlaying = !!np?.is_playing && target != null;
		const leftMs = songLeftMs(target, np?.track?.duration_ms ?? 0);
		const ask = this.#ask;
		const due = askDue(ask, {
			nowMs: Date.now(),
			leftMs,
			joined: this.joined,
			hidden: document.hidden,
			ownerPlaying
		});
		if (due) void this.#loadAudio(this.#gen, ask.attempt, false);
		const started = this.#handover.look({
			trackId: this.#trackId ?? null,
			joined: this.joined,
			ownerPlaying,
			leftMs: ownerPlaying ? leftMs : null,
			fetchedAtMs: Date.parse(np?.fetched_at ?? ''),
			activeOk: this.status === 'in-sync' || this.status === 'ended'
		});
		if (started) return;
		const { hasSource } = this.#deck;
		// The file ran out: wait for the next song, unless Bao went back.
		if (el.ended && (target == null || target >= el.duration * 1000 - DRIFT_MS)) {
			if (this.joined) this.status = 'ended';
			return;
		}
		const action = syncAction({
			joined: this.joined && hasSource,
			ownerPlaying,
			audioPaused: el.paused,
			audioReady: this.#deck.ready,
			audioMs: el.currentTime * 1000,
			targetMs: target,
			audioDurationMs: el.duration * 1000,
			msSinceSeek: mono() - this.#deck.lastSeek
		});

		switch (action.kind) {
			case 'pause':
				this.#deck.pause();
				break;
			case 'ended':
				this.#deck.pause();
				this.status = 'ended';
				return;
			case 'play':
				if (shouldRefreshUrl(this.#expiresAt, Date.now())) {
					// A pending or failed request keeps its own pace.
					if (!this.#ask && !hasNoAudio(this.status)) void this.#loadAudio(this.#gen, 0, true);
					return;
				}
				this.#deck.seek(action.toMs);
				this.#play();
				break;
			case 'seek':
				this.#deck.seek(action.toMs);
				break;
		}
		this.#updateStatus(el, ownerPlaying, target);
	}

	#updateStatus(el: HTMLAudioElement, ownerPlaying: boolean, target: number | null): void {
		const next = nextStatus({
			current: this.status,
			hasTrack: !!this.#trackId,
			targetMs: target,
			ownerPlaying,
			joined: this.joined,
			hasSource: this.#deck.hasSource,
			paused: el.paused,
			readyState: el.readyState,
			driftMs: target == null ? 0 : Math.abs(el.currentTime * 1000 - target)
		});
		if (next === 'waiting') this.note = this.#trackId ? null : audioNote('idle');
		this.status = next;
	}

	#play(): void {
		const { el } = this.#deck;
		const gen = this.#gen;
		this.#deck.play().catch((err) => this.#onPlayRejected(el, gen, err));
	}

	#onPlayRejected(el: HTMLAudioElement | null, gen: number, err: unknown): void {
		if (el !== this.#deck.el || gen !== this.#gen) return;
		const name = err instanceof DOMException ? err.name : '';
		// AbortError: a new source replaced this one; the next tick retries.
		if (name === 'AbortError') return;
		const refused = name === 'NotAllowedError';
		if (!this.#handover.failed(refused) && refused) this.#leave();
	}

	#onMetadata(): void {
		const { el } = this.#deck;
		this.ready = this.#deck.hasSource;
		const target = this.#target();
		if (el && target != null) this.#deck.seek(seekTarget(target, el.duration * 1000));
		this.#tick();
	}

	#onError(): void {
		if (!this.#deck.hasSource || !this.#trackId) return;
		if (this.#handover.failed(false)) return;
		this.ready = false;
		this.#errors++;
		if (this.#errors > ERROR_RETRIES) {
			this.status = 'no-audio';
			this.note = audioNote('unavailable');
			return;
		}
		this.status = 'loading';
		this.#ask = askIn(ERROR_BACKOFF_MS * this.#errors);
	}

	// ---------- access ----------

	/** No longer joined; Join is offered again. */
	#leave(): void {
		this.joined = false;
		this.#access.stop();
		if (this.#handover.predicting) this.#changeTrack(this.#trackId ?? null);
		else this.#handover.drop();
	}

	/** Stop for good on this page: access revoked, or (`off`) listen along switched off. */
	#endAccess(off = false): void {
		this.#accessEnded = true;
		this.joined = false;
		this.#gen++;
		this.#access.stop();
		this.#ask = null;
		this.#clearSource();
		this.status = off ? 'off' : 'access-ended';
		this.note = endNote(off);
	}

	// ---------- housekeeping ----------

	#clearSource(): void {
		this.#handover.drop();
		this.#expiresAt = null;
		this.ready = false;
		this.#deck.flush();
		this.#deck.empty();
	}

	/** Signed out or left the page: back to the start. */
	#reset(): void {
		this.joined = false;
		this.stopped = false;
		this.#gen++;
		this.#trackId = undefined;
		this.#accessEnded = false;
		this.#access.stop();
		this.#ask = null;
		this.#clearSource();
		this.status = 'waiting';
		this.note = null;
	}

	#stopAll(): void {
		this.#reset();
		this.#enabled = false;
		if (this.#loop) clearInterval(this.#loop);
		this.#loop = null;
	}
}

export const listenPlayer = new ListenPlayer();
