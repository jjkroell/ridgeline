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

export const AIR_TIP =
	"Packets flying on the live map right now, the same number as its \"animating now\". Every relay is its own flight, so one message passed on by three repeaters counts as several. Only paths that can be placed on the map count, and the live map's packet-type filter applies. Drops back to 0 when the mesh goes quiet.";

/** Call during component setup; read .count. */
export function packetsInAir(nodes: () => Node[]) {
	const engine = new PulseEngine(() => '', () => liveSpeed.value);
	const located = $derived(locatedNodes(nodes()));
	const state = $state({ count: 0 });
	$effect(() => {
		void live.events.length;
		engine.ingest(live.events, located);
		state.count = engine.active(performance.now());
	});
	onMount(() => {
		const t = setInterval(() => (state.count = engine.active(performance.now())), 250);
		return () => clearInterval(t);
	});
	return state;
}
