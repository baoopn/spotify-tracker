// Stand-ins for live.svelte, auth.svelte, api and svelte's untrack: they ask
// the running simulation (sim.mjs) for every answer.

/** @returns {any} */
const sim = () => /** @type {any} */ (globalThis).__listenSim;

export const untrack = (/** @type {() => unknown} */ fn) => fn();

export class ApiError extends Error {
	/** @param {number} status @param {string} code */
	constructor(status, code) {
		super(code);
		this.status = status;
		this.code = code;
	}
}

export const live = {
	get connection() {
		return sim().connection;
	},
	serverNow: (now = Date.now()) => now - sim().skewMs
};

export const listenAuth = {
	getToken: async () => 'token',
	check: async () => sim().check(),
	withToken: (/** @type {boolean} */ _now, /** @type {(t: string) => Promise<void>} */ fn) =>
		fn('token')
};

export const fetchListenAudio = () => sim().request('audio');
export const fetchListenAudioNext = () => sim().request('next');
export const postListenProgress = async (
	/** @type {unknown} */ _token,
	/** @type {{ track_id: string, heard_ms: number }} */ body,
	/** @type {boolean} */ keepalive
) => sim().heard(body, keepalive);
