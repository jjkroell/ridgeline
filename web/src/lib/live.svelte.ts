// Reactive WebSocket connection to /api/live. Exposes a rolling buffer of the
// most recent live events plus connection state, as Svelte 5 runes.
import { serverNow } from '$lib/server-clock.svelte';
import { api, type LiveEvent, type LiveNode } from './api';
import { packetSize } from './packet-size';

// Keep roughly the last hour of events in the rolling buffer. The live feed
// renders this whole window; live-map takes its own newest-N slices from it.
const RETAIN_MS = 60 * 60 * 1000;
// Hard safety cap so a busy mesh can't grow the buffer without bound.
const MAX_EVENTS = 5000;
// Per-minute packet counts are kept apart from that buffer, which on a busy
// mesh (each packet heard by many observers) holds only a minute or two.
const KEEP_MINUTES = 16;
const BPS_WINDOW_MS = 30_000;

/** A collapsed set of related live events shown as one feed row. */
export interface LiveGroup {
	key: string;
	/** 'node' = all of a node's packets of one type; 'hash' = one transmission. */
	kind: 'node' | 'hash';
	payloadType: string;
	routeType: string;
	node?: LiveNode;
	messageHash: string; // representative (latest)
	events: LiveEvent[]; // underlying observations, newest first
	count: number;
	observers: string[];
	bestSnr?: number;
	latest: string;
}

/**
 * Stable, vivid colour for a packet hash. Used to tie a live-map comet to its
 * Recent Packets row: both the animated pulse and the row's flag derive their
 * colour from the same message hash, so it's obvious which comet is which. The
 * hex hash is folded to a hue; saturation/lightness are fixed to read on the
 * dark map and keep distinct packets visually separable.
 */
export function hashColor(hash: string): string {
	let h = 0;
	for (let i = 0; i < hash.length; i++) h = (Math.imul(h, 31) + hash.charCodeAt(i)) >>> 0;
	return `hsl(${h % 360}, 78%, 62%)`;
}

/**
 * Collapse a newest-first list of live events into feed groups. Adverts (and
 * any node-resolved packet) group by node + payload type, so all of node X's
 * adverts share one row; packets with no resolved node group by message hash,
 * so one transmission heard by many observers is a single row.
 */
export function groupLive(events: LiveEvent[]): LiveGroup[] {
	const map = new Map<string, LiveGroup>();
	for (const ev of events) {
		const key = ev.node ? `node:${ev.node.publicKey}:${ev.payloadType}` : `hash:${ev.messageHash}`;
		let g = map.get(key);
		if (!g) {
			g = {
				key,
				kind: ev.node ? 'node' : 'hash',
				payloadType: ev.payloadType,
				routeType: ev.routeType,
				node: ev.node,
				messageHash: ev.messageHash,
				events: [],
				count: 0,
				observers: [],
				latest: ev.receivedAt
			};
			map.set(key, g);
		}
		g.events.push(ev);
		g.count++;
		if (ev.snr != null && (g.bestSnr == null || ev.snr > g.bestSnr)) g.bestSnr = ev.snr;
		if (ev.observerId && !g.observers.includes(ev.observerId)) g.observers.push(ev.observerId);
	}
	return [...map.values()];
}

class LiveFeed {
	events = $state<LiveEvent[]>([]);
	connected = $state(false);
	total = $state(0);
	/** Bytes of distinct packets received over the live socket this session:
	 *  each packet once, however many observers or relays reported it. */
	bytesTotal = $state(0);
	#sessionHashes = new Map<string, number>();
	/** Distinct transmissions (packet + relay path) and their sizes, for
	 *  bytes per second. Each relay is a real transmission on the air. */
	#tx: { t: number; bytes: number }[] = [];
	#txKeys = new Map<string, number>();
	#firstLive = 0;
	/** Distinct packets per clock minute (key: epoch minute), last KEEP_MINUTES. */
	perMinute = $state<Record<number, number>>({});
	#hashMinute = new Map<string, number>();
	#prunedAt = 0;

	#ws: WebSocket | null = null;
	#retry = 0;
	#timer: ReturnType<typeof setTimeout> | null = null;
	#started = false;
	#everConnected = false;
	#hydrating = false;

