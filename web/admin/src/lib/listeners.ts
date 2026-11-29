// Listen-along invitations (/admin/api/listeners): types, calls and the query.

import { queryOptions } from '@tanstack/svelte-query';
import { ADMIN_API, ApiError, errorMessage, request } from './api';
import { toasts } from './toast.svelte';
import {
	deliveryNote,
	inviteProblem,
	type Delivery,
	type EmailVia,
	type InviteEmail,
	type InviteEmailPreview,
	type InviteEmailSettings,
	type InviteLink,
	type InviteLinkCreated
} from './invites';
import type { OkResult } from './types';

export type ListenerStatus = 'invited' | 'active' | 'revoked';

export type Listener = {
	id: number;
	email: string;
	status: ListenerStatus;
	clerk_user_id: string | null;
	/** The email already has a Clerk account (no invitation was sent). */
	has_account: boolean;
	invited_by: string;
	invited_at: string;
	accepted_at: string | null;
	revoked_at: string | null;
	last_seen_at: string | null;
};

/** GET /listeners: active, then invited, then revoked (each newest first). */
export type ListenersList = {
	data: Listener[];
	/** LISTEN_ENABLED: false means /listen says it isn't available. */
	listen_enabled: boolean;
	/** S3 storage is set up for the audio files. */
	audio_configured: boolean;
	listen_url: string;
	/** Invite requests waiting for a decision (sidebar badge). */
	pending_requests: number;
};

/** email_via is absent on an API before invites v2. */
export type InviteResult = { data: Listener; invitation_sent: boolean; email_via?: EmailVia };
export type ResendResult = { data: Listener; email_via?: EmailVia };
export type ClerkCleanup = 'ok' | 'failed' | 'skipped';
export type RevokeResult = { data: Listener; clerk_cleanup: ClerkCleanup };

const BASE = `${ADMIN_API}/listeners`;

export const listenersApi = {
	list: ({ signal }: { signal?: AbortSignal } = {}) => request<ListenersList>(BASE, { signal }),
	invite: (email: string) => request<InviteResult>(BASE, { method: 'POST', body: { email } }),
	resend: (id: number) => request<ResendResult>(`${BASE}/${id}/resend`, { method: 'POST' }),
	/** Only for a revoked row; its history stays. */
	regrant: (id: number) => request<InviteResult>(`${BASE}/${id}/regrant`, { method: 'POST' }),
	revoke: (id: number) => request<RevokeResult>(`${BASE}/${id}/revoke`, { method: 'POST' })
};

export const listenersKey = ['listeners'] as const;

/** One toast for an invite, whoever started it: what happened to the email. */
export function toastDelivery(
	res: { data: Listener } & Pick<Delivery, 'invitation_sent' | 'email_via' | 'active'>
): void {
	const { email, has_account } = res.data;
	const { tone, title, message } = deliveryNote({
		email,
		has_account,
		invitation_sent: res.invitation_sent,
		email_via: res.email_via,
		active: res.active
	});
	toasts[tone](title, message);
}

export function toastInviteError(title: string, err: unknown): void {
	const code = err instanceof ApiError ? err.code : null;
	toasts.error(title, inviteProblem(code, errorMessage(err)));
}

export function listenersQuery() {
	return queryOptions({
		queryKey: listenersKey,
		queryFn: ({ signal }) => listenersApi.list({ signal }),
		refetchInterval: 60_000
	});
}

export const linksApi = {
	/** The URL is in this response only. */
	create: (body: { label?: string; listener_id?: number }) =>
		request<InviteLinkCreated>(`${BASE}/links`, { method: 'POST', body }),
	cancel: (id: number) =>
		request<{ data: InviteLink }>(`${BASE}/links/${id}/cancel`, { method: 'POST' })
};

export function linksQuery() {
	return queryOptions({
		queryKey: [...listenersKey, 'links'] as const,
		queryFn: ({ signal }) =>
			request<{ data: InviteLink[] }>(`${BASE}/links`, { signal }).then((r) => r.data ?? []),
		refetchInterval: 60_000
	});
}

const TEMPLATE = `${BASE}/email-template`;

export const inviteEmailApi = {
	save: (body: InviteEmail) => request<InviteEmailSettings>(TEMPLATE, { method: 'PUT', body }),
	reset: () => request<InviteEmailSettings>(TEMPLATE, { method: 'DELETE' }),
	/** Only ever goes to the signed-in admin. */
	test: (body: InviteEmail) => request<OkResult>(`${TEMPLATE}/test`, { method: 'POST', body })
};

