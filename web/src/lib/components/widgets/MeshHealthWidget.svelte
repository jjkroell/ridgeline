<!--
  Mesh health meter on the Overview: a gauge with traffic-light bands. Tapping
  the red or amber band lists the devices hurting the mesh (MeshHealthModal).
-->
<script lang="ts">
	import { onMount } from 'svelte';
	import WidgetShell from './WidgetShell.svelte';
	import HealthGauge from '$lib/components/HealthGauge.svelte';
	import MeshHealthModal from '$lib/components/MeshHealthModal.svelte';
	import { overview } from '$lib/overview.svelte';
	import { meshHealth, type MeshHealth } from '$lib/api';
	import { bandColor } from '$lib/mesh-health';
	import { portal } from '$lib/portal';
	import { theme } from '$lib/theme.svelte';

	let { base = '' }: { base?: string } = $props();
	const m = overview.meta('meshhealth')!;

	let data = $state<MeshHealth | null>(null);
	let open = $state<'red' | 'amber' | null>(null);

	async function load() {
		try {
			data = await meshHealth.get();
		} catch {
			/* keep last */
		}
	}
	onMount(() => {
		load();
		const t = setInterval(load, 60000);
		return () => clearInterval(t);
	});

	const ready = $derived(!!data?.ready);
	const pick = (b: 'red' | 'amber') => data && ready && (open = b);
</script>

<WidgetShell stat={ready ? data!.score : null} statLabel={ready ? data!.label : ''} title={m.title} icon={m.icon}>
	{#if !data}
		<div class="text-fg-faint px-5 py-10 text-center text-sm">Loading…</div>
	{:else if !ready}
		<div class="text-fg-faint px-5 py-10 text-center text-sm">Still measuring after a restart. Check back in a minute.</div>
	{:else}
		<!-- Side by side, so it fits a fixed-height Harbour widget as well as a card. -->
		<div class="flex items-center gap-4 px-5 {theme.isApple ? 'py-1' : 'py-4'}">
			<div class="w-[46%] max-w-[220px] shrink-0">
				<HealthGauge score={data.score} red={data.red} amber={data.amber} onpick={pick} />
			</div>
			<div class="min-w-0 flex-1">
				{#if !theme.isApple}
					<div class="font-display text-2xl font-700" style="color:{bandColor(data.band)}">{data.label}</div>
					<div class="text-fg-faint tnum text-xs">{data.score}/100</div>
				{/if}
				{#if data.utilKnown}
					<div class="text-fg-faint tnum text-xs">Channel {data.utilPct.toFixed(1)}% busy</div>
				{/if}
				<div class="mt-2 flex flex-col items-start gap-1.5">
					{#each [{ b: 'red' as const, n: data.red, t: 'hurting the mesh' }, { b: 'amber' as const, n: data.amber, t: 'worth a look' }] as x (x.b)}
						<button
							onclick={() => pick(x.b)}
							class="border-line text-fg-dim hover:text-fg flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs whitespace-nowrap transition-colors"
							style={x.n ? `border-color:${bandColor(x.b)}` : ''}
						>
							<span class="h-2 w-2 rounded-full" style="background:{bandColor(x.b)}"></span>
							<span class="tnum font-600 text-fg">{x.n}</span>
							{x.t}
						</button>
					{/each}
				</div>
			</div>
		</div>
	{/if}
</WidgetShell>

{#if open && data}
	<div use:portal><MeshHealthModal health={data} band={open} {base} onclose={() => (open = null)} /></div>
{/if}
