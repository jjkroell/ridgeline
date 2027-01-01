<script lang="ts">
	// Battery and device status a bot read from this repeater by logging in to it
	// over the radio (POST /api/node-telemetry). Renders nothing until a reading
	// exists, so the panel only appears on nodes someone is polling.
	import { api, type NodeTelemetry } from '$lib/api';
	import { ago } from '$lib/format';
	import { batteryPerDay, batterySpanHours, dailyLows } from '$lib/battery-trend';
	import { EX } from '$lib/expert-tips';
	import Sparkline from './Sparkline.svelte';
	import Tooltip from './Tooltip.svelte';

	let { pubkey, compact = false }: { pubkey: string; compact?: boolean } = $props();

	const ranges = [
		{ label: '24h', sec: 86400 },
		{ label: '7d', sec: 7 * 86400 },
		{ label: '30d', sec: 30 * 86400 }
	];
	let range = $state(7 * 86400);
	let tel = $state<NodeTelemetry | null>(null);
	let everHad = $state(false);

	$effect(() => {
		const key = pubkey;
		const sec = range;
		api.nodeTelemetry(key, sec)
			.then((t) => {
				tel = t;
				if (t.points.length) everHad = true;
			})
			.catch(() => (tel = null));
	});

	const pts = $derived(tel?.points ?? []);
	const last = $derived(pts.length ? pts[pts.length - 1] : null);
	const sum = $derived(tel?.summary);
	const when = (iso: string) => new Date(iso).toLocaleString(undefined, { weekday: 'short', hour: 'numeric', minute: '2-digit' });
	const labels = $derived(pts.map((p) => when(p.recordedAt)));
	const battery = $derived(pts.map((p) => (p.batteryMv && p.batteryMv > 0 ? p.batteryMv / 1000 : null)));
	const noise = $derived(pts.map((p) => p.noiseFloor ?? null));

	const faint = 'var(--color-fg-faint)';
	const steady = { text: '● steady', color: 'var(--color-fg-dim)' };
	// Within a day the useful question is charging or draining right now (per
	// hour); over longer ranges it is whether the sun keeps up (per day).
	const dir = $derived.by(() => {
		if (!battery.some((v) => v != null)) return { text: '', color: faint };
		if (range <= 86400) {
			const r = sum?.batteryTrendMvHr;
			if (r == null || batterySpanHours(pts) < 6) return { text: 'trend after 6 hours', color: faint };
			if (sum?.batteryDir === 'charging') return { text: `▲ charging +${r.toFixed(0)} mV/h`, color: 'var(--color-lime)' };
			if (sum?.batteryDir === 'discharging') return { text: `▼ draining −${Math.abs(r).toFixed(0)} mV/h`, color: 'var(--color-coral)' };
			return steady;
		}
		const d = batteryPerDay(pts);
		if (d == null) return { text: 'trend after 2 days', color: faint };
		if (d >= 5) return { text: `▲ gaining ${d.toFixed(0)} mV/day`, color: 'var(--color-lime)' };
		if (d <= -5) return { text: `▼ losing ${Math.abs(d).toFixed(0)} mV/day`, color: 'var(--color-coral)' };
		return steady;
	});

	const lows = $derived(range > 86400 ? dailyLows(pts) : []);
	const lowLabels = $derived(lows.map((l) => when(new Date(l.at).toISOString())));

	function uptime(s?: number): string {
		if (s == null) return '—';
		const d = Math.floor(s / 86400);
		const h = Math.floor((s % 86400) / 3600);
		return d > 0 ? `${d}d ${h}h` : `${h}h ${Math.floor((s % 3600) / 60)}m`;
	}
</script>

