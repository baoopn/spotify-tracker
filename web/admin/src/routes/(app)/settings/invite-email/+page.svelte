<script lang="ts">
	import { untrack } from 'svelte';
	import { Info, LoaderCircle, RotateCcw, Save, Send } from '@lucide/svelte';
	import { createMutation, createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import Badge from '#lib/components/Badge.svelte';
	import ConfirmDialog from '#lib/components/ConfirmDialog.svelte';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import Skeleton from '#lib/components/Skeleton.svelte';
	import { ApiError, errorMessage } from '#lib/api.js';
	import {
		EMAIL_LIMITS,
		emailErrors,
		pickEmail,
		sameEmailText,
		type InviteEmail,
		type InviteEmailSettings
	} from '#lib/invites.js';
	import { inviteEmailApi, inviteEmailKey, inviteEmailQuery } from '#lib/listeners.js';
	import { toasts } from '#lib/toast.svelte.js';
	import EmailPreview from './EmailPreview.svelte';

	const queryClient = useQueryClient();
	const query = createQuery(() => inviteEmailQuery());
	const saved = $derived(query.data ?? null);

	let values = $state<InviteEmail>({ subject: '', heading: '', message: '', button: '' });
	let serverErrors = $state<Record<string, string>>({});
	let tried = $state(false);
	let filled = $state(false);
	let confirmOpen = $state(false);

	// Fill the form from the first load only: background refetches must never
	// overwrite what is being typed.
	$effect(() => {
		const s = query.data;
		if (!s) return;
		untrack(() => {
			if (!filled) fill(s);
		});
	});

	function fill(s: InviteEmail) {
		values = pickEmail(s);
		serverErrors = {};
		tried = false;
		filled = true;
	}

	const localErrors: Partial<Record<string, string>> = $derived(emailErrors(values));
	const dirty = $derived(!!saved && filled && !sameEmailText(values, saved));

	function errorOf(field: keyof InviteEmail): string | undefined {
		const local = localErrors[field];
		// An empty field is only an error once someone tried to save it.
		if (local && (tried || values[field].trim())) return local;
		return serverErrors[field];
	}

	function onFieldError(err: unknown, title: string) {
		if (err instanceof ApiError && err.isValidation) {
			serverErrors = err.fields;
			toasts.error('The server rejected some fields', err.message);
		} else {
			toasts.error(title, errorMessage(err));
		}
	}

	function onSaved(s: InviteEmailSettings) {
		queryClient.setQueryData(inviteEmailKey, s);
		fill(s);
	}

	const save = createMutation(() => ({
		mutationFn: (body: InviteEmail) => inviteEmailApi.save(body),
		onSuccess: (s) => {
			onSaved(s);
			toasts.success('Invite email saved');
		},
		onError: (err) => onFieldError(err, 'Could not save')
	}));

	const reset = createMutation(() => ({
		mutationFn: () => inviteEmailApi.reset(),
		onSuccess: (s) => {
			onSaved(s);
			toasts.success('Back to the default invite email');
		},
		onError: (err) => toasts.error('Could not reset', errorMessage(err))
	}));

	const test = createMutation(() => ({
		mutationFn: (body: InviteEmail) => inviteEmailApi.test(body),
		onSuccess: (res) => {
			if (res.ok)
				toasts.success('Test email sent', 'Check the inbox of the email you sign in with.');
			else toasts.error('Test email failed', res.error);
		},
		onError: (err) => onFieldError(err, 'Test email failed')
	}));

	const busy = $derived(save.isPending || reset.isPending);

	/** The values to send, or null when some still need work. */
	function checked(): InviteEmail | null {
		tried = true;
		serverErrors = {};
		if (Object.keys(localErrors).length) {
			toasts.error('Please fix the highlighted fields');
			return null;
		}
		return pickEmail(values);
	}

	function submit(e: SubmitEvent) {
		e.preventDefault();
		const body = checked();
		if (body) save.mutate(body);
	}

	function sendTest() {
		const body = checked();
		if (body) test.mutate(body);
	}

	// ConfirmDialog awaits this; errors are already toasted by the mutation.
	async function onReset() {
		await reset.mutateAsync().catch(() => {});
	}
</script>

{#snippet field(name: keyof InviteEmail, label: string, rows: number)}
	{@const err = errorOf(name)}
	{@const left = EMAIL_LIMITS[name] - [...values[name]].length}
	<div>
		<div class="flex items-baseline justify-between gap-2">
			<label class="label" for="inv-{name}">{label}</label>
			<span
				id="inv-{name}-left"
				class={['font-mono text-xs tabular-nums', left < 0 ? 'text-danger' : 'text-muted']}
			>
				{left}<span class="sr-only"> characters left</span>
			</span>
		</div>
		{#if rows > 1}
			<textarea
				id="inv-{name}"
				class="input min-h-40 resize-y"
				{rows}
				bind:value={values[name]}
				oninput={() => delete serverErrors[name]}
				aria-invalid={!!err}
				aria-describedby="inv-{name}-left{err ? ` inv-${name}-err` : ''}"
				disabled={busy}></textarea>
		{:else}
			<input
				id="inv-{name}"
				class="input"
				bind:value={values[name]}
				oninput={() => delete serverErrors[name]}
				autocomplete="off"
				aria-invalid={!!err}
				aria-describedby="inv-{name}-left{err ? ` inv-${name}-err` : ''}"
				disabled={busy}
			/>
		{/if}
		{#if err}<p id="inv-{name}-err" class="field-error">{err}</p>{/if}
	</div>
{/snippet}

<PageHeader
	title="Invite email"
	eyebrow="Settings"
	description="What people get when you invite them to listen along."
/>

{#if query.isError && !saved}
	<div class="card">
		<ErrorState message={errorMessage(query.error)} onretry={() => query.refetch()} />
	</div>
{:else if !saved || !filled}
	<div class="card flex flex-col gap-4 p-6">
		{#each { length: 6 }, i (i)}<Skeleton class="h-10" />{/each}
	</div>
{:else}
	{#if !saved.smtp_configured}
		<p class="mb-4 flex gap-2 rounded-xl bg-spot-butter p-3 text-sm text-on-spot" role="status">
			<Info class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			<span>
				SMTP isn't set up, so Clerk sends its own email instead of this one. Add a host and a sender
				in
				<a class="font-medium underline" href={resolve('settings/email')}>Email alerts</a>.
			</span>
		</p>
	{/if}

	<div class="grid items-start gap-4 xl:grid-cols-2">
		<form class="card flex flex-col gap-5 p-6" onsubmit={submit} novalidate>
			<div class="flex flex-wrap items-center justify-between gap-2">
				<h2 class="font-semibold text-fg">Text</h2>
				{#if dirty}
					<Badge tone="warn">Not saved</Badge>
				{:else if saved.is_default}
					<Badge tone="plain">Default</Badge>
				{:else}
					<Badge tone="ok">Your version</Badge>
				{/if}
			</div>

			<p class="hint mt-0">
				Plain text. You can use <code class="font-mono">{'{email}'}</code> for the person's email
				and <code class="font-mono">{'{site}'}</code> for this site. The button always opens their own
				invite.
			</p>

			{@render field('subject', 'Subject', 1)}
			{@render field('heading', 'Heading', 1)}
			{@render field('message', 'Message', 7)}
			{@render field('button', 'Button', 1)}

			<div class="flex flex-wrap justify-between gap-2 border-t border-border pt-4">
				<button
					type="button"
					class="btn btn-ghost"
					onclick={() => (confirmOpen = true)}
					disabled={busy || (saved.is_default && !dirty)}
				>
					<RotateCcw class="size-4" aria-hidden="true" /> Reset
				</button>
				<div class="flex flex-wrap gap-2">
					<button
						type="button"
						class="btn btn-secondary"
						onclick={sendTest}
						disabled={busy || test.isPending || !saved.smtp_configured}
						aria-describedby="inv-test-hint"
					>
						{#if test.isPending}<LoaderCircle
								class="size-4 animate-spin"
								aria-hidden="true"
							/>{:else}<Send class="size-4" aria-hidden="true" />{/if}
						Send test
					</button>
					<button type="submit" class="btn btn-primary" disabled={busy || !dirty}>
						{#if save.isPending}<LoaderCircle
								class="size-4 animate-spin"
								aria-hidden="true"
							/>{:else}<Save class="size-4" aria-hidden="true" />{/if}
						Save
					</button>
				</div>
			</div>
			<p id="inv-test-hint" class="hint mt-0">
				The test uses the text above, saved or not, and only goes to the email you sign in with.
			</p>
		</form>

		<EmailPreview {values} />
	</div>
{/if}

<ConfirmDialog
	bind:open={confirmOpen}
	title="Reset the invite email?"
	message="Your text is removed and the default email is used again."
	confirmLabel="Reset"
	danger
	onconfirm={onReset}
/>
