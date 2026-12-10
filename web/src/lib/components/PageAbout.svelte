<script lang="ts">
	// The collapsed "About this page" section at the foot of the data pages: the
	// server-written summary (lib/pageSummary). Closed by default so it doesn't
	// push the page around; search engines index collapsed text all the same.
	import { page } from '$app/state';
	import { pageSummary } from '$lib/pageSummary.svelte';

	const sum = $derived(pageSummary.for(page.url.pathname));
</script>

{#if sum?.about?.length}
	<details class="page-about border-line/60 text-fg-dim mx-6 mt-10 mb-8 max-w-5xl border-t pt-4 text-sm leading-relaxed md:mx-10">
		<summary class="text-fg-dim hover:text-fg cursor-pointer select-none">About this page</summary>
		<div class="mt-3 space-y-3">
			{#each sum.about as para (para)}
				<p>{para}</p>
			{/each}
			{#if sum.list?.length}
				<h2 class="text-fg pt-1 text-sm font-600">{sum.listTitle}</h2>
				<ul class="columns-1 gap-8 sm:columns-2 lg:columns-3">
					{#each sum.list as item, i (i)}
						<li class="break-inside-avoid">{item}</li>
					{/each}
				</ul>
			{/if}
		</div>
	</details>
{/if}
