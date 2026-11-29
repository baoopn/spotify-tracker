// GET /listen/audio for the current song, and what its answer or failure means.

import { ApiError } from '../api';
import { fetchListenAudio } from './api';
import { listenAuth } from './auth.svelte';
import type { ListenAudio } from './types';
import {
	UNAVAILABLE_RETRY_MS,
	accessEnd,
	askIn,
	audioAnswer,
	audioNote,
	type AudioAnswer,
	type AudioAnswerContext,
	type ListenStatus
} from './sync.ts';

export type AudioRequest = Pick<AudioAnswerContext, 'trackId' | 'attempt' | 'canPlay'> & {
	/** What the page shows when the answer is in. */
	shown: () => { status: ListenStatus; note: string | null };
	/** The song changed meanwhile: nothing more to do. */
	stale: () => boolean;
};

/** What to show and do next, or why listening ends; null: nothing (stale). */
export async function requestAudio(
	r: AudioRequest
): Promise<AudioAnswer | 'forbidden' | 'disabled' | null> {
	let res: ListenAudio;
	try {
		res = await fetchListenAudio(await listenAuth.getToken());
	} catch (err) {
		return r.stale() ? null : onError(r, err);
	}
	return r.stale() ? null : audioAnswer(res, { ...r, ...r.shown() });
}

async function onError(
	r: AudioRequest,
	err: unknown
): Promise<AudioAnswer | 'forbidden' | 'disabled' | null> {
	const end = err instanceof ApiError ? accessEnd(err) : null;
	if (end) return end;
	const later = { ask: askIn(UNAVAILABLE_RETRY_MS), url: null, expiresAt: null };
	if (err instanceof ApiError && err.status === 401) {
		const access = await listenAuth.check();
		if (r.stale()) return null;
		if (access === 'forbidden' || access === 'disabled') return access;
		if (access === 'signed-out') return { ...later, ...r.shown() };
		if (access === 'ok' && r.attempt < 1) return requestAudio({ ...r, attempt: r.attempt + 1 });
		// still refused, or the check failed: try again later
	}
	return { ...later, status: 'no-audio', note: audioNote('unavailable') };
}
