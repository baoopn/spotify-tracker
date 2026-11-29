// The invite link this tab was opened with, until it is accepted or dismissed.
// The token is kept in sessionStorage (this tab only) and is only ever sent in
// the body of the claim request. See ../account/invite-link.ts.

import { errorMessage } from '../api';
import {
	INVITE_STORAGE_KEY,
	LINK_ENDED,
	claimProblem,
	parseInviteHash,
	parseSavedInvite,
	sameEmail,
	type ClaimProblem
} from '../account/invite-link';
import { ListenApiError, postListenLinkClaim } from './api';

class ListenInvite {
	#token = $state<string | null>(null);
	/** The email the link was claimed with (sign in with it next). */
	#email = $state<string | null>(null);
	#invalid = $state(false);

	/** An invite is waiting to be accepted. */
	get pending(): boolean {
		return this.#token !== null;
	}

	get email(): string | null {
		return this.#email;
	}

	/** The link was refused, or never looked like one. */
	get invalid(): boolean {
		return this.#invalid;
	}

	/**
	 * First thing on page load (hooks.client.ts), before Clerk can load. An
	 * invite pasted into an open tab only changes the hash: these listeners are
	 * the first on the window, so the token is gone before Clerk's hash router
	 * (or Kit) looks. `settle` then tells Kit about the cleaned history entry.
	 */
	start(settle: (url: string) => void): void {
		try {
			const saved = parseSavedInvite(sessionStorage.getItem(INVITE_STORAGE_KEY));
			if (saved) {
				this.#token = saved.token;
				this.#email = saved.email;
			}
		} catch {
			// no storage: a reload forgets the invite
		}
		this.#capture();
		const onNavigate = () => {
			const url = this.#capture();
			if (url !== null) settle(url);
		};
		window.addEventListener('popstate', onNavigate, { capture: true });
		window.addEventListener('hashchange', onNavigate, { capture: true });
	}

	/** Take `#invite=` out of the URL at once; the clean URL, or null without one. */
	#capture(): string | null {
		const found = parseInviteHash(window.location.hash);
		if (!found) return null;
		const url = window.location.pathname + window.location.search;
		history.replaceState(history.state, '', url);
		if (!found.token) {
			this.#end();
			return url;
		}
		// The same link again keeps its claim.
		if (found.token !== this.#token) this.#email = null;
		this.#token = found.token;
		this.#invalid = false;
		this.#save();
		return url;
	}

	/** Claim the link for `email`; null when it worked. Proves nothing: sign-in comes next. */
	async claim(email: string, turnstileToken?: string): Promise<ClaimProblem | null> {
		const token = this.#token;
		if (!token) return LINK_ENDED;
		try {
			await postListenLinkClaim({ token, email, turnstile_token: turnstileToken });
		} catch (err) {
			const problem =
				err instanceof ListenApiError
					? claimProblem(err.status, err.code, err.message, err.fields)
					: claimProblem(0, '', errorMessage(err));
			if (problem.kind === 'link' && token === this.#token) this.#end();
			return problem;
		}
		// Unless another link was opened meanwhile: this claim is not about it.
		if (token === this.#token) {
			this.#email = email;
			this.#save();
		}
		return null;
	}

	/** Back to the email field (a typo). */
	changeEmail(): void {
		this.#email = null;
		this.#save();
	}

	/** Someone was let in as `email`: the invite did its job if it was claimed for them. */
	accepted(email: string): void {
		if (sameEmail(this.#email, email)) this.forget();
	}

	forget(): void {
		this.#token = null;
		this.#email = null;
		this.#invalid = false;
		try {
			sessionStorage.removeItem(INVITE_STORAGE_KEY);
		} catch {
			// nothing was stored
		}
	}

	#end(): void {
		this.forget();
		this.#invalid = true;
	}

	#save(): void {
		if (!this.#token) return;
		try {
			sessionStorage.setItem(
				INVITE_STORAGE_KEY,
				JSON.stringify({ token: this.#token, email: this.#email })
			);
		} catch {
			// kept in memory only
		}
	}
}

export const listenInvite = new ListenInvite();
