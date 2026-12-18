<script lang="ts">
	import Seo from '$lib/components/Seo.svelte';
	import { onMount } from 'svelte';
	import { api, type Stats, type Node } from '$lib/api';
	import { live } from '$lib/live.svelte';
	import { ago, fmtNum, fmtBytes } from '$lib/format';
	import { overview } from '$lib/overview.svelte';
	import OverviewGrid from '$lib/components/widgets/OverviewGrid.svelte';
	import OverviewCustomizer from '$lib/components/widgets/OverviewCustomizer.svelte';
	import { packetsInAir, AIR_TIP } from '$lib/packets-in-air.svelte';

	let stats = $state<Stats | null>(null);
	let nodes = $state<Node[]>([]);
	let error = $state<string | null>(null);

	async function refresh() {
		try {
			[stats, nodes] = await Promise.all([api.stats(), api.nodes()]);
			error = null;
		} catch (e) {
			error = (e as Error).message;
		}
	}
	onMount(() => {
		refresh();
		const t = setInterval(refresh, 5000);
		return () => clearInterval(t);
	});

	// See the desktop Overview: one live event per observer report.
	const air = packetsInAir(() => nodes);
	let tipFor = $state('');
	const tips: Record<string, string> = {
		Session:
			'Every packet report this browser has received from the live feed since you opened the page. Each observer that hears a packet sends its own report, so one packet can count many times. The size underneath counts each packet once, at its real size on the air. Resets when you reload.',
		'In the air': AIR_TIP
	};

	const kpis = $derived([
		{ label: 'Nodes', value: stats?.nodes ?? 0, accent: true, sub: '' },
		{ label: 'In the air', value: air.count, accent: false, sub: `${fmtBytes(air.bps)}/s` },
		{ label: 'Packets', value: stats?.observations ?? 0, accent: false, sub: '' },
		{ label: 'Session', value: live.total, accent: false, sub: fmtBytes(live.bytesTotal) }
	]);
</script>

<Seo title="Overview" description="Live MeshCore mesh overview." path="/m" />

<div class="px-4 py-4">
	<div class="mb-3 flex items-center gap-2">
		<div class="text-fg-faint flex items-center gap-2 font-mono text-[0.68rem]">
			<span data-caps class="uppercase">Last packet</span>
			<span class="text-signal tnum">{ago(stats?.lastPacketAt)} ago</span>
		</div>
		<button
			onclick={() => (overview.editing = !overview.editing)}
			class="ml-auto flex items-center gap-1.5 rounded-full border px-3 py-1.5 text-xs font-600 transition-colors {overview.editing
				? 'border-signal/50 text-signal bg-signal/10'
				: 'border-line text-fg-dim'}"
		>
			<svg viewBox="0 0 24 24" class="h-3.5 w-3.5" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
				<path d="M4 6h10M4 12h7M4 18h13M16 4v4M20 10v4M12 16v4" />
			</svg>
			Customize
		</button>
	</div>

	{#if error}
		<div class="border-coral/40 bg-coral/5 text-coral mb-4 rounded-xl border px-4 py-3 text-sm">
			Can't reach the daemon — {error}
		</div>
	{/if}

	<!-- Fixed KPI tiles -->
	<div class="grid grid-cols-2 gap-3">
		{#each kpis as k (k.label)}
			{#snippet body()}
				{#if k.accent}<div class="from-signal/[0.08] absolute inset-0 bg-gradient-to-br to-transparent"></div>{/if}
				<div class="relative">
					<div class="label flex items-center gap-1.5">
						{k.label}{#if tips[k.label]}<span class="text-fg-faint"><svg viewBox="0 0 24 24" class="h-3.5 w-3.5" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9" /><path d="M12 11v5M12 8h.01" /></svg></span>{/if}
					</div>
					<!-- Long counts (Packets runs to 8+ digits) shrink with the tile instead of clipping. -->
					<div
						class="font-display tnum mt-1.5 font-700 whitespace-nowrap {fmtNum(k.value).length > 6
							? 'text-[clamp(1rem,15cqw,1.875rem)]'
							: 'text-3xl'} {k.accent ? 'text-signal glow-signal' : 'text-fg'}"
					>
						{fmtNum(k.value)}
					</div>
					{#if k.sub}<div class="text-fg-dim tnum mt-0.5 font-mono text-[0.68rem]">{k.sub}</div>{/if}
				</div>
			{/snippet}
			{#if tips[k.label]}
				<button
					type="button"
					onclick={() => (tipFor = tipFor === k.label ? '' : k.label)}
					aria-expanded={tipFor === k.label}
					aria-controls="kpi-tip"
					class="border-line/60 bg-panel @container relative overflow-hidden rounded-2xl border px-4 py-4 text-left"
				>
					{@render body()}
				</button>
			{:else}
				<div class="border-line/60 bg-panel @container relative overflow-hidden rounded-2xl border px-4 py-4">
					{@render body()}
				</div>
			{/if}
		{/each}
	</div>
	{#if tipFor}
		<p id="kpi-tip" class="text-fg-dim border-line/60 bg-panel mt-3 rounded-2xl border px-4 py-3 text-xs leading-relaxed">
			<span class="text-fg font-600">{tipFor}:</span> {tips[tipFor]}
		</p>
	{/if}

	<!-- Customizable dashboard -->
	{#if overview.editing}
		<OverviewCustomizer />
	{/if}
	<OverviewGrid base="/m" {nodes} {stats} />
</div>
