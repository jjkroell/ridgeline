<!--
  The title of a collapsible admin card: a chevron plus the card's heading,
  clicking either opens or closes it (same look as Members and Email log).
-->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import type { CardOpen } from '$lib/card-open.svelte';

	let { card, children }: { card: CardOpen; children: Snippet } = $props();
</script>

<button
	type="button"
	onclick={card.toggle}
	aria-expanded={card.open}
	title={card.open ? 'Collapse' : 'Expand'}
	class="hover:text-signal -m-1 inline-flex min-w-0 items-center gap-2.5 p-1 text-left transition-colors"
>
	<span
		class="text-fg-faint inline-block shrink-0 text-[0.7rem] transition-transform duration-150"
		style="transform: rotate({card.open ? 90 : 0}deg)">▶</span
	>
	{@render children()}
</button>
