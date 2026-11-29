// Runs one scenario on a fresh simulated page, then the checks every one must pass.
import { Sim } from './sim.mjs';

/** @type {[string, string][]} */
const results = [];

/** @param {string} name @param {(s: Sim) => Promise<string | void>} fn */
export async function scenario(name, fn) {
	const s = new Sim();
	try {
		const note = await fn(s);
		await s.finish();
		results.push([name, note || 'ok']);
	} catch (err) {
		console.error(`FAILED: ${name}`);
		console.error(s.trace());
		console.error(err);
		process.exitCode = 1;
	}
}

/** @param {string} name */
export function report(name) {
	if (process.argv.includes('--verbose')) {
		for (const [scenario, note] of results) console.log(`${scenario} | ${note}`);
	}
	if (process.exitCode) return;
	console.log(`${name}: ok (${results.length} scenarios)`);
}
