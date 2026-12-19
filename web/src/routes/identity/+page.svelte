<script lang="ts">
	import PageHeader from '$lib/components/PageHeader.svelte';
	import HashIdPlanner from '$lib/components/HashIdPlanner.svelte';
</script>

<svelte:head><title>Node Identity · Ridgeline</title></svelte:head>

<PageHeader
	eyebrow="Provisioning"
	title="Node Identity"
	intro="Inspect hash-ID collisions and mint a MeshCore key with an available one — all in your browser."
>
	<a
		href="/identity/keys"
		class="border-line text-fg-dim hover:border-line-bright hover:text-fg rounded-[var(--radius)] border px-3 py-1.5 text-sm transition-colors"
		>Key table →</a
	>
</PageHeader>

<HashIdPlanner />
