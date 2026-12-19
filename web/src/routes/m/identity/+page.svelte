<script lang="ts">
	import HashIdPlanner from '$lib/components/HashIdPlanner.svelte';
</script>

<svelte:head><title>Node Identity · Ridgeline</title></svelte:head>

<a href="/m/identity/keys" class="border-line/60 bg-panel text-fg mx-4 mt-4 flex items-center rounded-2xl border px-4 py-3 text-sm font-600"
	>Key table<span class="text-fg-faint ml-2 text-xs font-400">every hash ID, key and last advert</span><span class="text-fg-faint ml-auto">›</span></a
>
<HashIdPlanner compact />
