<script lang="ts">
	import AudioStatusBadge from '#lib/components/AudioStatusBadge.svelte';
	import type { RowAudio } from '#lib/audioStatus.js';

	// A track row's listen-along audio file. Nothing when audio is off (null).
	let { audio }: { audio: RowAudio | null } = $props();

	const FILE = { available: true, ext: null, size_bytes: null };
</script>

{#if audio === 'has'}
	<AudioStatusBadge status={FILE} enabled compact />
{:else if audio === 'none'}
	<span class="text-xs whitespace-nowrap text-muted">No file</span>
{:else if audio === 'unknown'}
	<span
		class="text-xs whitespace-nowrap text-muted"
		title="No complete audio file sync is known, so this track may still have a file"
	>
		Not checked
	</span>
{/if}
