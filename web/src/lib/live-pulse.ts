// Renderer-agnostic propagation-pulse engine for the live map. It owns all the
// lon/lat geometry — resolving a packet's relay-hop prefixes to located nodes,
// animating a comet along that path, and scheduling node ripples — and emits
// per-frame geometry that a renderer turns into pixels. The MapLibre live map
// feeds the output into GeoJSON sources; the WebGL-free Leaflet fallback draws it
// onto a 2-D canvas. Keeping the logic here means both stay identical.
import { liveTypes } from '$lib/live-types.svelte';
import { live } from '$lib/live.svelte';
import type { Node, LiveEvent } from './api';

export type LngLat = [number, number];

const FADE = 700;
const RIPPLE_DUR = 650;
const TRAIL_NODES = 2;


// A packet's hops are all at the originating node's hash size, so the hop length
// is the prefix length to match. A short (1-byte) hop can match several located
// nodes, or only one that is not the relay at all: an unlisted repeater with the
// same first byte (one that never advertised, say). So the whole path is solved
// at once (resolvePathNodes): each hop becomes one of its matching nodes or
// "unknown", choosing the shortest believable chain. Consecutive hops are radio
// neighbours, so a link longer than MAX_HOP_KM is not believable and the hop is
// left unknown rather than drawn to the far node. Repeaters are preferred over
// other roles that share the prefix.

/** Longest believable single radio link. The longest real links on this mesh
 *  (Nanaimo-area hilltops to the north island) measure about 198 km; at 250 km
 *  a southern 1-byte hop could still chain up to Hyde Creek (230 km away). */
export const MAX_HOP_KM = 220;

function km(a: Node, b: Node): number {
	const r = Math.PI / 180;
	const dLat = (b.latitude! - a.latitude!) * r;
	const dLon = (b.longitude! - a.longitude!) * r;
	const h = Math.sin(dLat / 2) ** 2 + Math.cos(a.latitude! * r) * Math.cos(b.latitude! * r) * Math.sin(dLon / 2) ** 2;
	return 12742 * Math.asin(Math.sqrt(h));
}

/** Returns the located points in path order plus whether any hop was a guess
 *  or left out (so the path can be drawn with less confidence). */
export function resolvePath(
	located: Node[],
	path: string[],
	heardBy?: Node | null
): { pts: LngLat[]; uncertain: boolean } {
	const hops = resolvePathNodes(located, path, heardBy);
	return {
		pts: hops.filter((h) => h.node).map((h) => [h.node!.longitude!, h.node!.latitude!] as LngLat),
		uncertain: hops.some((h) => h.ambiguous || h.tooFar)
	};
}

/** One hop of a path, resolved as far as the data honestly allows. */
export interface ResolvedHop {
	/** The raw key prefix carried in the packet. */
	hop: string;
	/** The node it resolved to, or null when nothing located matches (or only
	 *  nodes too far from the path to be the relay; see tooFar). */
	node: Node | null;
	/**
	 * True when more than one located node matched this prefix. The chosen node
	 * is a best guess (the one that fits the rest of the path), NOT a fact:
	 * callers that present a route to a human must show these differently, or
	 * omit them.
	 */
	ambiguous: boolean;
	/** Located nodes matched the prefix, but none is within radio range of the
	 *  hops beside it, so the relay is some other, unlisted node. */
	tooFar?: boolean;
}

// Costs for the path solve. A believable link costs its length in km; an
// impossible one costs IMPOSSIBLE. Leaving a hop unknown costs UNKNOWN, more
// than the two believable links it could save (so a node that fits is always
// used) but less than one impossible link (so a node that cannot fit is dropped).
const IMPOSSIBLE = 100_000;
const UNKNOWN = 2 * MAX_HOP_KM + 1;

/** The located node of the observer that heard a packet, when it has one. Its
 *  position anchors the end of the path: the last hop was in its radio range. */
export function observerNode(located: Node[], observerId?: string): Node | null {
	if (!observerId) return null;
	const key = observerId.toUpperCase();
	return located.find((n) => n.observerId === observerId || n.publicKey === key) ?? null;
}

