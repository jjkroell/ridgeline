<!--
  "Packet types" for the live maps: which kinds of packet get animated. On the
  desktop it's a section of Map Control (closed until opened); on a phone
  (`list`) it's the body of the Types sheet. Shared `liveTypes` singleton,
  remembered in this browser.
-->
<script lang="ts">
	import { onMount } from 'svelte';
	import { FEED_TYPES } from '$lib/feed-filter.svelte';
	import { liveTypes, TYPE_COLOR } from '$lib/live-types.svelte';
	import MapSection from './MapSection.svelte';

	let { list = false }: { list?: boolean } = $props();
	onMount(() => liveTypes.load());
	const allHidden = $derived(liveTypes.hidden.length === FEED_TYPES.length);
</script>

{#snippet chips(big: boolean)}
	<div class="flex flex-col items-stretch gap-1">
		{#each FEED_TYPES as t (t.id)}
			{@const on = liveTypes.isShown(t.id)}
			{@const c = TYPE_COLOR[t.id]}
			<button
				onclick={() => liveTypes.toggle(t.id)}
				aria-pressed={on}
				class="flex items-center gap-1.5 rounded-[var(--radius)] font-medium transition-colors {big
					? 'px-3 py-2.5 text-sm'
					: 'px-2 py-1 text-[0.68rem]'} {on ? 'text-fg' : 'text-fg-faint hover:text-fg-dim'}"
				style={on ? `background:color-mix(in srgb, ${c} 14%, transparent)` : ''}
			>
				<span class="inline-block shrink-0 rounded-full {big ? 'h-2.5 w-2.5' : 'h-1.5 w-1.5'}" style="background:{on ? c : 'var(--color-fg-faint)'}"></span>
				{t.label}
			</button>
		{/each}
	</div>
	<div class="mt-1.5 flex justify-between {big ? 'px-1 text-sm' : 'text-[0.64rem]'}">
		<button onclick={() => liveTypes.showAll()} disabled={!liveTypes.hidden.length} class="text-signal hover:underline disabled:text-fg-faint disabled:no-underline">Show all</button>
		<button onclick={() => liveTypes.hideAll()} disabled={allHidden} class="text-signal hover:underline disabled:text-fg-faint disabled:no-underline">Hide all</button>
	</div>
{/snippet}

{#if list}
	{@render chips(true)}
{:else}
	<MapSection id="types" title="Packet types" summary={liveTypes.summary} changed={liveTypes.hidden.length > 0} defaultOpen={false}>
		{@render chips(false)}
	</MapSection>
{/if}