export const inviteEmailKey = ['invite-email'] as const;

export function inviteEmailQuery() {
	return queryOptions({
		queryKey: inviteEmailKey,
		queryFn: ({ signal }) => request<InviteEmailSettings>(TEMPLATE, { signal })
	});
}

/** The email for unsaved values; idle for null. */
export function emailPreviewQuery(values: InviteEmail | null) {
	return queryOptions({
		queryKey: [...inviteEmailKey, 'preview', values] as const,
		queryFn: ({ signal }) =>
			request<InviteEmailPreview>(`${TEMPLATE}/preview`, {
				method: 'POST',
				body: values,
				signal
			}),
		enabled: values !== null,
		staleTime: Infinity,
		gcTime: 60_000,
		retry: false
	});
}

/** Resend only makes sense for a pending invitation to someone without an account. */
export function canResend(l: Listener): boolean {
	return l.status === 'invited' && !l.has_account;
}

/** One counted play in a listener's history (GET /listeners/{id}/history). */
export type ListenPlay = {
	id: number;
	/** When the play started. */
	listened_at: string;
	last_heard_at: string;
	heard_ms: number;
	track: {
		id: string;
		name: string;
		duration_ms: number;
		explicit: boolean;
		external_url?: string;
		artists: { id: string; name: string }[];
		album_name: string;
		cover_image_url: string;
	};
};

export type ListenHistoryPage = { data: ListenPlay[]; next_cursor: string | null };

export const HISTORY_LIMIT = 50;

/** A listener's counted plays, newest first (read-only, also for revoked listeners). */
export function listenerHistory(
	id: number,
	cursor: string | null,
	{ signal }: { signal?: AbortSignal } = {}
): Promise<ListenHistoryPage> {
	return request<ListenHistoryPage>(`${BASE}/${id}/history`, {
		query: { limit: HISTORY_LIMIT, cursor },
		signal
	});
}

export type PresenceState = 'listening' | 'following' | 'idle';

/** Someone on /listen right now (GET /listeners/live); no IP is kept. */
export type LivePresence = {
	listener_id: number;
	email: string;
	state: PresenceState;
	/** ISO 3166-1 alpha-2, null when unknown. */
	country: string | null;
	device: string;
	browser: string;
	since: string;
	updated_at: string;
	track: { id: string; name: string; artists: { id: string; name: string }[] } | null;
};

export const liveKey = ['listeners', 'live'] as const;

export function liveListenersQuery() {
	return queryOptions({
		queryKey: liveKey,
		queryFn: ({ signal }) =>
			request<{ data: LivePresence[] }>(`${BASE}/live`, { signal }).then((r) => r.data ?? []),
		refetchInterval: 15_000
	});
}

export type JoinRequestStatus = 'pending' | 'invited' | 'dismissed';

/** Someone asked for an invite on /listen. */
export type JoinRequest = {
	id: number;
	name: string;
	email: string;
	message: string | null;
	status: JoinRequestStatus;
	/** ISO 3166-1 alpha-2, null when unknown. */
	country: string | null;
	created_at: string;
	updated_at: string;
	decided_at: string | null;
	decided_by: string | null;
	/** A live listeners row exists for this email. */
	already_listener: boolean;
};

export type RequestsFilter = 'pending' | 'dismissed' | 'all';
export type RequestsList = { data: JoinRequest[]; pending: number };
export type RequestInviteResult = InviteResult & { request: JoinRequest };

export const requestsKey = (status: RequestsFilter) => ['listeners', 'requests', status] as const;

export const requestsApi = {
	list: (status: RequestsFilter, { signal }: { signal?: AbortSignal } = {}) =>
		request<RequestsList>(`${BASE}/requests`, { query: { status }, signal }),
	invite: (id: number) =>
		request<RequestInviteResult>(`${BASE}/requests/${id}/invite`, { method: 'POST' }),
	dismiss: (id: number) =>
		request<{ request: JoinRequest }>(`${BASE}/requests/${id}/dismiss`, { method: 'POST' })
};

export function requestsQuery(status: RequestsFilter) {
	return queryOptions({
		queryKey: requestsKey(status),
		queryFn: ({ signal }) => requestsApi.list(status, { signal }),
		refetchInterval: 60_000
	});
}
