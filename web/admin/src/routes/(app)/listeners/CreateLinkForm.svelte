<script lang="ts">
	import { Link, LoaderCircle } from '@lucide/svelte';
	import { createMutation, useQueryClient } from '@tanstack/svelte-query';
	import { ApiError, errorMessage } from '#lib/api.js';
	import { LABEL_MAX, type InviteLinkCreated } from '#lib/invites.js';
	import { linksApi, listenersKey } from '#lib/listeners.js';
	import { toasts } from '#lib/toast.svelte.js';
	import LinkDialog from './LinkDialog.svelte';

	const queryClient = useQueryClient();
	let label = $state('');
	let fieldError = $state<string | null>(null);
	let created = $state.raw<InviteLinkCreated | null>(null);

	const create = createMutation(() => ({
		gcTime: 0,
		mutationFn: (text: string) => linksApi.create({ label: text || undefined }),
		onSuccess: (res) => {
			label = '';
			fieldError = null;
			created = res;
			create.reset(); // the URL stays in the dialog only
		},
		onError: (err) => {
			if (err instanceof ApiError && err.status === 422) {
				fieldError = err.fields.label ?? err.message;
			} else {
				toasts.error('Could not create the link', errorMessage(err));
			}
		},
		onSettled: () => queryClient.invalidateQueries({ queryKey: listenersKey })
	}));

	function submit(e: SubmitEvent) {
		e.preventDefault();
		const text = label.trim();
		if ([...text].length > LABEL_MAX) {
			fieldError = `Keep it under ${LABEL_MAX + 1} characters.`;
			return;
		}
		fieldError = null;
		create.mutate(text);
	}
</script>

<form class="flex flex-col gap-2" onsubmit={submit} novalidate>
	<label class="label" for="link-label">Or make a link, with a label (optional)</label>
	<div class="flex flex-wrap items-start gap-2">
		<input
			id="link-label"
			class="input min-w-0 flex-1 basis-56"
			autocomplete="off"
			placeholder="Who it's for"
			bind:value={label}
			oninput={() => (fieldError = null)}
			aria-invalid={!!fieldError}
			aria-describedby="link-label-hint{fieldError ? ' link-label-err' : ''}"
			disabled={create.isPending}
		/>
		<button type="submit" class="btn btn-secondary" disabled={create.isPending}>
			{#if create.isPending}<LoaderCircle
					class="size-4 animate-spin"
					aria-hidden="true"
				/>{:else}<Link class="size-4" aria-hidden="true" />{/if}
			Create invite link
		</button>
	</div>
	{#if fieldError}<p id="link-label-err" class="field-error">{fieldError}</p>{/if}
	<p id="link-label-hint" class="hint mt-0">
		One person, 7 days. They sign up with any email. Only you see the label.
	</p>
</form>

<LinkDialog {created} onclose={() => (created = null)} />
