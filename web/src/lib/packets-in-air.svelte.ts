// "Packets in the air" on the Overview: the number of packets flying on the
// live map right now (its "N animating now"). Runs the live map's own pulse
// engine on the same live feed, nodes, packet-type filter and speed, just
// without drawing, so the two always agree.
import { onMount } from 'svelte';
import { PulseEngine } from './live-pulse';
import { live } from './live.svelte';
import { liveSpeed } from './live-speed.svelte';
import { locatedNodes } from './map-util';
import type { Node } from './api';

/** Call during component setup; read .count. */
export function packetsInAir(nodes: () => Node[]) {
	const engine = new PulseEngine(() => '', () => liveSpeed.value);
	const located = $derived(locatedNodes(nodes()));
	const state = $state({ count: 0, bps: 0 });
	$effect(() => {
		void live.events.length;
		engine.ingest(live.events, located);
		state.count = engine.active(performance.now());
	});
	onMount(() => {
		const t = setInterval(() => {
			const now = performance.now();
			state.count = engine.active(now);
			state.bps = live.bytesPerSec(now);
		}, 250);
		return () => clearInterval(t);
	});
	return state;
}
