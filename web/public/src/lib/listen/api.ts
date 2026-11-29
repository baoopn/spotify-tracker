// Listen-along API calls. Same error type as the public API (#lib/api), plus
// an optional Clerk bearer token. Same origin; never cached.

import { ApiError } from '../api';
import type {
	ListenAudio,
	ListenAudioNext,
	ListenConfig,
	ListenHistoryPage,
	ListenLinkClaimInput,
	ListenMe,
	ListenPresence,
	ListenProgress,
	ListenRequestInput
} from './types';

export const LISTEN_API = {
	config: '/api/v1/listen/config',
	me: '/api/v1/listen/me',
	audio: '/api/v1/listen/audio',
	audioNext: '/api/v1/listen/audio/next',
	progress: '/api/v1/listen/progress',
	presence: '/api/v1/listen/presence',
	history: '/api/v1/listen/history',
	requests: '/api/v1/listen/requests',
	linkClaim: '/api/v1/listen/links/claim'
} as const;

export const HISTORY_LIMIT = 50;
/** A hung audio request fails after this, so the player can ask again. */
const AUDIO_TIMEOUT_MS = 15_000;

type ErrorBody = { error?: { code?: string; message?: string; fields?: Record<string, string> } };

/** An ApiError that also carries per-field validation messages (422). */
export class ListenApiError extends ApiError {
	constructor(
		status: number,
		code: string,
		message: string,
		readonly fields: Record<string, string> = {}
	) {
		super(status, code, message);
	}
}

type SendOptions = {
	method?: 'GET' | 'POST';
	body?: unknown;
	keepalive?: boolean;
	/** The success body has no `data` (202 `{ ok: true }`). */
	noData?: boolean;
};

async function call(
	path: string,
	token: string | null | undefined,
	signal: AbortSignal | undefined,
	opts: SendOptions = {}
): Promise<unknown> {
	const headers: Record<string, string> = { accept: 'application/json' };
	if (token) headers.authorization = `Bearer ${token}`;
	if (opts.body !== undefined) headers['content-type'] = 'application/json';
	let res: Response;
	try {
		res = await fetch(path, {
			method: opts.method ?? 'GET',
			headers,
			cache: 'no-store',
			body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
			keepalive: opts.keepalive,
			signal
		});
	} catch (err) {
		if (err instanceof DOMException && err.name === 'AbortError') throw err;
		throw new ApiError(0, 'network', 'Could not reach the server.');
	}
	let body: unknown = null;
	try {
		body = await res.json();
	} catch {
		// non-JSON body (proxy error page, empty response)
	}
	if (!res.ok) {
		const e = (body as ErrorBody | null)?.error;
		if (e && typeof e.message === 'string') {
			throw new ListenApiError(res.status, e.code ?? 'http_error', e.message, e.fields ?? {});
		}
		throw new ListenApiError(res.status, 'http_error', `Request failed (${res.status}).`);
	}
	if (res.status === 204 || opts.noData) return body;
	if (body === null || typeof body !== 'object' || !('data' in body)) {
		throw new ApiError(res.status, 'bad_response', 'Unexpected response from the server.');
	}
	return body;
}

async function getData<T>(path: string, token?: string | null, signal?: AbortSignal): Promise<T> {
	return ((await call(path, token, signal)) as { data: T }).data;
}

export function fetchListenConfig(signal?: AbortSignal): Promise<ListenConfig> {
	return getData<ListenConfig>(LISTEN_API.config, null, signal);
}

export function fetchListenMe(token: string | null, signal?: AbortSignal): Promise<ListenMe> {
	return getData<ListenMe>(LISTEN_API.me, token, signal);
}

export function fetchListenAudio(
	token: string | null,
	signal: AbortSignal = AbortSignal.timeout(AUDIO_TIMEOUT_MS)
): Promise<ListenAudio> {
	return getData<ListenAudio>(LISTEN_API.audio, token, signal);
}

/** The song after the current one, near its end (joined listeners only). */
export function fetchListenAudioNext(
	token: string | null,
	signal: AbortSignal = AbortSignal.timeout(AUDIO_TIMEOUT_MS)
): Promise<ListenAudioNext> {
	return getData<ListenAudioNext>(LISTEN_API.audioNext, token, signal);
}

/** Report played audio time (a delta, 1..20000 ms). `keepalive` survives page hide. */
export async function postListenProgress(
	token: string | null,
	body: ListenProgress,
	keepalive = false
): Promise<void> {
	await call(LISTEN_API.progress, token, undefined, { method: 'POST', body, keepalive });
}

export async function postListenPresence(
	token: string | null,
	body: ListenPresence,
	keepalive = false
): Promise<void> {
	await call(LISTEN_API.presence, token, undefined, { method: 'POST', body, keepalive });
}

/** The caller's own counted plays, newest first. */
export async function fetchListenHistory(
	token: string | null,
	cursor: string | null,
	signal?: AbortSignal
): Promise<ListenHistoryPage> {
	const q = new URLSearchParams({ limit: String(HISTORY_LIMIT) });
	if (cursor) q.set('cursor', cursor);
	const page = (await call(`${LISTEN_API.history}?${q}`, token, signal)) as ListenHistoryPage;
	return { data: page.data ?? [], next_cursor: page.next_cursor ?? null };
}

/** Ask Bao for an invite. Valid input always gets 202, whoever sends it. */
export async function postListenRequest(body: ListenRequestInput): Promise<void> {
	await call(LISTEN_API.requests, null, undefined, { method: 'POST', body, noData: true });
}

/** Claim an invite link for an email. The token travels in the body only. */
export async function postListenLinkClaim(body: ListenLinkClaimInput): Promise<void> {
	await call(LISTEN_API.linkClaim, null, undefined, { method: 'POST', body, noData: true });
}
