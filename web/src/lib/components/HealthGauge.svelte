<!--
  Mesh health meter: a half-circle gauge with traffic-light bands and a needle
  at the score. The red and amber bands are buttons: they open the list of
  devices in that band (onpick). Bands match analytics/health.go.
-->
<script lang="ts">
	import { HEALTH_GREEN as GREEN } from '$lib/mesh-health';
	let {
		score = null,
		red = 0,
		amber = 0,
		onpick
	}: {
		/** 0–100, or null while loading. */
		score?: number | null;
		red?: number;
		amber?: number;
		onpick?: (band: 'red' | 'amber') => void;
	} = $props();

	const R = 80;
	const CX = 100;
	const CY = 100;
	const GAP = 0.8; // score units between bands

	function pt(s: number, r = R): [number, number] {
		const a = Math.PI - (Math.max(0, Math.min(100, s)) / 100) * Math.PI;
		return [CX + r * Math.cos(a), CY - r * Math.sin(a)];
	}
	function arc(from: number, to: number): string {
		const [x1, y1] = pt(from);
		const [x2, y2] = pt(to);
		return `M ${x1.toFixed(2)} ${y1.toFixed(2)} A ${R} ${R} 0 0 1 ${x2.toFixed(2)} ${y2.toFixed(2)}`;
	}

	const bands = [
		{ id: 'red' as const, from: 0, to: 45 - GAP / 2, color: 'var(--color-coral)', label: 'Unhealthy' },
		{ id: 'amber' as const, from: 45 + GAP / 2, to: 75 - GAP / 2, color: 'var(--color-amber)', label: 'Strained' },
		{ id: 'green' as const, from: 75 + GAP / 2, to: 100, color: GREEN, label: 'Healthy' }
	];
	const counts = $derived({ red, amber, green: 0 });

	const needle = $derived(score === null ? null : pt(score, R - 20));
	let hover = $state('');
</script>

<svg viewBox="0 0 200 112" class="block w-full max-w-[260px]" role="group" aria-label="Mesh health {score ?? 'loading'} out of 100">
	{#each bands as b (b.id)}
		{@const pick = b.id !== 'green' && onpick}
		{@const dim = score !== null && hover && hover !== b.id}
		{#if pick}
			<!-- A wide transparent stroke under the band makes it easy to hit. -->
			<path
				d={arc(b.from, b.to)}
				fill="none"
				stroke="transparent"
				stroke-width="34"
				role="button"
				tabindex="0"
				aria-label="{b.label}: show the {counts[b.id]} device{counts[b.id] === 1 ? '' : 's'} in the {b.id} band"
				class="cursor-pointer focus:outline-none"
				onclick={() => onpick?.(b.id as 'red' | 'amber')}
				onkeydown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), onpick?.(b.id as 'red' | 'amber'))}
				onpointerenter={() => (hover = b.id)}
				onpointerleave={() => (hover = '')}
				onfocus={() => (hover = b.id)}
				onblur={() => (hover = '')}
			/>
		{/if}
		<path
			d={arc(b.from, b.to)}
			fill="none"
			stroke={b.color}
			stroke-width={hover === b.id ? 18 : 14}
			stroke-linecap="butt"
			opacity={dim ? 0.45 : 0.9}
			pointer-events="none"
			style="transition: stroke-width .15s, opacity .15s"
		/>
		{#if b.id !== 'green' && counts[b.id] > 0}
			{@const [bx, by] = pt((b.from + b.to) / 2, R + 17)}
			<g pointer-events="none">
				<circle cx={bx} cy={by} r="8" fill={b.color} />
				<text x={bx} y={by + 3.2} text-anchor="middle" font-size="9.5" font-weight="700" fill="#111">{counts[b.id]}</text>
			</g>
		{/if}
	{/each}
	{#if needle}
		<line x1={CX} y1={CY} x2={needle[0]} y2={needle[1]} stroke="var(--color-fg)" stroke-width="3" stroke-linecap="round" pointer-events="none" style="transition: all .6s ease" />
	{/if}
	<circle cx={CX} cy={CY} r="6" fill="var(--color-fg)" pointer-events="none" />
</svg>
