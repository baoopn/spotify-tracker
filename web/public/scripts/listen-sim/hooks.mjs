// Lets plain Node import the real listen-along player: runes become plain
// values, and the page's live connection, sign-in and API calls come from
// stubs.mjs. Everything else under src/lib/listen is the real code.
import * as nodeModule from 'node:module';
import { existsSync } from 'node:fs';

const STUBS = new URL('./stubs.mjs', import.meta.url).href;
const STUBBED = new Set(['svelte', '../live.svelte', './auth.svelte', './api', '../api']);

const { registerHooks } = nodeModule;
if (!registerHooks) {
	throw new Error(
		`The listen player checks need Node 22.15 or newer (this is ${process.version}).`
	);
}

registerHooks({
	resolve(specifier, context, next) {
		const fromListen = context.parentURL?.includes('/src/lib/listen/');
		if (fromListen && STUBBED.has(specifier)) return { url: STUBS, shortCircuit: true };
		if (fromListen && specifier.startsWith('.') && !specifier.endsWith('.ts')) {
			const url = new URL(`${specifier}.ts`, context.parentURL);
			if (existsSync(url)) return next(url.href, context);
		}
		return next(specifier, context);
	}
});

/** @type {any} */ (globalThis).$state = (/** @type {unknown} */ v) => v;
