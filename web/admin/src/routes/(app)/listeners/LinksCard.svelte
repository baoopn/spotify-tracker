<script lang="ts">
	import { Link, LoaderCircle, X } from '@lucide/svelte';
	import { createMutation, createQuery, useQueryClient } from '@tanstack/svelte-query';
	import Badge, { type Tone } from '#lib/components/Badge.svelte';
	import ConfirmDialog from '#lib/components/ConfirmDialog.svelte';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import RelTime from '#lib/components/RelTime.svelte';
	import Skeleton from '#lib/components/Skeleton.svelte';
	import { errorMessage } from '#lib/api.js';
	import { canCancelLink, type InviteLink, type LinkStatus } from '#lib/invites.js';
	import { linksApi, linksQuery, listenersKey, type Listener } from '#lib/listeners.js';
	import { toasts } from '#lib/toast.svelte.js';

	/** For the email of a link made for someone (Link.email is the claim's only). */
	let { listeners }: { listeners: Listener[] } = $props();

	const queryClient = useQueryClient();
	const query = createQuery(() => linksQuery());

	const tones: Record<LinkStatus, Tone> = {
		open: 'ok',
		claimed: 'warn',
		used: 'info',
		cancelled: 'plain',
		expired: 'plain'
	};
	const labels: Record<LinkStatus, string> = {
		open: 'Open',
		claimed: 'Claimed',
		used: 'Used',
		cancelled: 'Cancelled',
		expired: 'Expired'
	};

	let showEnded = $state(false);
	const all = $derived(query.data ?? []);
	const live = $derived(all.filter(canCancelLink));
	const rows = $derived(showEnded ? all : live);

	let confirmOpen = $state(false);
	let target = $state<InviteLink | null>(null);

	const cancel = createMutation(() => ({
		mutationFn: (id: number) => linksApi.cancel(id),
		onSuccess: () => toasts.success('Link cancelled'),
		onError: (err) => toasts.error('Could not cancel', errorMessage(err)),
		onSettled: () => queryClient.invalidateQueries({ queryKey: listenersKey })
	}));

	/** Who claimed it, else whose invitation it is for. */
	function emailOf(l: InviteLink): string | null {
		return l.email ?? listeners.find((p) => p.id === l.listener_id)?.email ?? null;
	}

	function name(l: InviteLink): string {
		return l.label || emailOf(l) || `Link ${l.id}`;
	}

	function askCancel(l: InviteLink) {
		target = l;
		confirmOpen = true;
	}

	// ConfirmDialog awaits this; errors are already toasted by the mutation.
	async function onCancel() {
		if (target) await cancel.mutateAsync(target.id).catch(() => {});
	}
</script>

<section class="card overflow-hidden" aria-labelledby="links-h">
	<div class="flex flex-wrap items-center justify-between gap-2 px-6 pt-6 pb-4">
		<h2 id="links-h" class="flex items-center gap-2 font-semibold text-fg">
			<Link class="size-4" aria-hidden="true" /> Invite links
			{#if live.length > 0}<Badge tone="ok">{live.length} open</Badge>{/if}
		</h2>
		<label class="flex items-center gap-2 text-sm text-muted">
			<input type="checkbox" bind:checked={showEnded} />
			Show ended
		</label>
	</div>

	{#if query.isPending}
		<div class="flex flex-col gap-3 px-6 pb-6" aria-busy="true">
			{#each { length: 2 }, i (i)}<Skeleton class="h-12" />{/each}
		</div>
	{:else if query.isError && !query.data}
		<ErrorState
			title="Could not load the links"
			message={errorMessage(query.error)}
			onretry={() => query.refetch()}
		/>
	{:else if rows.length === 0}
		<p class="border-t border-border px-6 py-4 text-sm text-muted">
			{showEnded ? 'No links yet.' : 'No open links.'}
		</p>
	{:else}
		<ul class="border-t border-border">
			{#each rows as l (l.id)}
				{@const email = emailOf(l)}
				<li
					class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b border-border px-6 py-4 last:border-b-0"
				>
					<div class="min-w-0 flex-1 basis-56">
						<p class="flex flex-wrap items-center gap-2">
							<span class="max-w-full truncate font-medium text-fg" title={name(l)}>{name(l)}</span>
							<Badge tone={tones[l.status]}>{labels[l.status]}</Badge>
						</p>
						{#if email && l.label}
							<p class="truncate text-sm text-muted" title={email}>{email}</p>
						{/if}
						<p class="mt-0.5 text-xs text-muted">
							Made <RelTime value={l.created_at} />
							{#if l.status === 'used'}
								· used <RelTime value={l.used_at} />
							{:else if l.status === 'expired'}
								· expired <RelTime value={l.expires_at} />
							{:else if l.status !== 'cancelled'}
								· expires <RelTime value={l.expires_at} />
							{/if}
						</p>
						{#if l.status === 'claimed'}
							<p class="text-xs text-muted">Claimed, not signed in yet</p>
						{/if}
					</div>
					{#if canCancelLink(l)}
						<button
							type="button"
							class="btn btn-secondary btn-sm"
							onclick={() => askCancel(l)}
							disabled={cancel.isPending}
							aria-label="Cancel the link {name(l)}"
						>
							{#if cancel.isPending && cancel.variables === l.id}<LoaderCircle
									class="size-4 animate-spin"
									aria-hidden="true"
								/>{:else}<X class="size-4" aria-hidden="true" />{/if}
							Cancel
						</button>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>

<ConfirmDialog
	bind:open={confirmOpen}
	title="Cancel this link?"
	message={target?.status === 'claimed'
		? `The link stops working, and ${target.email ?? 'the person who claimed it'} can't get in with it. An invite you emailed to them still works: revoke them to end that too.`
		: 'The link stops working at once. An invite you sent by email still works.'}
	confirmLabel="Cancel link"
	danger
	onconfirm={onCancel}
/>
