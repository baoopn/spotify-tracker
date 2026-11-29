// Listen-along audio status helper checks, run by `pnpm check` (node strips the TS types).
import assert from 'node:assert/strict';
import { STATUS_MAX_IDS, rowAudio, statusIds } from '../src/lib/audioStatus.ts';

const A = '4uLU6hMCjMI75M1A2tKUQC';
const B = '7ouMYWpwJ422jRcDASZB7P';

assert.deepEqual(statusIds([A, B]), [A, B], 'order kept, current song first');
assert.deepEqual(statusIds([A, B, A, B]), [A, B], 'no repeats');
assert.deepEqual(statusIds([null, undefined, '', A]), [A], 'empty ids skipped');
assert.deepEqual(statusIds(['spotify:local:x', 'short', A]), [A], 'only Spotify ids');
assert.deepEqual(statusIds([]), []);
const many = Array.from({ length: 80 }, (_, i) => `${String(i).padStart(2, '0')}${'x'.repeat(20)}`);
assert.equal(statusIds(many).length, STATUS_MAX_IDS, 'at most 50');
assert.equal(statusIds(many)[0], many[0]);

for (const has_audio of [true, false, undefined]) {
	assert.equal(rowAudio({ has_audio }, 'off'), null, 'off shows nothing');
}
for (const state of ['ready', 'not_synced', undefined]) {
	assert.equal(rowAudio({ has_audio: true }, state), 'has', `a file wins (${state})`);
}
for (const has_audio of [false, undefined]) {
	assert.equal(rowAudio({ has_audio }, 'ready'), 'none');
	assert.equal(rowAudio({ has_audio }, 'not_synced'), 'unknown');
	assert.equal(rowAudio({ has_audio }, undefined), 'none', 'no state (older API) reads as ready');
}

console.log('audio status checks: ok');
