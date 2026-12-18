<script lang="ts">
	// Map notices with nowhere to draw a ring: nodes an admin marked (see
	// RepeatsPanel) that have no position on file. A chip per node on the map
	// itself, opening the same explanation as a ring (NodeNoticeModal). With
	// `all` it lists located ones too — for the WebGL-free map, which draws no
	// rings. Polling is started by the map page (nodeNotices.watch).
	import { nodeNotices } from '$lib/node-notices.svelte';

	let { all = false, compact = false }: { all?: boolean; compact?: boolean } = $props();

	const chips = $derived(nodeNotices.visible.filter((n) => all || n.latitude == null || n.longitude == null));
</script>

{#if chips.length}
	<div class="pointer-events-none flex max-w-full flex-col items-center gap-1.5">
		{#each chips as n (n.publicKey)}
			{@const active = !!n.repeat?.active}
			{@const located = n.latitude != null && n.longitude != null}
			<button
				type="button"
				onclick={() => nodeNotices.show(n.publicKey)}
				class="pointer-events-auto flex max-w-full items-center gap-2 rounded-full font-600 shadow-lg {compact
					? 'px-3 py-1.5 text-[0.68rem]'
					: 'px-3.5 py-1.5 text-xs'}"
				style={active ? 'background:#ff9f0a;color:#1c1300' : 'background:#8a6a3a;color:#fff'}
				title="What's happening with {n.name}"
			>
				<span class="relative flex h-2 w-2 shrink-0">
					{#if active}<span class="absolute inline-flex h-full w-full animate-ping rounded-full bg-current opacity-60"></span>{/if}
					<span class="relative inline-flex h-2 w-2 rounded-full bg-current"></span>
				</span>
				<span class="truncate">{n.name}</span>
				<span class="shrink-0 font-500 opacity-80"
					>· {active ? 'repeating' : 'was repeating'}{located ? '' : ' · no map position'}</span
				>
			</button>
		{/each}
	</div>
{/if}
