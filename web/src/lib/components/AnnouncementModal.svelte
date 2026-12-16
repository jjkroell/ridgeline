<script lang="ts">
	import Modal from './Modal.svelte';
	import { announce } from '$lib/announce.svelte';
	import { env } from '$lib/env.svelte';
	import { goto } from '$app/navigation';
	import { onMount } from 'svelte';
	import { seasonal } from '$lib/seasonal.svelte';

	// Each entry is one new capability, in user-facing terms. While a season is
	// in force its own items lead (see $lib/seasonal.svelte; they vanish when it
	// ends), then the newest release's (`latest`, red: #sos ending);
	// `settings` is an earlier one, under an "Earlier" label.
	onMount(() => seasonal.load());
	const season = $derived(seasonal.season);
	function trySeason() {
		if (!seasonal.on) seasonal.toggle();
		announce.close();
		goto('/live-map');
	}
	type Item = { icon: string; title: string; body: string; href?: string; cta?: string };
	// Ridgeline's #sos integration ends at 23:59 Pacific on 31 January 2027
	// (store.SOSRetireAt). Once it has, these go and nothing here mentions #sos.
	const ending: Item[] = [
		{
			icon: 'M12 7v5l3 2M12 3a9 9 0 110 18 9 9 0 010-18z',
			title: 'Ridgeline stops monitoring #sos on January 31',
			body: 'At 23:59 Pacific on Sunday, January 31, Ridgeline ends everything it does with the #sos channel: alert emails and the sign-up for them, the alarm, the red rings on the maps, the list of who is monitoring and the #sos guide. #sos also stops being a built-in channel here. Until then, everything works as it does now. For why it’s being turned off, or any other questions about it, please contact Patrick, VA7FI.'
		},
		{
			icon: 'M12 9v4M12 17h.01M10.3 3.9L1.8 18a2 2 0 001.7 3h17a2 2 0 001.7-3L13.7 3.9a2 2 0 00-3.4 0z',
			title: 'In an emergency, call 911',
			body: 'If you have any phone or cell service, call 911 first. The mesh is not an emergency service, and nothing on it reaches emergency services by itself.'
		},
		{
			icon: 'M5 12l5 5L20 7',
			title: 'Your settings and channel list',
			body: 'Your #sos alert-email choice and monitoring entry stop being used on January 31 and are deleted 45 days later. If #sos is in your channel list here, it stays as an ordinary channel that you can remove.'
		}
	];
	// Shown with the newest note, in the ordinary (not red) style.
	const more: Item[] = [
		{
			icon: 'M3 12h18M12 3a14 14 0 010 18M12 3a14 14 0 000 18M12 3a9 9 0 110 18 9 9 0 010-18z',
			title: 'New address: ridgeline.meshbc.ca',
			body: 'Ridgeline now lives at ridgeline.meshbc.ca. Old ridgeline.ve7kod.ca links and bookmarks still work: they forward to the new address.'
		},
		{
			icon: 'M13 2L3 14h9l-1 8 10-12h-9l1-8z',
			title: 'A faster Ridgeline',
			body: 'Ridgeline now stores what the mesh hears in a far more compact form: the same history in 2.4 GB instead of 6.4 GB. Pages, maps and node history should load faster.'
		}
	];
	const latest = $derived(env.sosRetired ? [] : ending);
	const settings: Item[] = [
		{
			icon: 'M4 6h9m4 0h3M4 12h3m4 0h9M4 18h11m4 0h1M15 4v4M9 10v4M17 16v4',
			title: 'Recommended settings, all on one page',
			body: 'The About page is now Settings: the radio settings every node on the mesh needs (909.000 MHz, 62.5 kHz, SF7, CR5), which path hash ID size to use, and the recommended settings for repeaters. Find it under Settings in the sidebar (on a phone, More → Radio settings). The sections on bridging and on what the mesh carries moved to the FAQ, and old links to them still work.',
			href: '/settings',
			cta: 'Open Settings'
		},
		{
			icon: 'M4 5h16v14H4zM7 9l3 3-3 3M12 15h5',
			title: 'Run a repeater? Pick your neighbour count, copy the commands',
			body: 'The page has advert intervals, and TX delay values based on how many neighbours your repeater hears, with a short explanation of what each setting does. Choose your neighbour count and it lists the commands to send, each with its own Copy button.'
		}
	];
</script>

