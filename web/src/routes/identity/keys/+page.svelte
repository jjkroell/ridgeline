<script lang="ts">
	import PageHeader from '$lib/components/PageHeader.svelte';
	import KeyTable from '$lib/components/KeyTable.svelte';
	import Seo from '$lib/components/Seo.svelte';
</script>

<Seo
	title="Key Table — MeshCore hash IDs to nodes"
	description="Every MeshCore node's public key beside its 1-, 2- and 3-byte hash IDs, name and last advert. Download as CSV or JSON."
	path="/identity/keys"
/>

<PageHeader
	eyebrow="Provisioning"
	title="Key Table"
	intro="Every node's public key beside the hash IDs it uses in packet paths, with its name and last advert. Look up a hop, or download the list for your own analysis."
>
	<a
		href="/identity"
		class="border-line text-fg-dim hover:border-line-bright hover:text-fg rounded-[var(--radius)] border px-3 py-1.5 text-sm transition-colors"
		>← Node Identity</a
	>
</PageHeader>

<KeyTable />
