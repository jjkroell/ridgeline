<script lang="ts">
	import Skeleton from '$lib/components/Skeleton.svelte';
	import Seo from '$lib/components/Seo.svelte';
	import { nodeSeo } from '$lib/node-seo';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { api, type Node } from '$lib/api';
	import { shortKey } from '$lib/format';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import RoleBadge from '$lib/components/RoleBadge.svelte';
	import FavoriteStar from '$lib/components/FavoriteStar.svelte';
	import NodeDetail from '$lib/components/NodeDetail.svelte';
	import ObserverBadge from '$lib/components/ObserverBadge.svelte';
	import NodeDiscussion from '$lib/components/community/NodeDiscussion.svelte';
	import { env } from '$lib/env.svelte';

	const pubkey = $derived(page.params.pubkey ?? '');
	let allNodes = $state<Node[]>([]);
	let loading = $state(true);

	const node = $derived(allNodes.find((n) => n.publicKey === pubkey) ?? null);

	async function refresh() {
		try {
			allNodes = await api.nodes();
		} finally {
			loading = false;
		}
	}
	onMount(() => {
		refresh();
		const t = setInterval(refresh, 8000);
		return () => clearInterval(t);
	});
</script>

<Seo {...nodeSeo(node, pubkey)} path={`/nodes/${pubkey}`} />

<PageHeader eyebrow="Node Detail" title={node?.name || shortKey(pubkey, 8, 4)}>
	{#snippet titleLeft()}<FavoriteStar {pubkey} size="md" />{/snippet}
	{#if node}<RoleBadge role={node.role} />{/if}
	{#if node?.observerId}<ObserverBadge id={node.observerId} variant="link" />{/if}
	<a href="/nodes" class="label hover:text-signal transition-colors">← All nodes</a>
</PageHeader>

<div class="px-6 py-6 md:px-10">
	{#if loading}
		<div class="panel px-5 py-6"><Skeleton variant="detail" rows={4} /></div>
	{:else}
		<NodeDetail {pubkey} nodes={allNodes} />
		{#if env.community}
			<div class="mt-6"><NodeDiscussion {pubkey} /></div>
		{/if}
	{/if}
</div>
