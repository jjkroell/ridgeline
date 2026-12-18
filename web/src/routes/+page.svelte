<script lang="ts">
	import { onMount } from 'svelte';
	import Seo from '$lib/components/Seo.svelte';
	import { api, type Stats, type Node } from '$lib/api';
	import { live } from '$lib/live.svelte';
	import { ago, fmtNum, fmtBytes } from '$lib/format';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import { isSearchCrawler } from '$lib/crawler';
	import { announce } from '$lib/announce.svelte';
	import { sos } from '$lib/sos.svelte';
	import { overview } from '$lib/overview.svelte';
	import OverviewGrid from '$lib/components/widgets/OverviewGrid.svelte';
	import OverviewCustomizer from '$lib/components/widgets/OverviewCustomizer.svelte';
	import { packetsInAir } from '$lib/packets-in-air.svelte';
	import StatInfoModal from '$lib/components/StatInfoModal.svelte';
	import { portal } from '$lib/portal';

	let stats = $state<Stats | null>(null);
	let nodes = $state<Node[]>([]);
	let error = $state<string | null>(null);
	const air = packetsInAir(() => nodes);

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

	let info = $state<'air' | 'session' | null>(null);

	const cards: { label: string; value: number | undefined; accent: boolean; icon: string; info?: 'air' | 'session'; sub?: string }[] = $derived([
		{ label: 'Nodes', value: stats?.nodes, accent: true, icon: 'node' },
		{ label: 'Packets in the air', value: air.count, accent: false, icon: 'wave', info: 'air', sub: `${fmtBytes(air.bps)}/s` },
		{ label: 'Observations', value: stats?.observations, accent: false, icon: 'pulse', sub: stats?.dbBytes ? `${fmtBytes(stats.dbBytes)} database` : undefined },
		{ label: 'Session Events', value: live.total, accent: false, icon: 'bolt', info: 'session', sub: fmtBytes(live.bytesTotal) }
	]);

	const icons: Record<string, string> = {
		node: 'M12 8a4 4 0 100 8 4 4 0 000-8zM12 2v4m0 12v4M2 12h4m12 0h4',
		wave: 'M12 12h.01M8.5 8.5a5 5 0 0 0 0 7M15.5 8.5a5 5 0 0 1 0 7M5.6 5.6a9 9 0 0 0 0 12.8M18.4 5.6a9 9 0 0 1 0 12.8',
		pulse: 'M2 12h4l3 8 4-16 3 8h6',
		bolt: 'M13 2 4 14h7l-1 8 9-12h-7z'
	};
</script>

<Seo
	title="Ridgeline — Live MeshCore Mesh Observatory for coastal BC"
	description="Live dashboard for the MeshCore LoRa mesh across Vancouver Island and the Lower Mainland — nodes, repeaters, coverage and packets on 909.000 MHz."
	path="/"
/>

{#snippet intro()}
	Ridgeline is a live observatory for the MeshCore LoRa mesh across Vancouver Island and the Lower Mainland of British
	Columbia: an off-grid text messaging network on 909.000 MHz that needs no internet or cell service. New here? See the
	<a href="/settings" class="text-signal hover:underline">recommended radio settings</a>{#if sos.enabled}, the
		<a href="/faq" class="text-signal hover:underline">909.000 MHz FAQ</a> or the
		<a href="/sos" class="text-signal hover:underline">#sos channel</a>{:else}{' '}or the <a href="/faq" class="text-signal hover:underline">909.000 MHz FAQ</a>{/if}.
{/snippet}

<PageHeader eyebrow="Network Observatory" title="Overview" {intro}>
	<button
		onclick={() => (overview.editing = !overview.editing)}
		class="flex items-center gap-2 rounded-[var(--radius)] border px-3 py-2 text-sm font-600 transition-colors {overview.editing
			? 'border-signal/50 text-signal bg-signal/10'
			: 'border-line text-fg-dim hover:border-signal/50 hover:text-signal'}"
	>
		<svg viewBox="0 0 24 24" class="h-4 w-4" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
			<path d="M4 6h10M4 12h7M4 18h13M16 4v4M20 10v4M12 16v4" />
		</svg>
		Customize
	</button>
	<button
		onclick={() => announce.show()}
		class="border-line text-fg-dim hover:border-signal/50 hover:text-signal flex items-center gap-2 rounded-[var(--radius)] border px-3 py-2 text-sm font-600 transition-colors"
	>
		<svg viewBox="0 0 24 24" class="h-4 w-4" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
			<path d="M12 2a7 7 0 0 0-4 12.7V17h8v-2.3A7 7 0 0 0 12 2zM9 21h6M10 17v4m4-4v4" />
		</svg>
		What's new
	</button>
	<div class="font-mono text-fg-dim flex items-center gap-2 text-xs">
		<span data-caps class="text-fg-faint uppercase">Last packet</span>
		<span class="text-signal tnum">{ago(stats?.lastPacketAt)} ago</span>
	</div>
</PageHeader>

<div class="px-6 py-6 md:px-10">
	{#if error && !isSearchCrawler()}
		<div class="panel border-coral/40 text-coral mb-6 px-4 py-3 text-sm">
			Can't reach the daemon — {error}
		</div>
	{/if}

	<!-- Fixed stat row -->
	<div class="grid grid-cols-2 gap-3 lg:grid-cols-4">
		{#each cards as c, i (c.label)}
			<div class="panel rise @container relative overflow-hidden px-5 py-5" style="animation-delay:{i * 50}ms">
				{#if c.accent}
					<div class="from-signal/[0.07] absolute inset-0 bg-gradient-to-br to-transparent"></div>
				{/if}
				<div class="relative">
					<div class="label flex items-center justify-between">
						{#if c.info}
							<button type="button" onclick={() => (info = c.info ?? null)} class="hover:text-fg flex items-center gap-1.5 transition-colors" aria-label="What {c.label} counts">
								{c.label}<span class="text-fg-faint"><svg viewBox="0 0 24 24" class="h-3.5 w-3.5" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9" /><path d="M12 11v5M12 8h.01" /></svg></span>
							</button>
						{:else}
							{c.label}
						{/if}
						<svg viewBox="0 0 24 24" class="h-4 w-4 {c.accent ? 'text-signal' : 'text-fg-faint'}" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d={icons[c.icon]} /></svg>
					</div>
					<div class="font-display tnum mt-3 text-[clamp(1.25rem,13cqw,2.25rem)] leading-tight font-700 {c.accent ? 'text-signal glow-signal' : 'text-fg'}">
						{c.value === undefined ? '—' : fmtNum(c.value)}
					</div>
					{#if c.sub}
						<div class="text-fg-dim tnum mt-1 font-mono text-xs">{c.sub}</div>
					{/if}
				</div>
			</div>
		{/each}
	</div>

	{#if info}
		<div use:portal>
			<StatInfoModal
				which={info}
				count={info === 'air' ? air.count : live.total}
				bytes={info === 'air' ? air.bps : live.bytesTotal}
				onclose={() => (info = null)}
			/>
		</div>
	{/if}

	<!-- Customizable dashboard -->
	{#if overview.editing}
		<OverviewCustomizer />
	{/if}
	<OverviewGrid base="" {nodes} {stats} />
</div>