{#snippet heading(text: string)}
	<div class="border-line/60 mt-5 mb-4 flex items-center gap-3 border-t pt-4">
		<span class="label" data-caps>{text}</span>
	</div>
{/snippet}

{#snippet list(items: Item[], red: boolean)}
	<ul class="flex flex-col gap-4">
		{#each items as item (item.title)}
			<li class="flex items-start gap-3">
				<span
					class="mt-0.5 grid h-9 w-9 shrink-0 place-items-center rounded-full {red ? 'text-coral' : 'bg-signal/10 text-signal'}"
					style={red ? 'background:color-mix(in srgb, var(--color-coral) 14%, transparent)' : undefined}
				>
					<svg
						viewBox="0 0 24 24"
						class="h-[18px] w-[18px]"
						fill="none"
						stroke="currentColor"
						stroke-width="1.6"
						stroke-linecap="round"
						stroke-linejoin="round"><path d={item.icon} /></svg
					>
				</span>
				<div class="min-w-0">
					<div class="text-fg text-sm font-600">{item.title}</div>
					<div class="text-fg-dim mt-0.5 text-sm leading-relaxed">{item.body}</div>
					{#if item.href}
						<a
							href={item.href}
							onclick={() => announce.close()}
							class="mt-2.5 inline-block rounded-[var(--radius)] px-4 py-2 text-sm font-600 transition-[filter] hover:brightness-110 {red
								? 'bg-coral text-ink'
								: 'bg-signal/15 text-signal border-signal/40 border'}"
							>{item.cta}</a
						>
					{/if}
				</div>
			</li>
		{/each}
	</ul>
{/snippet}

{#if announce.open}
	<Modal onclose={() => announce.close()} size="2xl">
		<div class="border-line/70 flex items-center gap-3 border-b px-6 py-4">
			<span class="bg-signal/15 text-signal rounded-full px-2.5 py-1 text-xs font-700">New</span>
			<h2 class="font-display text-fg text-lg font-700">What's new on Ridgeline</h2>
			<button
				onclick={() => announce.close()}
				class="text-fg-faint hover:text-fg ml-auto text-xl leading-none"
				aria-label="Close">✕</button
			>
		</div>

		<div class="min-h-0 flex-1 overflow-y-auto px-6 py-5">
			{#if latest.length}
				<section
					class="relative mb-1 overflow-hidden rounded-[var(--radius)] border px-4 py-4"
					style="border-color:color-mix(in srgb, var(--color-coral) 45%, var(--color-line));background:color-mix(in srgb, var(--color-coral) 7%, transparent)"
				>
					<span class="bg-coral absolute inset-y-0 left-0 w-[3px]" aria-hidden="true"></span>
					<div class="text-coral mb-3 text-xs font-700 tracking-wide uppercase" data-caps>Important</div>
					{@render list(latest, true)}
				</section>
				{@render heading('Also new')}
			{/if}
			{#if season}
			<ul class="flex flex-col gap-4">
				{#each season.announce as item (item.title)}
					<li class="flex items-start gap-3">
						<span class="mt-0.5 grid h-9 w-9 shrink-0 place-items-center rounded-full text-lg leading-none" style="background:color-mix(in srgb, {season.accent} 16%, transparent)" aria-hidden="true"><img src={seasonal.src(item.emoji)} alt="" class="h-5 w-5" /></span>
						<div class="min-w-0">
							<div class="text-fg text-sm font-600">{item.title}</div>
							<div class="text-fg-dim mt-0.5 text-sm leading-relaxed">{item.body}</div>
						</div>
					</li>
				{/each}
			</ul>
				<div class="mt-4"></div>
			{/if}
			{@render list(more, false)}
			{@render heading('Earlier: recommended settings')}
			{@render list(settings, false)}
		</div>

		<div class="border-line/70 flex flex-wrap items-center justify-end gap-x-3 gap-y-2 border-t px-6 py-4">
			{#if season}
				<button
					onclick={trySeason}
					class="rounded-[var(--radius)] border px-4 py-2 text-sm font-600 transition-[filter] hover:brightness-125"
					style="border-color:color-mix(in srgb, {season.accent} 50%, transparent);color:{season.accent}"
					><img src={seasonal.src(season.emoji)} alt="" class="mr-1.5 inline h-4 w-4 align-[-0.15em]" />{season.tryLabel}</button
				>
			{/if}
			<button
				onclick={() => announce.close()}
				class="bg-signal/15 text-signal border-signal/40 hover:bg-signal/25 rounded-[var(--radius)] border px-4 py-2 text-sm font-600 transition-colors"
				>Got it</button
			>
		</div>
	</Modal>
{/if}
