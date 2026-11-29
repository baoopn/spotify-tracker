// Re-checks access while someone listens along: it can be revoked, or listen
// along switched off, at any time.

import { listenAuth } from './auth.svelte';
import { ACCESS_CHECK_MS } from './sync.ts';

export class AccessWatch {
	#timer: ReturnType<typeof setInterval> | null = null;
	#onEnd: (off: boolean) => void;
	#onSignedOut: () => void;

	/** `onEnd(off)`: revoked, or (`off`) listen along was switched off. */
	constructor(onEnd: (off: boolean) => void, onSignedOut: () => void) {
		this.#onEnd = onEnd;
		this.#onSignedOut = onSignedOut;
	}

	start(): void {
		if (this.#timer) return;
		this.#timer = setInterval(async () => {
			const res = await listenAuth.check();
			if (res === 'forbidden' || res === 'disabled') this.#onEnd(res === 'disabled');
			else if (res === 'signed-out') this.#onSignedOut();
		}, ACCESS_CHECK_MS);
	}

	stop(): void {
		if (this.#timer) clearInterval(this.#timer);
		this.#timer = null;
	}
}
