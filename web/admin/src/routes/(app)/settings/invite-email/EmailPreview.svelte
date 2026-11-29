<script lang="ts">
	import { createQuery, keepPreviousData } from '@tanstack/svelte-query';
	import Segmented from '#lib/components/Segmented.svelte';
	import Skeleton from '#lib/components/Skeleton.svelte';
	import { errorMessage } from '#lib/api.js';
	import { emailErrors, type InviteEmail } from '#lib/invites.js';
	import { emailPreviewQuery } from '#lib/listeners.js';

	/** The unsaved values. */
	let { values }: { values: InviteEmail } = $props();

	const WAIT_MS = 500;

	const valid = $derived(Object.keys(emailErrors(values)).length === 0);

	// The last valid values, once typing pauses: one request per pause.
	let settled = $state.raw<InviteEmail | null>(null);
	$effect(() => {
		const next = { ...values };
		if (!valid) return;
		const t = setTimeout(() => (settled = next), settled ? WAIT_MS : 0);
		return () => clearTimeout(t);
	});

	const preview = createQuery(() => ({
		...emailPreviewQuery(settled),
		placeholderData: keepPreviousData
	}));

	let view = $state<'html' | 'text'>('html');
</script>

<section class="card flex flex-col gap-3 p-6" aria-labelledby="preview-h">
	<div class="flex flex-wrap items-center justify-between gap-2">
		<h2 id="preview-h" class="font-semibold text-fg">Preview</h2>
		<Segmented
			label="Preview format"
			size="sm"
			bind:value={view}
			options={[
				{ value: 'html', label: 'Email' },
				{ value: 'text', label: 'Plain text' }
			]}
		/>
	</div>

	{#if preview.data}
		<p class="min-w-0 text-sm break-words text-muted">
			Subject: <span class="font-medium text-fg">{preview.data.subject}</span>
		</p>
		{#if view === 'html'}
			<!-- sandbox="" blocks scripts, forms, popups and the admin's origin. -->
			<iframe
				title="Invite email preview"
				sandbox=""
				srcdoc={preview.data.html}
				class="h-[36rem] w-full rounded-xl border border-border"
				style:background-color="white"
			></iframe>
		{:else}
			<pre
				class="max-h-[36rem] overflow-auto rounded-xl bg-surface-2 p-3 font-mono text-xs break-words whitespace-pre-wrap text-fg">{preview
					.data.text}</pre>
		{/if}
		<p class="hint" aria-live="polite">
			{#if !valid}
				Fix the fields to update the preview.
			{:else if preview.isError}
				The preview could not be updated: {errorMessage(preview.error)}
			{:else}
				Sample values. The link in it is only an example.
			{/if}
		</p>
	{:else if !valid}
		<p class="text-sm text-muted">Fix the fields to see the preview.</p>
	{:else if preview.isError}
		<p class="field-error" role="alert">{errorMessage(preview.error)}</p>
		<button
			type="button"
			class="btn btn-secondary btn-sm self-start"
			onclick={() => preview.refetch()}>Try again</button
		>
	{:else}
		<Skeleton class="h-96" />
	{/if}
</section>
