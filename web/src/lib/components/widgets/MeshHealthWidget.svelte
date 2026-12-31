<!--
  Mesh health meter on the Overview: a gauge with the score's traffic-light
  bands, a line on how busy the channel is, and a plain count of devices
  causing trouble. "Details" opens the device list and the score breakdown.
-->
<script lang="ts">
	import { EX } from '$lib/expert-tips';
	import { onMount } from 'svelte';
	import WidgetShell from './WidgetShell.svelte';
	import HealthGauge from '$lib/components/HealthGauge.svelte';
	import MeshHealthModal from '$lib/components/MeshHealthModal.svelte';
	import { overview } from '$lib/overview.svelte';
	import { meshHealth, type MeshHealth } from '$lib/api';
	import { bandColor } from '$lib/mesh-health';
	import { healthTips } from '$lib/mesh-health-tips';
	import Tooltip from '$lib/components/Tooltip.svelte';
	import { portal } from '$lib/portal';
	import { theme } from '$lib/theme.svelte';

	let { base = '' }: { base?: string } = $props();
	const m = overview.meta('meshhealth')!;

	let data = $state<MeshHealth | null>(null);
	let open = $state(false);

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
	const airSpan = $derived(data && data.utilAvgHours > 1.05 ? `the last ${data.utilAvgHours.toFixed(1).replace(/\.0$/, '')} hours` : 'the last hour');
	const airLine = $derived(data?.utilKnown ? `The mesh was on the air ${data.utilPct.toFixed(1)}% of ${airSpan}.` : '');
	// On Harbour the shell's heading has room beside the score; put it there.
	const headLabel = $derived(data ? (airLine ? `${data.label} · ${airLine}` : data.label) : '');
	const total = $derived(data ? data.red + data.amber : 0);
	const plural = (n: number, one: string, many: string) => (n === 1 ? one : many);
	/** One sentence on devices, worst first, so the card reads top to bottom. */
	const devicesLine = $derived.by(() => {
		if (!data) return '';
		if (data.red && data.amber)
			return `${data.red} ${plural(data.red, 'device is', 'devices are')} causing problems now, and ${data.amber} more ${plural(data.amber, 'is', 'are')} worth checking.`;
		if (data.red) return `${data.red} ${plural(data.red, 'device is', 'devices are')} causing problems now.`;
		if (data.amber) return `${data.amber} ${plural(data.amber, 'device is', 'devices are')} worth checking.`;
		return 'No devices are causing problems.';
	});
</script>

<WidgetShell
	stat={ready ? data!.score : null}
	statLabel={ready ? headLabel : ''}
	statTip={healthTips.score}
	statExpert={EX.healthScore}
	statLabelExpert={EX.healthAirtime}
	statLabelTip={ready && data ? `${healthTips.band} ${data.utilKnown ? healthTips.airtime(data) : ''}` : ''}
	title={m.title}
	icon={m.icon}
>
	{#if !data}
		<div class="text-fg-faint px-5 py-10 text-center text-sm">Loading…</div>
	{:else if !ready}
		<div class="text-fg-faint px-5 py-10 text-center text-sm">Still measuring after a restart. Check back in a minute.</div>
	{:else}
		<!-- Side by side, so it fits a fixed-height Harbour widget as well as a card. -->
		<div class="flex items-center gap-4 px-5 {theme.isApple ? 'py-1' : 'py-4'}">
			<Tooltip text={healthTips.score} expert={EX.healthScore} class="w-[40%] max-w-[170px] shrink-0">
				<button onclick={() => (open = true)} class="w-full" aria-label="Mesh health details">
					<HealthGauge score={data.score} />
				</button>
			</Tooltip>
			<div class="min-w-0 flex-1 space-y-1.5 text-sm leading-snug">
				{#if !theme.isApple}
					<div>
						<Tooltip text={healthTips.band} expert={EX.healthScore}><span class="font-display text-2xl font-700" style="color:{bandColor(data.band)}">{data.label}</span></Tooltip>
						<Tooltip text={healthTips.score} expert={EX.healthScore}><span class="text-fg-faint tnum ml-1 text-xs">{data.score} out of 100</span></Tooltip>
					</div>
				{/if}
				{#if data.utilKnown && !theme.isApple}
					<p class="text-fg-dim">
						<Tooltip text={healthTips.airtime(data)} expert={EX.healthAirtime}><span>The mesh was on the air <span class="tnum text-fg">{data.utilPct.toFixed(1)}%</span> of {airSpan}.</span></Tooltip>
					</p>
				{/if}
				<p class="text-fg-dim"><Tooltip text={healthTips.devices} expert={EX.healthDevices}><span>{devicesLine}</span></Tooltip></p>
				<button onclick={() => (open = true)} class="text-signal hover:underline text-xs font-600">
					{total ? `See ${plural(total, 'the device', `the ${total} devices`)}` : 'How the score is worked out'} →
				</button>
			</div>
		</div>
	{/if}
</WidgetShell>

{#if open && data}
	<div use:portal><MeshHealthModal health={data} {base} onclose={() => (open = false)} /></div>
{/if}