// resolvePathNodes reports WHICH node each hop resolved to and how confident
// that is, which a route drawn for a human needs; resolvePath (the comet
// animation) uses it too, so the two cannot drift. heardBy, the observer's own
// node, is not part of the path but must be within range of its last hop.
export function resolvePathNodes(located: Node[], path: string[], heardBy?: Node | null): ResolvedHop[] {
	const cands: Node[][] = path.map((hop) => {
		let c = located.filter((n) => n.publicKey.startsWith(hop));
		const reps = c.filter((n) => n.role === 'Repeater');
		if (reps.length) c = reps;
		return c;
	});

	// Shortest-chain solve. best[i][k] is the cheapest believable placement of
	// hops 0..i with hop i at its k-th candidate. The previous placed hop may sit
	// several hops back, with the hops between left unknown: each of those costs
	// UNKNOWN, and the two placed nodes must be within one MAX_HOP_KM per link
	// between them, so an unknown hop never hides an impossible jump.
	const n = path.length;
	const skip = cands.map((c) => (c.length ? UNKNOWN : 0)); // cost of leaving hop h unknown
	const skipSum = [0];
	for (const c of skip) skipSum.push(skipSum[skipSum.length - 1] + c);
	const gap = (from: number, to: number) => skipSum[to] - skipSum[from + 1]; // hops strictly between
	const link = (a: Node, b: Node, links: number) => {
		const d = km(a, b);
		return d > links * MAX_HOP_KM ? IMPOSSIBLE : d;
	};
	const best: number[][] = [];
	const back: ([number, number] | null)[][] = [];
	for (let i = 0; i < n; i++) {
		best[i] = [];
		back[i] = [];
		cands[i].forEach((node, k) => {
			let c = skipSum[i]; // first placed hop: everything before it unknown
			let from = null as [number, number] | null;
			for (let j = 0; j < i; j++)
				cands[j].forEach((prev, l) => {
					const v = best[j][l] + gap(j, i) + link(prev, node, i - j);
					if (v < c) [c, from] = [v, [j, l]];
				});
			best[i][k] = c;
			back[i][k] = from;
		});
	}

	const out: ResolvedHop[] = path.map((hop, i) => ({ hop, node: null, ambiguous: cands[i].length > 1 }));
	let end = null as [number, number] | null;
	let total = skipSum[n]; // every hop unknown
	for (let i = 0; i < n; i++)
		best[i].forEach((v, k) => {
			const t = v + skipSum[n] - skipSum[i + 1] + (heardBy ? link(cands[i][k], heardBy, n - i) : 0);
			if (t < total) [total, end] = [t, [i, k]];
		});
	for (let at = end; at; at = back[at[0]][at[1]]) out[at[0]].node = cands[at[0]][at[1]];
	for (let i = 0; i < n; i++)
		if (!out[i].node && cands[i].length) {
			out[i].tooFar = true;
			out[i].ambiguous = false;
		}
	return out;
}

interface Anim {
	pts: LngLat[];
	seglen: number[]; // cumulative length at each vertex
	total: number;
	color: string;
	kind: string; // payload type, so a renderer can pick a per-type head (Halloween icons)
	n: number; // this comet's number among comets of its kind (seasonal alternate icons)
	born: number;
	dur: number;
	uncertain: boolean;
}
interface Ripple {
	at: LngLat;
	born: number; // when the dot reaches this node (may be in the future)
	color: string;
	kind: string; // the comet's payload type and number (for seasonal sounds)
	n: number;
	played?: boolean; // ripple has begun (emitted as an arrival once)
}

export interface PulseLine {
	coords: LngLat[];
	color: string;
	opacity: number;
}
export interface PulseRing {
	at: LngLat;
	r: number; // radius factor (renderer scales to pixels)
	o: number; // opacity
	color: string;
}
export interface PulseDot {
	at: LngLat;
	color: string;
	kind: string; // payload type of the packet this comet carries
	dx: number; // eastward movement right now (+ east, − west), so a head can face its way
	n: number; // the comet's number among comets of its kind (0, 1, 2…)
}
export interface PulseArrival {
	at: LngLat;
	kind: string; // payload type of the comet that arrived
	n: number; // that comet's number among its kind (PulseDot.n)
}
export interface PulseFrame {
	lines: PulseLine[];
	dots: PulseDot[];
	rings: PulseRing[];
	count: number; // active comets (for the on-screen counter)
	arrivals: PulseArrival[]; // nodes a dot reached this frame (for audio)
}

export class PulseEngine {
	private anims: Anim[] = [];
	private ripples: Ripple[] = [];
	// Fire-on-arrival dedupe: "hash:path" -> time. Observers report the same
	// transmission over several seconds, so firing on arrival animates the flood
	// spreading in real time rather than dumping every branch at once.
	private fired = new Map<string, number>();
	private colorFor: (ev: LiveEvent) => string;
	private speed: () => number;
	private kindCount = new Map<string, number>();

	// colorFor picks a comet's colour from its event — keyed on the message hash
	// so the pulse matches its Recent Packets row (see hashColor in live.svelte).
	// speed is the travel-speed multiplier (the Speed slider), read per new comet.
	constructor(colorFor: (ev: LiveEvent) => string, speed: () => number = () => 1) {
		this.colorFor = colorFor;
		this.speed = speed;
	}

	private addAnim(pts: LngLat[], color: string, kind: string, uncertain: boolean) {
		const seglen = [0];
		for (let i = 1; i < pts.length; i++) {
			const dx = pts[i][0] - pts[i - 1][0],
				dy = pts[i][1] - pts[i - 1][1];
			seglen.push(seglen[i - 1] + Math.hypot(dx, dy));
		}
		const total = seglen[seglen.length - 1];
		const born = performance.now();
		const dur = (900 + pts.length * 280) / (this.speed() || 1);
		const n = this.kindCount.get(kind) ?? 0;
		this.kindCount.set(kind, n + 1);
		this.anims.push({ pts, seglen, total, color, kind, n, born, dur, uncertain });
		if (this.anims.length > 60) this.anims.shift();

		for (let i = 0; i < pts.length; i++) {
			this.ripples.push({
				at: pts[i],
				born: born + (total > 0 ? seglen[i] / total : 0) * dur,
				color,
				kind,
				n
			});
		}
		if (this.ripples.length > 500) this.ripples.splice(0, this.ripples.length - 500);
	}

