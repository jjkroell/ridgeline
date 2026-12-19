<!--
  Mesh health meter: a half-circle gauge with traffic-light bands and a needle
  at the score. The bands are the score's (whole mesh), not devices'; device
  counts live beside it in plain text. Bands match analytics/health.go.
-->
<script lang="ts">
	import { HEALTH_GREEN as GREEN } from '$lib/mesh-health';
	let {
		score = null
	}: {
		/** 0–100, or null while loading. */
		score?: number | null;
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

	const needle = $derived(score === null ? null : pt(score, R - 20));
</script>

<svg viewBox="0 0 200 112" class="block w-full max-w-[260px]" role="img" aria-label="Mesh health {score ?? 'loading'} out of 100">
	{#each bands as b (b.id)}
		{@const here = score !== null && score >= b.from - 1 && score <= b.to + 1}
		<path
			d={arc(b.from, b.to)}
			fill="none"
			stroke={b.color}
			stroke-width="14"
			stroke-linecap="butt"
			opacity={score === null || here ? 0.95 : 0.35}
		/>
	{/each}
	{#if needle}
		<line x1={CX} y1={CY} x2={needle[0]} y2={needle[1]} stroke="var(--color-fg)" stroke-width="3" stroke-linecap="round" style="transition: all .6s ease" />
	{/if}
	<circle cx={CX} cy={CY} r="6" fill="var(--color-fg)" />
</svg>
