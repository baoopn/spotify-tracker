<script lang="ts">
	import CopyButton from '#lib/components/CopyButton.svelte';
	import Dialog from '#lib/components/Dialog.svelte';
	import { dateTime } from '#lib/format.js';
	import type { InviteLinkCreated } from '#lib/invites.js';

	let {
		created,
		email = null,
		onclose
	}: {
		/** A link that was just made; null closes the dialog. */
		created: InviteLinkCreated | null;
		/** Whose invitation it is for (Get link). */
		email?: string | null;
		/** Drop the URL: it is shown only here. */
		onclose: () => void;
	} = $props();
</script>

<Dialog bind:open={() => created !== null, (v) => !v && onclose()} title="Invite link">
	{#if created}
		<div class="flex flex-col gap-3">
			<p class="text-sm text-muted">
				{#if email}
					For {email}. Earlier links for them don't work any more.
				{/if}
				One person can use it, with any email, until {dateTime(created.data.expires_at)}. Copy it
				now: it is not shown again.
			</p>
			<code class="rounded-xl bg-surface-2 px-3 py-2 font-mono text-xs break-all text-fg select-all"
				>{created.url}</code
			>
			<div><CopyButton value={created.url} label="Copy invite link" /></div>
		</div>
	{/if}
	{#snippet footer()}
		<button type="button" class="btn btn-primary" onclick={onclose}>Done</button>
	{/snippet}
</Dialog>
