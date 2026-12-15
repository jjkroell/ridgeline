<!--
  Packet travel-speed slider for the live map's "Map Control" panel. Steps
  through the SPEEDS presets (¼× … 3×) on the shared `liveSpeed` singleton;
  new comets pick it up as they launch.
-->
<script lang="ts">
	import { onMount } from 'svelte';
	import { liveSpeed, SPEEDS, speedLabel } from '$lib/live-speed.svelte';
	import MapSection from './MapSection.svelte';

	onMount(() => liveSpeed.load());
	const idx = $derived(Math.max(0, SPEEDS.indexOf(liveSpeed.value)));
</script>

<MapSection id="speed" title="Speed" summary={speedLabel(liveSpeed.value)} changed={liveSpeed.value !== 1}>
	<input
		type="range"
		min="0"
		max={SPEEDS.length - 1}
		step="1"
		value={idx}
		oninput={(e) => liveSpeed.set(SPEEDS[+e.currentTarget.value])}
		aria-label="Packet speed"
		aria-valuetext={speedLabel(liveSpeed.value)}
		class="accent-signal h-1 w-full cursor-pointer"
	/>
	<div class="text-fg-faint mt-0.5 flex justify-between text-[0.58rem]">
		<span>Slower</span>
		{#if liveSpeed.value !== 1}<button onclick={() => liveSpeed.set(1)} class="text-signal hover:underline">Normal</button>{/if}
		<span>Faster</span>
	</div>
</MapSection>
