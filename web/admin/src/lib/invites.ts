// Invite links and the invite email: types and pure helpers (tested by
// scripts/check-invites.mjs). The calls are in listeners.ts.

/** How an invitation email went out. */
export type EmailVia = 'smtp' | 'clerk' | 'none';

export type LinkStatus = 'open' | 'claimed' | 'used' | 'cancelled' | 'expired';

/** An invite link (its URL is only in the creation response). */
export type InviteLink = {
	id: number;
	label: string | null;
	/** The listeners row the link is for (or that its claim made). */
	listener_id: number | null;
	/** The claimed email (null until then). */
	email: string | null;
	status: LinkStatus;
	created_by: string;
	created_at: string;
	expires_at: string;
	used_at: string | null;
};

export type InviteLinkCreated = { data: InviteLink; url: string };

/** The server's label limit. */
export const LABEL_MAX = 80;

/** A link that still lets someone in (until accepted). */
export function canCancelLink(l: Pick<InviteLink, 'status'>): boolean {
	return l.status === 'open' || l.status === 'claimed';
}

/** What an invite did, for its toast. */
export type Delivery = {
	email: string;
	/** Bound to an account: they only have to sign in. */
	has_account: boolean;
	/** An invitation email went out (never for an existing account). */
	invitation_sent: boolean;
	/** Absent on an API before invites v2. */
	email_via?: EmailVia;
	/** The row is active again (Re-grant). */
	active?: boolean;
};

export type DeliveryNote = { tone: 'success' | 'warning'; title: string; message: string };

/** Plain words for how the email went: your SMTP, Clerk, or not sent. */
export function deliveryNote(d: Delivery): DeliveryNote {
	if (d.active) {
		return {
			tone: 'success',
			title: 'Access restored',
			message: `${d.email} can listen again. No email was sent.`
		};
	}
	if (!d.has_account && d.email_via === 'none') {
		return {
			tone: 'warning',
			title: 'Invited, but no email',
			message: `${d.email}: The email was not sent. Use Resend.`
		};
	}
	if (d.invitation_sent) {
		return {
			tone: 'success',
			title: 'Invitation sent',
			message:
				d.email_via === 'smtp'
					? `${d.email} gets your invite email, sent by your SMTP server.`
					: d.email_via === 'clerk'
						? `${d.email} gets Clerk's invite email. Your SMTP server wasn't used.`
						: `${d.email} gets an email with a sign-up link.`
		};
	}
	return {
		tone: 'success',
		title: 'Access added',
		message:
			d.email_via === 'smtp'
				? `${d.email} already has an account. Your SMTP server sent them the listen link.`
				: d.email_via === 'none'
					? `${d.email} already has an account and can sign in at /listen. No email was sent.`
					: `${d.email} already has an account. They can sign in at /listen.`
	};
}

/** Why an invite, resend or re-grant failed (`message`: the server's words). */
export function inviteProblem(code: string | null, message: string): string {
	return code === 'clerk_unavailable'
		? "Clerk isn't available right now. Try again in a moment."
		: message;
}

// ---------- the invite email ----------

export type InviteEmail = { subject: string; heading: string; message: string; button: string };

/** GET/PUT/DELETE /listeners/email-template. */
export type InviteEmailSettings = InviteEmail & {
	is_default: boolean;
	/** SMTP has a host and a sender (else Clerk sends its own email). */
	smtp_configured: boolean;
};

export type InviteEmailPreview = { subject: string; html: string; text: string };

/** The server's limits, in characters. */
export const EMAIL_LIMITS = { subject: 120, heading: 120, message: 2000, button: 40 } as const;

export const EMAIL_FIELDS = ['subject', 'heading', 'message', 'button'] as const;

export const PLACEHOLDERS = ['{email}', '{site}'] as const;

/** Field problems the server would refuse too (empty when it is fine to save). */
export function emailErrors(v: InviteEmail): Partial<Record<keyof InviteEmail, string>> {
	const out: Partial<Record<keyof InviteEmail, string>> = {};
	for (const f of EMAIL_FIELDS) {
		const text = v[f].trim();
		const unknown = (text.match(/\{[^{}]*\}/g) ?? []).find(
			(p) => !PLACEHOLDERS.some((known) => known === p)
		);
		if (!text) out[f] = 'Required';
		else if ([...text].length > EMAIL_LIMITS[f])
			out[f] = `Keep it under ${EMAIL_LIMITS[f] + 1} characters`;
		else if (unknown) out[f] = `${unknown} isn't a placeholder. Use {email} or {site}.`;
	}
	return out;
}

export function sameEmailText(a: InviteEmail, b: InviteEmail): boolean {
	return EMAIL_FIELDS.every((f) => a[f] === b[f]);
}

/** Only the four template fields (what PUT, preview and test take). */
export function pickEmail(v: InviteEmail): InviteEmail {
	return { subject: v.subject, heading: v.heading, message: v.message, button: v.button };
}