	// Ingest the newest live events, pulsing each freshly-seen header path once.
	ingest(events: LiveEvent[], located: Node[]) {
		const now = performance.now();
		for (const ev of events.slice(0, 60)) {
			if (!ev.path || ev.path.length < 1) continue;
			// Packet types the viewer has hidden (Map Control → Packet types).
			if (!liveTypes.shows(ev.payloadType)) continue;
			// Only pulse genuinely fresh arrivals — skip the last-hour history the
			// feed seeds into the shared buffer, so the map doesn't burst on load.
			// Timed by when the event reached this browser, not by receivedAt:
			// no clock comparison, so a viewer's fast clock can't stop the map.
			if (!live.arrivedWithin(ev, 20000)) continue;
			const key = ev.messageHash + ':' + ev.path.join(',');
			if (this.fired.has(key)) continue;
			this.fired.set(key, now);
			const { pts, uncertain } = resolvePath(located, ev.path, observerNode(located, ev.observerId));
			if (pts.length >= 2) this.addAnim(pts, this.colorFor(ev), ev.payloadType, uncertain);
		}
		const cutoff = now - 90000;
		for (const [k, t] of this.fired) if (t < cutoff) this.fired.delete(k);
	}

	// position along the polyline at fraction t (0..1)
	private along(a: Anim, t: number): LngLat {
		const d = t * a.total;
		for (let i = 1; i < a.pts.length; i++) {
			if (d <= a.seglen[i]) {
				const segStart = a.seglen[i - 1];
				const f = (d - segStart) / (a.seglen[i] - segStart || 1);
				return [
					a.pts[i - 1][0] + (a.pts[i][0] - a.pts[i - 1][0]) * f,
					a.pts[i - 1][1] + (a.pts[i][1] - a.pts[i - 1][1]) * f
				];
			}
		}
		return a.pts[a.pts.length - 1];
	}

	// The visible "comet" line: from the head position back ~two nodes behind it.
	private trailCoords(a: Anim, travel: number): LngLat[] {
		const d = travel * a.total;
		let lastV = 0;
		for (let i = 1; i < a.pts.length; i++) {
			if (a.seglen[i] <= d) lastV = i;
			else break;
		}
		const tailV = Math.max(0, lastV - (TRAIL_NODES - 1));
		const coords = a.pts.slice(tailV, lastV + 1);
		if (d > a.seglen[lastV]) coords.push(this.along(a, travel)); // head mid-segment
		return coords;
	}

	/** Comets flying at `now` — the live map's "animating now" — without
	 *  computing any geometry, for counting off the map (Overview card). */
	active(now: number): number {
		this.anims = this.anims.filter((a) => now - a.born < a.dur + FADE);
		this.ripples = this.ripples.filter((r) => now - r.born < RIPPLE_DUR);
		return this.anims.length;
	}

	// Compute the geometry to render this frame. `arrivals` lists nodes the dot
	// just reached (caller may play a sound per arrival).
	frame(now: number): PulseFrame {
		const lines: PulseLine[] = [];
		const dots: PulseDot[] = [];
		this.anims = this.anims.filter((a) => now - a.born < a.dur + FADE);
		for (const a of this.anims) {
			const age = now - a.born;
			const travel = Math.min(1, age / a.dur);
			const base = a.uncertain ? 0.45 : 0.85;
			const opacity = age < a.dur ? base : base * (1 - (age - a.dur) / FADE);
			const trail = this.trailCoords(a, travel);
			if (trail.length >= 2) lines.push({ coords: trail, color: a.color, opacity });
			if (age < a.dur) {
				const at = this.along(a, travel);
				const dx = this.along(a, Math.min(1, travel + 0.02))[0] - this.along(a, Math.max(0, travel - 0.02))[0];
				dots.push({ at, color: a.color, kind: a.kind, dx, n: a.n });
			}
		}

		const rings: PulseRing[] = [];
		const arrivals: PulseArrival[] = [];
		this.ripples = this.ripples.filter((r) => now - r.born < RIPPLE_DUR);
		for (const r of this.ripples) {
			const age = now - r.born;
			if (age < 0) continue; // scheduled but not yet reached
			if (!r.played) {
				r.played = true;
				arrivals.push({ at: r.at, kind: r.kind, n: r.n });
			}
			const t = age / RIPPLE_DUR;
			rings.push({ at: r.at, r: 3 + t * 11, o: 0.85 * (1 - t), color: r.color });
		}

		return { lines, dots, rings, count: this.anims.length, arrivals };
	}
}
