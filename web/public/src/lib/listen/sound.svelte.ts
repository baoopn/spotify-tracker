// The listener's volume and mute, kept on the device and applied to both
// audio elements, so a song change never changes how loud it is.

import { MUTED_KEY, VOLUME_KEY, applyVolume, readStored, store } from './media';
import { parseVolume } from './sync.ts';

export class Sound {
	volume = $state(parseVolume(null));
	muted = $state(false);
	/** False where the browser ignores audio.volume (iOS): hide the slider. */
	supported = $state(true);
	#els: HTMLAudioElement[] = [];

	attach(els: HTMLAudioElement[]): () => void {
		this.#els = els;
		this.volume = parseVolume(readStored(VOLUME_KEY));
		this.muted = readStored(MUTED_KEY) === '1';
		this.supported = els.map((el) => applyVolume(el, this.volume, this.muted)).every(Boolean);
		return () => (this.#els = []);
	}

	setVolume(v: number): void {
		this.volume = Math.min(1, Math.max(0, v));
		for (const el of this.#els) el.volume = this.volume;
		store(VOLUME_KEY, String(this.volume));
		if (this.muted && this.volume > 0) this.toggleMute();
	}

	toggleMute(): void {
		this.muted = !this.muted;
		for (const el of this.#els) el.muted = this.muted;
		store(MUTED_KEY, this.muted ? '1' : '0');
	}
}