{#if everHad}
	<section class={compact ? 'mt-5' : 'panel'}>
		<div class="{compact ? 'mb-2 px-1' : 'border-line/70 border-b px-5 py-3'} flex flex-wrap items-center gap-2.5">
			<h3 data-caps class="font-display text-fg {compact ? 'text-xs' : 'text-sm'} font-700 tracking-wide uppercase">Device status</h3>
			<Tooltip
				expert={EX.nodeTelemetry}
				text="Read from the repeater itself: a bot logs in to it over the radio about once an hour and asks for its status."
			>
				<span class="text-fg-faint cursor-help text-xs">ⓘ</span>
			</Tooltip>
			<div class="ml-auto flex items-center gap-1">
				{#each ranges as r (r.sec)}
					<button
						onclick={() => (range = r.sec)}
						class="rounded-full border px-2 py-0.5 text-[0.6rem] font-600 transition-colors {range === r.sec
							? 'border-signal text-signal'
							: 'border-line text-fg-faint'}">{r.label}</button
					>
				{/each}
			</div>
		</div>
		<div class={compact ? 'panel' : ''}>
			{#if !last}
				<div class="text-fg-faint px-5 py-6 text-center text-sm">No readings in this range.</div>
			{:else}
				<div class="grid gap-px {compact ? '' : '@md:grid-cols-2'}">
					<div class="px-5 py-4">
						<div class="mb-1 flex items-baseline justify-between">
							<span class="label normal-case">Battery</span>
							<span class="font-mono text-xs tnum" style="color:{dir.color}">{dir.text}</span>
						</div>
						{#if battery.some((v) => v != null)}
							<div class="font-mono text-fg text-lg font-700 tracking-tight tnum">
								{last.batteryMv ? (last.batteryMv / 1000).toFixed(3) + ' V' : '—'}
							</div>
							<div class="mt-2"><Sparkline values={battery} minSpan={0.1} color="var(--color-signal)" {labels} format={(v) => v.toFixed(3) + ' V'} /></div>
							{#if range > 86400}
								<div class="mt-4 flex items-baseline justify-between gap-3">
									<Tooltip
										expert={EX.batteryDailyLow}
										text="The lowest voltage of each day, usually just before sunrise. If it keeps dropping from one day to the next, the solar panel isn't keeping up."
										><span class="label cursor-help normal-case">Lowest each day</span></Tooltip
									>
									{#if lows.length}
										<span class="font-mono text-fg-dim text-right text-xs tnum">{(lows[lows.length - 1].mv / 1000).toFixed(3)} V · {lowLabels[lows.length - 1]}</span>
									{/if}
								</div>
								{#if lows.length >= 2}
									<div class="mt-2"><Sparkline values={lows.map((l) => l.mv / 1000)} minSpan={0.1} height={32} color="var(--color-violet)" labels={lowLabels} format={(v) => v.toFixed(3) + ' V'} /></div>
								{:else}
									<div class="text-fg-faint mt-1 text-xs">The graph starts after two full days of readings.</div>
								{/if}
							{/if}
						{:else}
							<div class="text-fg-faint py-3 text-sm">No battery voltage reported.</div>
						{/if}
					</div>
					<div class="border-line/40 px-5 py-4 {compact ? 'border-t' : '@md:border-l'}">
						<div class="mb-1 flex items-baseline justify-between">
							<span class="label normal-case">Noise floor</span>
						</div>
						{#if noise.some((v) => v != null)}
							<div class="font-mono text-fg text-lg font-700 tracking-tight tnum">
								{last.noiseFloor != null ? last.noiseFloor.toFixed(0) + ' dBm' : '—'}
							</div>
							<div class="mt-2"><Sparkline values={noise} minSpan={6} color="var(--color-amber)" {labels} format={(v) => v.toFixed(0) + ' dBm'} /></div>
						{:else}
							<div class="text-fg-faint py-3 text-sm">No noise floor reported.</div>
						{/if}
					</div>
				</div>
				<div class="border-line/40 text-fg-dim flex flex-wrap gap-x-5 gap-y-1 border-t px-5 py-2.5 font-mono text-[0.68rem] tnum">
					<span>read {ago(last.recordedAt)} ago</span>
					<span>up {uptime(last.uptimeSecs)}{#if sum && sum.reboots > 0} · {sum.reboots} restart{sum.reboots === 1 ? '' : 's'}{/if}</span>
					{#if last.lastSnr != null}<span>last SNR {last.lastSnr.toFixed(1)} dB</span>{/if}
					{#if last.lastRssi != null}<span>RSSI {last.lastRssi.toFixed(0)} dBm</span>{/if}
					{#if last.packetsRecv != null}<span>rx {last.packetsRecv.toLocaleString()} · tx {last.packetsSent?.toLocaleString() ?? '—'}</span>{/if}
					<span>{pts.length} reading{pts.length === 1 ? '' : 's'}</span>
				</div>
			{/if}
		</div>
	</section>
{/if}
