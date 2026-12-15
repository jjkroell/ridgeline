<!--
  "Packet types" for the live maps: which kinds of packet get animated. On the
  desktop it sits in Map Control (folded to one line until opened); on a phone
  (`list`) it's the body of the Types sheet. Shared `liveTypes` singleton,
  remembered in this browser.
-->
<script lang="ts">
	import { onMount } from 'svelte';
	import { FEED_TYPES } from '$lib/feed-filter.svelte';
	import { liveTypes, TYPE_COLOR } from '$lib/live-types.svelte';

	let { list = false }: { list?: boolean } = $props();
	const OPEN_KEY = 'ridgeline-livemap-types-open';
	let open = $state(false);

	onMount(() => {
		liveTypes.load();
		try {
			open = localStorage.getItem(OPEN_KEY) === '1';
		} catch {
			/* closed */
		}
	});
	function fold() {
		open = !open;
		try {
			localStorage.setItem(OPEN_KEY, open ? '1' : '0');
		} catch {
			/* not remembered */
		}
	}
</script>

{#snippet chips(big: boolean)}
	<div class="flex flex-col items-stretch gap-1">
		{#each FEED_TYPES as t (t.id)}
			{@const on = liveTypes.isShown(t.id)}
			{@const c = TYPE_COLOR[t.id]}
			<button
				onclick={() => liveTypes.toggle(t.id)}
				ondblclick={() => liveTypes.only(t.id)}
				aria-pressed={on}
				title="Click to {on ? 'hide' : 'show'} · double-click to show only {t.label}"
				class="flex items-center gap-1.5 rounded-[var(--radius)] font-medium transition-colors {big
					? 'px-3 py-2.5 text-sm'
					: 'px-2 py-1 text-[0.68rem]'} {on ? 'text-fg' : 'text-fg-faint hover:text-fg-dim line-through decoration-1'}"
				style={on ? `background:color-mix(in srgb, ${c} 14%, transparent)` : ''}
			>
				<span class="inline-block shrink-0 rounded-full {big ? 'h-2.5 w-2.5' : 'h-1.5 w-1.5'}" style="background:{on ? c : 'var(--color-fg-faint)'}"></span>
				{t.label}
			</button>
		{/each}
	</div>
	{#if liveTypes.hidden.length}
		<button onclick={() => liveTypes.showAll()} class="text-signal mt-1.5 w-full text-center hover:underline {big ? 'py-1 text-sm' : 'text-[0.66rem]'}">Show all</button>
	{/if}
{/snippet}

{#if list}
	{@render chips(true)}
{:else}
	<div class="mb-3">
		<button onclick={fold} aria-expanded={open} class="label mb-1 flex w-full items-center justify-between">
			<span>Packet types</span>
			<span class="flex items-center gap-1 normal-case {liveTypes.hidden.length ? 'text-signal' : 'text-fg-faint'}">
				{liveTypes.summary}
				<svg viewBox="0 0 24 24" class="h-3 w-3 transition-transform {open ? '' : '-rotate-90'}" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M6 9l6 6 6-6" /></svg>
			</span>
		</button>
		{#if open}{@render chips(false)}{/if}
	</div>
{/if}
