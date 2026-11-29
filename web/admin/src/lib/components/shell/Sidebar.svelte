<script lang="ts">
	import BrandLogo from '../BrandLogo.svelte';
	import SiteCredit from './SiteCredit.svelte';
	import ListeningIcon, { type ListeningIconName } from '../ListeningIcon.svelte';
	import {
		Activity,
		Bot,
		ChartLine,
		CircleUser,
		DatabaseBackup,
		FileAudio,
		History,
		KeyRound,
		ListOrdered,
		Mail,
		MailPlus,
		MicVocal,
		Palette,
		ScrollText,
		SquarePlay,
		UsersRound,
		X
	} from '@lucide/svelte';
	import { page } from '$app/state';
	import { createQuery } from '@tanstack/svelte-query';
	import { listenersQuery } from '#lib/listeners.js';
	import { resolve } from '$app/paths';
	import { MediaQuery } from 'svelte/reactivity';

	let { open = $bindable(false) }: { open?: boolean } = $props();

	const desktop = new MediaQuery('min-width: 1024px');

	type NavItem = {
		href: ReturnType<typeof resolve>;
		label: string;
		exact: boolean;
		/** lucide icon, or a listening brand glyph (rendered as a currentColor mask). */
		icon?: typeof History;
		brand?: ListeningIconName;
		/** Count shown after the label (hidden when 0). */
		badge?: number;
	};

	// Pending invite requests for the Listeners badge (same cache as the Listeners page).
	const listeners = createQuery(() => listenersQuery());
	const pendingRequests = $derived(listeners.data?.pending_requests ?? 0);

	const sections: { label: string; items: NavItem[] }[] = $derived([
		{
			label: 'Listen',
			items: [
				{ href: resolve(''), label: 'Overview', brand: 'headphones', exact: true },
				{ href: resolve('player'), label: 'Player', icon: SquarePlay, exact: false },
				{
					href: resolve('listeners'),
					label: 'Listeners',
					icon: UsersRound,
					exact: false,
					badge: pendingRequests
				},
				{ href: resolve('listen-audio'), label: 'Audio files', icon: FileAudio, exact: false }
			]
		},
		{
			label: 'Library',
			items: [
				{ href: resolve('data/history'), label: 'History', icon: History, exact: false },
				{ href: resolve('data/tracks'), label: 'Tracks', brand: 'track', exact: false },
				{ href: resolve('data/artists'), label: 'Artists', icon: MicVocal, exact: false },
				{ href: resolve('data/playlists'), label: 'Playlists', brand: 'playlist', exact: false },
				{ href: resolve('data/top-playlists'), label: 'Top 50', icon: ListOrdered, exact: false }
			]
		},
		{
			label: 'Insights',
			items: [{ href: resolve('analytics'), label: 'Analytics', icon: ChartLine, exact: false }]
		},
		{
			label: 'System',
			items: [
				{ href: resolve('status'), label: 'Status', icon: Activity, exact: false },
				{ href: resolve('audit'), label: 'Audit log', icon: ScrollText, exact: false }
			]
		},
		{
			label: 'Settings',
			items: [
				{ href: resolve('settings/account'), label: 'Account', icon: CircleUser, exact: false },
				{ href: resolve('settings/spotify'), label: 'Spotify', icon: KeyRound, exact: false },
				{ href: resolve('settings/email'), label: 'Email alerts', icon: Mail, exact: false },
				{
					href: resolve('settings/invite-email'),
					label: 'Invite email',
					icon: MailPlus,
					exact: false
				},
				{
					href: resolve('settings/backups'),
					label: 'Backups',
					icon: DatabaseBackup,
					exact: false
				},
				{ href: resolve('settings/mcp'), label: 'MCP', icon: Bot, exact: false },
				{ href: resolve('settings/appearance'), label: 'Appearance', icon: Palette, exact: false }
			]
		}
	]);

	function isActive(href: string, exact: boolean): boolean {
		const path = page.url.pathname.replace(/\/$/, '') || '/';
		const target = href.replace(/\/$/, '') || '/';
		return exact ? path === target : path === target || path.startsWith(target + '/');
	}
</script>

{#if open}
	<button
		type="button"
		class="fixed inset-0 z-30 bg-ink/30 lg:hidden"
		aria-label="Close navigation"
		onclick={() => (open = false)}
	></button>
{/if}

<aside
	id="app-sidebar"
	class={[
		'fixed inset-y-0 left-0 z-40 flex w-[calc(16rem+env(safe-area-inset-left,0px))] flex-col border-r border-rule bg-paper pt-safe pb-safe pl-safe transition-transform duration-200 lg:sticky lg:top-0 lg:h-dvh lg:translate-x-0',
		open ? 'translate-x-0 shadow-print' : '-translate-x-full'
	]}
	aria-label="Main navigation"
	inert={!open && !desktop.current}
>
	<div class="flex h-16 items-center justify-between gap-2 px-5">
		<a href={resolve('')} class="flex items-center gap-3 rounded-xl">
			<BrandLogo kind="listening-wordmark" class="h-auto w-32" />
			<span class="eyebrow">Admin</span>
		</a>
		<button
			type="button"
			class="btn btn-ghost btn-icon btn-sm lg:hidden"
			aria-label="Close navigation"
			onclick={() => (open = false)}
		>
			<X class="size-4" aria-hidden="true" />
		</button>
	</div>

	<nav class="flex-1 overflow-y-auto px-3 pb-6">
		{#each sections as section, si (si)}
			<div class="mt-4 first:mt-1">
				<p class="eyebrow px-3 pb-1.5">{section.label}</p>
				<ul class="flex flex-col gap-0.5">
					{#each section.items as item (item.href)}
						{@const active = isActive(item.href, item.exact)}
						<li>
							<a
								href={item.href}
								aria-current={active ? 'page' : undefined}
								onclick={() => (open = false)}
								class={[
									'flex min-h-10 items-center gap-3 rounded-lg px-3 py-2 text-sm font-medium transition-colors duration-150',
									active
										? 'bg-spot-select text-on-spot'
										: 'text-ink-soft hover:bg-paper-3 hover:text-ink'
								]}
							>
								{#if item.brand}
									<ListeningIcon name={item.brand} mode="mask" class="size-4.5" />
								{:else if item.icon}
									<item.icon class="size-4.5 shrink-0" aria-hidden="true" />
								{/if}
								{item.label}
								{#if item.badge}
									<span
										class="ml-auto rounded-full bg-spot-butter px-1.5 font-mono text-[0.6875rem] text-on-spot tabular-nums"
										>{item.badge}<span class="sr-only"> waiting</span></span
									>
								{/if}
							</a>
						</li>
					{/each}
				</ul>
			</div>
		{/each}
	</nav>

	<!-- Live baoopn credit (same as the public footer), linking back to the main site. -->
	<div class="border-t border-rule px-5 py-3">
		<SiteCredit />
	</div>
</aside>