	// Count a packet once, in the clock minute it was first heard.
	#tally(e: LiveEvent) {
		if (this.#hashMinute.has(e.messageHash)) return;
		const m = Math.floor(+new Date(e.receivedAt) / 60_000);
		const oldest = Math.floor(serverNow() / 60_000) - KEEP_MINUTES;
		if (m < oldest) return;
		this.#hashMinute.set(e.messageHash, m);
		this.perMinute[m] = (this.perMinute[m] ?? 0) + 1;
		if (this.#prunedAt !== oldest) {
			this.#prunedAt = oldest;
			for (const [h, hm] of this.#hashMinute) if (hm < oldest) this.#hashMinute.delete(h);
			for (const k of Object.keys(this.perMinute)) if (+k < oldest) delete this.perMinute[+k];
		}
	}

	// When each event came in over the socket, by THIS browser's clock. Hydrated
	// history never gets an entry. The live map pulses only events that arrived
	// in the last few seconds; judging that from receivedAt (the server's clock)
	// broke on a viewer whose clock ran 20-30 s fast: too little skew for
	// serverNow() to correct (SKEW_IGNORE_MS), yet every packet looked >20 s
	// old, so nothing ever animated (seen on a Windows PC, 2026-11-21).
	// Keyed by observer+hash+time, not the object: events is deep $state, so
	// readers see proxies. Entries older than a minute are pruned as it goes.
	#arrived = new Map<string, number>();
	#arrivedPruned = 0;

	/** Whether ev arrived over the live socket within the last `ms` (local clock). */
	arrivedWithin(ev: LiveEvent, ms: number): boolean {
		const t = this.#arrived.get(ev.observerId + ev.messageHash + ev.receivedAt);
		return t !== undefined && performance.now() - t <= ms;
	}

	#noteArrival(ev: LiveEvent) {
		const now = performance.now();
		this.#arrived.set(ev.observerId + ev.messageHash + ev.receivedAt, now);
		if (now - this.#arrivedPruned < 10_000) return;
		this.#arrivedPruned = now;
		for (const [k, t] of this.#arrived) if (now - t > 60_000) this.#arrived.delete(k);
	}

	#countBytes(ev: LiveEvent) {
		const now = performance.now();
		if (!this.#firstLive) this.#firstLive = now;
		const size = packetSize(ev);
		if (!this.#sessionHashes.has(ev.messageHash)) this.bytesTotal += size;
		this.#sessionHashes.set(ev.messageHash, now);
		const key = ev.messageHash + ':' + (ev.path ?? []).join(',');
		if (!this.#txKeys.has(key)) {
			this.#txKeys.set(key, now);
			this.#tx.push({ t: now, bytes: size });
		}
		// Forget packets after 10 minutes: a flood is over long before that.
		const cutoff = now - 600_000;
		if (this.#tx.length && this.#tx[0].t < now - BPS_WINDOW_MS - 5_000) {
			this.#tx = this.#tx.filter((x) => x.t >= now - BPS_WINDOW_MS);
			for (const [k, t] of this.#txKeys) if (t < cutoff) this.#txKeys.delete(k);
			for (const [k, t] of this.#sessionHashes) if (t < cutoff) this.#sessionHashes.delete(k);
		}
	}

	/** Average bytes per second of distinct transmissions over the last 30 seconds
	 *  (or since the feed connected, if that is shorter). */
	bytesPerSec(now = performance.now()): number {
		if (!this.#firstLive) return 0;
		const from = now - BPS_WINDOW_MS;
		let sum = 0;
		for (let i = this.#tx.length - 1; i >= 0 && this.#tx[i].t >= from; i--) sum += this.#tx[i].bytes;
		const span = Math.min(BPS_WINDOW_MS, Math.max(now - this.#firstLive, 5_000));
		return (sum * 1000) / span;
	}

	start() {
		if (this.#started) return;
		this.#started = true;
		this.#hydrate();
		this.#connect();
	}

	// Seed the buffer with the last hour of history so the feed renders
	// immediately instead of waiting for fresh packets. Also run after every
	// RECONNECT: the socket carries no backlog, so whatever was published while
	// it was down would otherwise be missing from the buffer for good — the page
	// looks connected and healthy while silently omitting messages.
	async #hydrate() {
		if (this.#hydrating) return;
		this.#hydrating = true;
		try {
			const recent = await api.recent(3600);
			const cutoff = serverNow() - RETAIN_MS;
			const seed = recent.filter((e) => +new Date(e.receivedAt) >= cutoff);
			// Anything already in the buffer wins; add only what's missing, keyed by
			// observer+hash+time. Re-sorted newest-first so backfilled events land in
			// order rather than after the ones that arrived while the fetch was in
			// flight (consumers that slice the newest N depend on this).
			const seen = new Set(this.events.map((e) => e.observerId + e.messageHash + e.receivedAt));
			const merged = [
				...this.events,
				...seed.filter((e) => !seen.has(e.observerId + e.messageHash + e.receivedAt))
			];
			merged.sort((a, b) => b.receivedAt.localeCompare(a.receivedAt));
			for (let i = merged.length - 1; i >= 0; i--) this.#tally(merged[i]);
			this.events = merged.slice(0, MAX_EVENTS);
		} catch {
			/* history is best-effort; live stream still works */
		} finally {
			this.#hydrating = false;
		}
	}

	#connect() {
		const proto = location.protocol === 'https:' ? 'wss' : 'ws';
		const ws = new WebSocket(`${proto}://${location.host}/api/live`);
		this.#ws = ws;

		ws.onopen = () => {
			this.connected = true;
			this.#retry = 0;
			// A reconnect means the stream had a gap (daemon redeploy, tunnel blip,
			// laptop sleep, PWA backgrounded). start() already hydrated the first
			// connection, so only backfill from the second onwards.
			if (this.#everConnected) this.#hydrate();
			this.#everConnected = true;
		};
		ws.onmessage = (e) => {
			try {
				const ev = JSON.parse(e.data) as LiveEvent;
				this.#noteArrival(ev);
				this.#tally(ev);
				const cutoff = serverNow() - RETAIN_MS;
				this.events = [ev, ...this.events]
					.filter((x) => +new Date(x.receivedAt) >= cutoff)
					.slice(0, MAX_EVENTS);
				this.total += 1;
				this.#countBytes(ev);
			} catch {
				/* ignore malformed frames */
			}
		};
		ws.onclose = () => {
			this.connected = false;
			this.#scheduleReconnect();
		};
		ws.onerror = () => ws.close();
	}

	#scheduleReconnect() {
		if (this.#timer) return;
		const delay = Math.min(1000 * 2 ** this.#retry, 15000);
		this.#retry += 1;
		this.#timer = setTimeout(() => {
			this.#timer = null;
			this.#connect();
		}, delay);
	}
}

export const live = new LiveFeed();
