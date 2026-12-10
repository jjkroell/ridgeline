<script lang="ts">
	import { page } from '$app/state';
	import { pageSummary } from '$lib/pageSummary.svelte';
	interface Props {
		eyebrow: string;
		title: string;
		/** Optional adornment rendered inline to the left of the title (e.g. a star). */
		titleLeft?: import('svelte').Snippet;
		/** What the page shows, in a sentence or two under the title. It is also the
		    only text search engines get on the data pages: they can't load /api/. */
		intro?: string | import('svelte').Snippet;
		children?: import('svelte').Snippet;
	}
	let { eyebrow, title, titleLeft, intro, children }: Props = $props();

	// The page's live figures (lib/pageSummary), server-written so they are there
	// even before the page's own data loads.
	const live = $derived(pageSummary.for(page.url.pathname)?.live);
</script>

<header class="flex flex-wrap items-end justify-between gap-4 px-6 py-6 md:px-10">
	<div class="rise">
		<div class="label mb-2 flex items-center gap-2">
			<span data-eyebrow-rule class="bg-signal/70 inline-block h-px w-6"></span>
			{eyebrow}
		</div>
		<div class="flex items-center gap-3">
			{#if titleLeft}{@render titleLeft()}{/if}
			<h1 class="font-display text-fg text-3xl font-700 tracking-tight md:text-4xl">{title}</h1>
		</div>
	</div>
	{#if children}
		<div class="rise flex flex-wrap items-center gap-3 *:whitespace-nowrap" style="animation-delay:60ms">
			{@render children()}
		</div>
	{/if}
	{#if intro}
		<p class="rise text-fg-dim -mt-1 max-w-5xl basis-full text-sm leading-relaxed">
			{#if typeof intro === 'string'}{intro}{:else}{@render intro()}{/if}
			{#if live}<span class="page-live block pt-1">{live}</span>{/if}
		</p>
	{/if}
</header>
