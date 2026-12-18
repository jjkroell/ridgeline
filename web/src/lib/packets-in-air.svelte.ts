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
	"Packets flying on the live map right now, the same number as its \"animating now\". Every relay is its own flight, so one message passed on by three repeaters counts as several. Only paths that can be placed on the map count, and the live map's packet-type filter applies. Drops back to 0 when the mesh goes quiet. The figure underneath is bytes per second actually sent on the air, averaged over the last 30 seconds: every packet and every relay of it counted once at its real size, however many observers heard it, and whether or not it can be drawn on the map.";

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
