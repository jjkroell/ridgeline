<script lang="ts">
	import { EX } from '$lib/expert-tips';
	import { onMount, untrack } from 'svelte';
	import maplibregl from 'maplibre-gl';
	// Needed for marker/control styling when this component is reached directly
	// (e.g. /nodes/[pubkey]) without having visited a full map route first.
	import 'maplibre-gl/dist/maplibre-gl.css';
	import QRCode from 'qrcode';
	import { copyText } from '$lib/mobile/context-menu.svelte';
	import { api, type Node, type NodeAnalytics, type NodeHistoryEntry, type NodeObserverStat, type NodeActivity, type BlockEntry, type RFNeighbors, type Repeat } from '$lib/api';
	import { basemapStyleUrl, brightenDarkInset, collapseAttribution } from '$lib/map-basemap';
	import { ensureHillshade } from '$lib/map-hillshade';
	import { isLight, clusterColors } from '$lib/map-util';
	import { hasWebGL } from '$lib/webgl';
	import LeafletInset from './LeafletInset.svelte';
	import { ago, shortKey, fmtCoord, coordText, fmtSnr, snrColor, roleColor, roleLabel, nodeStatus, lastHeard, fmtRadio, fmtAirtime, fmtClockDrift, clockDriftLevel } from '$lib/format';
	import { nodeHashId } from '$lib/hash-ids';
	import PayloadTag from './PayloadTag.svelte';
	import LiveGroupModal from './LiveGroupModal.svelte';
	import { groupLive, type LiveGroup } from '$lib/live.svelte';
	import RoleBadge from './RoleBadge.svelte';
	import ObserverBadge from './ObserverBadge.svelte';
	import FavoriteStar from './FavoriteStar.svelte';
	import Tooltip from './Tooltip.svelte';
	import NodeTelemetryPanel from './NodeTelemetryPanel.svelte';
	import NodeAdmin from './NodeAdmin.svelte';
	import ScrubReadout from './ScrubReadout.svelte';
	import { scrub } from '$lib/scrub';
	import { nodeNotices } from '$lib/node-notices.svelte';

	interface Props {
		pubkey: string;
		/** Full node list, when the parent already has it (for collision counts). */
		nodes?: Node[];
		/** Render a name + role heading (used in the modal; the page has its own). */
		heading?: boolean;
		/** Barebones snapshot: identity, location and key facts only — no QR,
		 * sparkline, relay scores or the observers/packets/history/neighbour lists.
		 * Used by the modal; the full page links from it for depth. */
		compact?: boolean;
		/** Drawn in a side pane (iPad split view): one column at any window width. */
		narrow?: boolean;
	}
	let { pubkey, nodes: nodesProp = undefined, heading = false, compact = false, narrow = false }: Props = $props();

	let node = $state<Node | null>(null);
	let detail = $state<NodeAnalytics | null>(null);
	let rf = $state<RFNeighbors | null>(null);
	// This node's adverts being re-sent with identical bytes (see RepeatTracker).
	let repeating = $state<Repeat[]>([]);
	let nodesList = $state<Node[]>(nodesProp ?? []);
	let loaded = $state(false);
	let quarantined = $state(false);
	let block = $state<BlockEntry | null>(null);

	// On-demand stored history (own adverts + relayed packets) over a chosen range.
	const ranges = [
		{ label: '6h', sec: 21600 },
		{ label: '24h', sec: 86400 },
		{ label: '3d', sec: 259200 }
	];
	let history = $state<NodeHistoryEntry[]>([]);

	// Activity history row → the same packet modal the live feed uses, opened
	// straight on the observation that was clicked (observer + receive time).
	let pkt = $state<LiveGroup | null>(null);
	let pktObs = $state<string | null>(null);
	let pktAt = $state<string | null>(null);
	let pktLoading = $state<string | null>(null); // row key while fetching
	let pktMissing = $state<string | null>(null); // row key whose packet is gone
	async function openHistory(h: NodeHistoryEntry, key: string) {
		pktLoading = key;
		pktMissing = null;
		try {
			const events = await api.packet(h.messageHash);
			const g = groupLive(events)[0];
			if (!g) {
				pktMissing = key;
				return;
			}
			// Match by instant, not string: the two endpoints may format the
			// timestamp differently.
			const t = +new Date(h.receivedAt);
			const ev =
				g.events.find((e) => e.observerId === h.observerId && Math.abs(+new Date(e.receivedAt) - t) < 1) ??
				null;
			pktObs = ev?.observerId ?? null;
			pktAt = ev?.receivedAt ?? null;
			pkt = g;
		} catch {
			pktMissing = key;
		} finally {
			pktLoading = null;
		}
	}
	let histRange = $state(86400);
	let histLoading = $state(false);

	async function loadHistory() {
		histLoading = true;
		try {
			history = await api.nodeHistory(pubkey, histRange, 300);
		} catch {
			history = [];
		} finally {
			histLoading = false;
		}
	}
	function setRange(sec: number) {
		if (sec === histRange) return;
		histRange = sec;
		loadHistory();
	}

	// "Heard by" observers over a selectable range. The fixed analytics snapshot
	// only spans a few hours; since nodes advert roughly every ~30h, that window
	// rarely catches an advert — so this queries on demand over a wider range.
	const obsRanges = [
		{ label: '6h', sec: 21600 },
		{ label: '24h', sec: 86400 },
		{ label: '3d', sec: 259200 },
		{ label: '7d', sec: 604800 }
	];
	let observers = $state<NodeObserverStat[]>([]);
	let obsRange = $state(259200); // 3d — wide enough to span a typical advert cadence
	let obsLoading = $state(false);

	async function loadObservers() {
		obsLoading = true;
		try {
			observers = await api.nodeObservers(pubkey, obsRange);
		} catch {
			observers = [];
		} finally {
			obsLoading = false;
		}
	}
	function setObsRange(sec: number) {
		if (sec === obsRange) return;
		obsRange = sec;
		loadObservers();
	}

	// Weekday×hour activity heatmap (full page only).
	let heatmap = $state<NodeActivity | null>(null);
	let heatI = $state<number | null>(null); // scrubbed cell: day * 24 + hour
	async function loadHeatmap() {
		try {
			heatmap = await api.nodeHeatmap(pubkey, 7);
		} catch {
			heatmap = null;
		}
	}
	const DAY = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
	function cellStyle(count: number, max: number): string {
		if (count === 0) return 'background:var(--color-line);opacity:0.4';
		return `background:var(--color-signal);opacity:${(0.2 + 0.8 * (count / Math.max(1, max))).toFixed(3)}`;
	}

	async function refresh() {
		try {
			const [resp, list] = await Promise.all([
				api.nodeDetail(pubkey),
				nodesProp ? Promise.resolve(nodesProp) : api.nodes()
			]);
			// The detail endpoint reports observerId/lastObserved beside the node, not on it.
			node = resp.node ? { ...resp.node, observerId: resp.observerId, lastObserved: resp.lastObserved } : null;
			detail = resp.detail;
			rf = resp.rfNeighbors ?? null;
			repeating = resp.repeating ?? [];
			quarantined = !!resp.quarantined;
			block = resp.block ?? null;
			nodesList = list;
		} finally {
			loaded = true;
		}
	}
	onMount(() => {
		refresh();
		if (!compact) {
			loadObservers(); // "Heard by" over a wider, selectable range
			loadHistory(); // snapshot view skips the history list + heatmap
			loadHeatmap();
		}
		const t = setInterval(refresh, 15000);
		return () => clearInterval(t);
	});

	const hasLoc = $derived(!!node && node.latitude != null && node.longitude != null);
	// 0, 0 is what a node with no GPS fix reports, so there is nothing to copy.
	const canCopyLoc = $derived(hasLoc && !!(node!.latitude || node!.longitude));
	function copyLocation() {
		if (canCopyLoc) copyText(coordText(node!.latitude!, node!.longitude!), 'Location');
	}
	// Clicking the inset map copies too, except on the map credits in its corner.
	function mapClick(e: MouseEvent) {
		if (!(e.target as Element).closest('.maplibregl-ctrl, .leaflet-control')) copyLocation();
	}

	// Hash ID + collision count. Corruption artifacts are filtered out so the
	// count reflects only genuinely distinct nodes — and if THIS record is itself
	// a corrupted copy of a real node, we surface that instead.
	const hashId = $derived(nodeHashId(nodesList, node, pubkey));

	// Liveness from the most recent of advert, discover reply, relay or observer
	// report (see nodeStatus); "Last heard" shows that same moment.
	const activity = $derived({
		lastSeen: node?.lastSeen,
		lastHeard: node?.lastHeard,
		lastRelayed: detail?.relay.lastRelayed,
		lastObserved: node?.lastObserved
	});
	const heard = $derived(lastHeard(activity));
	const status = $derived(
		nodeStatus(activity)
	);
	const isRelay = $derived(node?.role === 'Repeater' || node?.role === 'RoomServer');

	// Score → label/colour, mirroring CoreScope's classification bands.
	function trafficLabel(s: number) {
		// How busy, not how important: on a flood mesh most well-placed repeaters
		// relay most packets. Importance is the bridge score below.
		if (s >= 0.5) return { label: 'Very busy', color: 'var(--color-signal)' };
		if (s >= 0.2) return { label: 'Busy', color: 'var(--color-signal)' };
		if (s >= 0.05) return { label: 'Some', color: 'var(--color-amber)' };
		if (s > 0) return { label: 'Light', color: 'var(--color-amber)' };
		return { label: 'None heard', color: 'var(--color-fg-faint)' };
	}
	function bridgeLabel(s: number) {
		if (s >= 0.5) return { label: 'Critical bridge', color: 'var(--color-signal)' };
		if (s >= 0.2) return { label: 'Important', color: 'var(--color-signal)' };
		if (s >= 0.05) return { label: 'Some role', color: 'var(--color-amber)' };
		if (s > 0) return { label: 'Marginal', color: 'var(--color-amber)' };
		return { label: 'No bridge role', color: 'var(--color-fg-faint)' };
	}
	const fmtAbs = (iso?: string) => (iso ? new Date(iso).toLocaleString() : '—');

	// Advert cadence (heartbeat) → friendly "every ~N" string.
	function cadence(sec?: number): string {
		if (sec == null) return '—';
		if (sec < 90) return `every ~${Math.round(sec)}s`;
		if (sec < 5400) return `every ~${Math.round(sec / 60)}m`;
		return `every ~${(sec / 3600).toFixed(1)}h`;
	}
	const activityMax = $derived(Math.max(1, ...(detail?.activity ?? [1])));
	const tl = $derived(trafficLabel(detail?.trafficShare ?? 0));
	const bl = $derived(bridgeLabel(detail?.bridge ?? 0));

	// Overview facts. Compact (modal snapshot) shows a key subset; the full page
	// shows everything. `c` is an optional value colour.
	const facts = $derived.by((): { k: string; v: string; c?: string; declared?: boolean }[] => {
		if (!node) return [];
		const lastRelay = {
			k: 'Last relay',
			v: detail?.relay.lastRelayed
				? ago(detail.relay.lastRelayed) + ' ago' + (detail.relay.count1h ? ` · ${detail.relay.count1h}× last hr` : '')
				: 'none in 24h',
			c: detail?.relay.lastRelayed ? 'var(--color-fg)' : 'var(--color-fg-faint)'
		};
		const packets6h = {
			k: 'Packets (6h)',
			v: detail ? `${detail.totalPackets}` + (detail.totalObservations !== detail.totalPackets ? ` (seen ${detail.totalObservations}×)` : '') : '—'
		};
		const avgSnr = { k: 'Avg SNR', v: detail?.avgSnr != null ? detail.avgSnr.toFixed(1) + ' dB' : '—' };
		const location = { k: 'Location', v: fmtCoord(node.latitude, node.longitude) };
		// A far-side node's own radio is blanked server-side (it described a
		// receiver on THIS side of the bridge), and a bridge's far end never had a
		// measurable one at all. Both get the operator-declared config for the far
		// segment, and viaBridgeRadio being set is precisely what says "declared,
		// not measured" — so it drives the marker rather than a second flag.
		// A far-side node can now carry a radio that was genuinely MEASURED over
		// there — a receiver on the far segment heard it, or its relay path
		// proved the segment. That outranks the declared stand-in and must not
		// be described as unknown, so node.radio is consulted before the
		// far-side fallback rather than only after it.
		// On a single-band mesh the API omits a node's own radio and the site
		// shows the mesh's settings once instead, so the row appears only when
		// there is something node-specific to say.
		const radio = node.viaBridgeRadio
			? { k: 'Radio', v: fmtRadio(node.viaBridgeRadio), declared: true }
			: node.radio
				? { k: 'Radio', v: fmtRadio(node.radio) }
				: node.viaBridge
					? { k: 'Radio', v: 'unknown — far side of a bridge' }
					: null;
		const present = <T,>(r: T | null): r is T => r !== null;
		// Clock health from the timestamp the node stamps into its adverts.
		const driftColor = { ok: 'var(--color-fg)', warn: 'var(--color-amber)', bad: 'var(--color-coral)' };
		const clock = detail?.clockUnset
			? { k: 'Clock', v: 'never set', c: 'var(--color-coral)' }
			: detail?.clockDriftSec != null
				? {
						k: 'Clock',
						v: fmtClockDrift(detail.clockDriftSec),
						c: driftColor[clockDriftLevel(detail.clockDriftSec)]
					}
				: { k: 'Clock', v: '—', c: 'var(--color-fg-faint)' };
		const lastHeardRow = { k: 'Last heard', v: heard ? ago(heard) + ' ago' : '—' };
		if (compact) {
			return [
				{ k: 'Status', v: status.label, c: status.color },
				lastHeardRow,
				radio,
				location,
				{ k: 'Last advert', v: ago(node.lastSeen) + ' ago' },
				lastRelay,
				packets6h,
				avgSnr
			].filter(present);
		}
		return [
			{ k: 'Status', v: status.label, c: status.color },
			lastHeardRow,
			radio,
			location,
			{ k: 'Last advert', v: ago(node.lastSeen) + ' ago' },
			lastRelay,
			{ k: 'First seen', v: ago(node.firstSeen) + ' ago' },
			packets6h,
			{ k: 'Packets today', v: detail ? String(detail.packetsToday) : '—' },
			{ k: 'Adverts (all-time)', v: String(node.advertTxCount) },
			{ k: 'Advert cadence', v: cadence(detail?.advertIntervalSec) },
			clock,
			{
				k: 'Unscoped floods',
				v: detail?.unscopedRelayCount ? `${detail.unscopedRelayCount} relayed / 24h` : '—',
				c: detail?.unscopedRelayCount ? 'var(--color-fg)' : 'var(--color-fg-faint)'
			},
			avgSnr,
			{ k: 'Avg hops', v: detail?.avgHops != null ? detail.avgHops.toFixed(1) : '—' }
		].filter(present);
	});

	// Format "freq,bw,sf,cr" → "910.425 MHz · 62.5k · SF7 · CR5".
	let copied = $state(false);
	async function copyKey() {
		await navigator.clipboard.writeText(pubkey);
		copied = true;
		setTimeout(() => (copied = false), 1200);
	}

	// --- Inset map of the node's location ---
	let mapEl = $state<HTMLDivElement>();
	let map: maplibregl.Map | null = null;
	let marker: maplibregl.Marker | null = null;
	// Create the map ONCE. Gate on the memoized `hasLoc` boolean (not `node`,
	// which refresh() reassigns to a fresh object every 15s — tracking it here
	// would tear down and recreate the whole map on every poll, flickering the
	// attribution back open and never letting the marker settle). Coords are
	// read untracked so a node refresh can't retrigger this effect.
	const webglOk = hasWebGL();
	$effect(() => {
		if (!mapEl || !hasLoc || map || !webglOk) return;
		untrack(() => {
			const lng = node!.longitude!;
			const lat = node!.latitude!;
			const light = isLight();
			map = new maplibregl.Map({
				container: mapEl!,
				style: basemapStyleUrl(light),
				center: [lng, lat],
				zoom: 11,
				attributionControl: { compact: true },
				// Locked thumbnail: no scroll-zoom / drag / dbl-click — wheel events
				// pass through so the page scrolls past it instead of the map moving.
				interactive: false
			});
			marker = new maplibregl.Marker({ color: clusterColors().pin }).setLngLat([lng, lat]).addTo(map);
			const m = map;
			// Terrain relief, matching the "Hillshade" default the full maps use — on
			// a locked thumbnail the shading is what makes a ridge-top site read as a
			// ridge-top site. Must be 'idle', NOT 'styledata': styledata fires mid-load
			// with isStyleLoaded()===false, so ensureHillshade bails, and this map never
			// swaps style afterwards so there is no later event to retry on. 'idle' is
			// guaranteed once the style has settled (same reason /map uses it).
			m.once('idle', () => ensureHillshade(m, light));
			// Repaint before the first tiles draw, so the near-black original never shows.
			if (!light) m.once('style.load', () => brightenDarkInset(m));
			m.on('load', () => collapseAttribution(m));
			setTimeout(() => m.resize(), 80);
		});
		return () => {
			map?.remove();
			map = null;
			marker = null;
		};
	});
	// Keep the marker on the node's current location without recreating the map.
	$effect(() => {
		const lat = node?.latitude;
		const lng = node?.longitude;
		if (map && marker && lat != null && lng != null) marker.setLngLat([lng, lat]);
	});

	// --- QR contact code (scanned by the MeshCore app's in-app contact scanner) ---
	// URI per the MeshCore spec: meshcore://contact/add?name=&public_key=&type=
	// public_key is the canonical lowercase 64-hex key (the spec's example is
	// lowercase; some clients parse it strictly), name is URL-encoded, type is
	// 1=Companion 2=Repeater 3=RoomServer 4=Sensor. errorCorrectionLevel 'L'
	// keeps the module count (and density) lowest so the on-screen code stays
	// easy to scan even for nodes with long / emoji names.
	// The same URI is also offered as a link, which opens the app directly on a
	// phone that has it, and copied for pasting into a message.
	let qrSvg = $state('');
	let contactUri = $state('');
	$effect(() => {
		if (!node) return;
		const typeMap: Record<string, number> = { ChatNode: 1, Repeater: 2, RoomServer: 3, Sensor: 4 };
		const t = typeMap[node.role] ?? 2;
		const url = `meshcore://contact/add?name=${encodeURIComponent(node.name || 'Unknown')}&public_key=${node.publicKey.toLowerCase()}&type=${t}`;
		contactUri = url;
		QRCode.toString(url, { type: 'svg', margin: 1, errorCorrectionLevel: 'L' })
			.then((s) => (qrSvg = s))
			.catch(() => (qrSvg = ''));
	});
</script>

{#if !loaded}
	<div class="panel text-fg-faint px-5 py-12 text-center text-sm">Loading…</div>
{:else if quarantined}
	<div class="panel rise border-coral/40 overflow-hidden">
		<div class="bg-coral/10 border-coral/30 flex items-center gap-2.5 border-b px-5 py-3.5">
			<svg viewBox="0 0 24 24" class="text-coral h-5 w-5 shrink-0" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
				<path d="M12 9v4M12 17h.01M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z" />
			</svg>
			<h2 data-caps class="font-display text-coral text-sm font-700 tracking-wide uppercase">Quarantined node</h2>
		</div>
		<div class="px-5 py-6">
			<p class="text-fg text-sm leading-relaxed">
				This node is currently <span class="text-coral font-600">quarantined</span> — it's suspected
				of acting as an <span class="font-600">RF bridge</span> or
				<span class="font-600">MQTT injector</span>, feeding traffic from another mesh into this network.
				Its data has been hidden from the maps, node list, and live feed pending review.
			</p>

			<div class="border-line/50 mt-5 grid gap-x-6 gap-y-2 border-t pt-4 text-sm sm:grid-cols-2">
				<div class="flex items-center justify-between gap-3">
					<span class="label normal-case">Identity</span>
					<span class="font-mono text-fg-dim text-xs">{block?.name || shortKey(pubkey, 8, 4)}</span>
				</div>
				<div class="flex items-center justify-between gap-3">
					<span class="label normal-case">Classified as</span>
					<span class="font-mono text-coral text-xs">{block?.kind === 'bridge' ? 'RF bridge' : 'injected node'}</span>
				</div>
				<div class="flex items-center justify-between gap-3">
					<span class="label normal-case">Reason</span>
					<span class="font-mono text-fg-dim text-xs">{block?.reason || '—'}</span>
				</div>
				<div class="flex items-center justify-between gap-3">
					<span class="label normal-case">Since</span>
					<span class="font-mono text-fg-dim text-xs">{block?.createdAt ? ago(block.createdAt) + ' ago' : '—'}</span>
				</div>
				<div class="flex items-center justify-between gap-3 sm:col-span-2">
					<span class="label normal-case shrink-0">Public key</span>
					<span class="font-mono text-fg-faint min-w-0 truncate text-[0.7rem]">{pubkey}</span>
				</div>
			</div>

			<p class="text-fg-faint mt-5 text-xs leading-relaxed">
				If this is a legitimate node on your mesh, an administrator can release it from the
				<a href="/admin" class="text-signal hover:underline">Admin panel</a> — releasing restores it
				everywhere; the detection list also offers <span class="text-fg-dim">Dismiss</span> to mark a
				node as known-good without quarantining it.
			</p>
		</div>
	</div>
{:else if !node}
	<div class="panel text-fg-faint px-5 py-12 text-center text-sm">
		Node not found. It may not have advertised yet.
	</div>
{:else}
	{#if heading}
		<div class="mb-5 flex flex-wrap items-center gap-3">
			<FavoriteStar {pubkey} />
			<h2
				class="font-display text-2xl font-700 tracking-tight {node.viaBridge ? 'text-violet' : 'text-fg'}"
			>
				{node.name || shortKey(pubkey, 8, 4)}
			</h2>
			<RoleBadge role={node.role} />
			{#if node.observerId}<ObserverBadge id={node.observerId} variant="link" />{/if}
			<span class="label rounded-full border px-2 py-0.5" style="color:{status.color};border-color:{status.color}55">{status.label}</span>
		</div>
	{/if}

	<!-- Public key strip -->
	<div class="mb-5 flex items-center gap-2">
		<button onclick={copyKey} class="panel panel-hover flex min-w-0 flex-1 items-center gap-3 px-5 py-3 text-left">
			<span class="label shrink-0">Pubkey</span>
			<span class="font-mono text-fg min-w-0 truncate text-[0.72rem] tracking-tight">{pubkey}</span>
			<span class="label ml-auto shrink-0 {copied ? '!text-signal' : ''}">{copied ? 'COPIED' : 'COPY'}</span>
		</button>
	</div>

	<!-- Off-segment callout. This is the ONE place that says the far-side radio is
	     DECLARED rather than measured: the Radio row below states the figure plainly
	     (that reads better), so the caveat needs a home of its own or it is lost.

	     ⚠ Unless confidence is 'observed'. Then a receiver DOES sit on that
	     frequency and hears this node directly, and every "we can't hear it / no
	     way to check" sentence below would be false. Same callout, opposite
	     claim — keep the two branches honest. -->
	<!-- Repeating advert. Plain language for the owner: what it is, the likely
	     cause, what to check. Repeaters drop the copies as duplicates, so this
	     page is often the only place it shows. -->
	{#each repeating as r (r.hash)}
		<div class="border-coral/40 bg-coral/5 mb-5 rounded-[var(--radius)] border px-5 py-3.5">
			<div class="text-coral flex flex-wrap items-center gap-2 text-sm font-600">
				<span class="bg-coral inline-block h-2 w-2 rounded-full"></span>
				{r.active ? 'Sending the same advert over and over' : 'Was sending the same advert over and over'}
				<span class="label !text-coral/70 normal-case tnum"
					>{r.transmissions.toLocaleString()} times in {ago(r.firstSeen)}{r.kind === 'rapid'
						? `, up to ${r.maxPerHour} an hour`
						: ''} · {r.active ? 'still going' : `stopped ${ago(r.lastSeen)}`}</span
				>
			</div>
			<div class="text-fg-dim mt-1.5 text-xs">
				{#if r.clockUnset}
					Every copy is identical and carries the time the node's clock shows when it has just started up,
					before it learns the real time. That usually means the node keeps restarting, often from a weak
					battery, a failing solar supply or a brown-out under transmit load. Worth checking the power.
				{:else}
					Every copy is byte-for-byte identical. Repeaters drop them as duplicates, so they don't spread,
					but each one still uses airtime near the node.
				{/if}
				First heard {ago(r.firstSeen)} ago, by {r.observers.length} receiver{r.observers.length === 1 ? '' : 's'}.
			</div>
			{#if nodeNotices.isHidden(pubkey)}
				<div class="text-fg-faint mt-1.5 text-xs">
					You've hidden this node's marker on your maps.
					<button type="button" onclick={() => nodeNotices.setHidden(pubkey, false)} class="text-signal hover:underline">Show it again</button>
				</div>
			{/if}
		</div>
	{/each}

	{#if node.viaBridge}
		<div class="border-violet/40 bg-violet/5 mb-5 rounded-[var(--radius)] border px-5 py-3.5">
			<div class="text-violet flex items-center gap-2 text-sm font-600">
				<span class="bg-violet inline-block h-2 w-2 rounded-full"></span>
				{node.viaBridgeRadio
					? `On ${fmtRadio(node.viaBridgeRadio)}`
					: 'On a different radio preset'}
				{#if node.viaBridgeConfidence === 'probable'}
					<span class="label !text-violet/70 normal-case">probable</span>
				{:else if node.viaBridgeConfidence === 'observed'}
					<span class="label !text-violet/70 normal-case">confirmed by a receiver there</span>
				{/if}
			</div>
			<!-- Plain language on purpose. Whoever lands here wants to know why this node
			     looks different, not how the detection works: no "segment", no byte
			     widths, no "declared". The mechanism is still in the code comments and
			     the changelog for anyone who goes looking. -->
			<div class="text-fg-dim mt-1.5 text-xs">
				{#if node.viaBridgeConfidence === 'observed'}
					This node runs on a different radio preset from most of the network. We have a
					receiver on that preset and it hears this node directly, so this isn't a
					guess. Its traffic reaches the rest of the network through the
					<span class="text-fg">{node.viaBridgeName || 'bridge'}</span> link, which passes
					traffic between the two presets.
				{:else}
					This node runs on a different radio preset, so none of our receivers can hear
					it directly. Everything we know about it arrives through the
					<span class="text-fg">{node.viaBridgeName || 'bridge'}</span> link, which passes traffic
					between the two presets.
					{#if node.viaBridgeRadio}
						The preset shown was typed in when that link was set up — there's no way to
						check it from this side.
					{:else}
						Nobody has recorded which preset that side uses yet.
					{/if}
					{#if node.viaBridgeConfidence === 'probable'}
						It's also a good guess rather than a certainty: the traces this node leaves behind
						are short, so they could belong to another node.
					{/if}
				{/if}
			</div>
		</div>
	{/if}

	<!-- Node Admin: claim, private location, notes — each in its own modal -->
	<div class="mb-5">
		<NodeAdmin
			{pubkey}
			seedLat={node?.latitude}
			seedLon={node?.longitude}
			nodeName={node?.name ?? ''}
			retired={!!node?.retiredAt}
			hashSize={node?.hashSize ?? 0}
			hashSizeSource={node?.hashSizeSource ?? 'auto'}
		/>
	</div>

	<div class="grid grid-cols-1 gap-5 {compact || narrow ? '' : 'lg:grid-cols-3'}">
		<!-- LEFT: hash, map, QR, overview, scores -->
		<div class="min-w-0 space-y-4">
			<!-- Hash ID -->
			<div class="panel px-5 py-4">
				<div class="label mb-3 flex items-center justify-between">
					Hash ID
					{#if hashId}
						<span class="flex items-center gap-1.5 normal-case">
							<span class="font-mono text-fg-faint">{hashId.bytes}-byte</span>
							{#if node?.hashSizeSource === 'manual'}
								<Tooltip expert={EX.hashManual} text="The owner set this hash-ID length manually. It overrides auto-detection until the detected value agrees, then reverts to auto.">
									<span class="text-signal bg-signal/10 rounded-[var(--radius)] px-1.5 py-0.5 text-[0.62rem] font-600">Owner-set</span>
								</Tooltip>
							{:else}
								<Tooltip expert={EX.hashConsensus} text="Learned from a majority vote of this node's flood adverts over the last 7 days.">
									<span class="text-fg-faint bg-panel-2/60 rounded-[var(--radius)] px-1.5 py-0.5 text-[0.62rem]">Auto-detected</span>
								</Tooltip>
							{/if}
						</span>
					{/if}
				</div>
				{#if hashId}
					<div class="flex items-baseline gap-3">
						<span class="font-mono text-signal glow-signal text-2xl font-700 tracking-[0.15em]">{hashId.hex}</span>
						{#if hashId.artifactOf}
							<span class="font-mono text-coral bg-coral/10 rounded-[var(--radius)] px-1.5 py-0.5 text-[0.62rem]">corrupted copy</span>
						{:else if hashId.shared === 0}
							<!-- Scoped on purpose: uniqueness is only claimed at THIS node's width.
							     A sender emitting a narrower path exposes it at that narrower width,
							     where it may well collide — 96 of 197 routing nodes are unique at
							     their own width and ambiguous in a 1-byte path. -->
							<Tooltip expert={EX.hashUnique}
								text="Unique at {hashId.bytes} byte{hashId.bytes > 1 ? 's' : ''} — no other routing node shares this prefix. A sender using a narrower path exposes this node at that width instead, where it may not be unique."
							>
								<span class="font-mono text-signal bg-signal/10 rounded-[var(--radius)] px-1.5 py-0.5 text-[0.62rem]">unique at {hashId.bytes} byte{hashId.bytes > 1 ? 's' : ''}</span>
							</Tooltip>
						{:else}
							<Tooltip expert={EX.hashShared}
								text="{hashId.shared} other routing node{hashId.shared > 1 ? 's' : ''} share this hash ID at {hashId.bytes} byte{hashId.bytes > 1 ? 's' : ''} — whatever width their own adverts use. Open the Identity page to compare them."
							>
								<a
									href="/identity?len={hashId.bytes}&id={hashId.hex}"
									class="font-mono text-amber bg-amber/10 hover:bg-amber/20 rounded-[var(--radius)] px-1.5 py-0.5 text-[0.62rem] tnum underline-offset-2 transition-colors hover:underline"
									>+{hashId.shared} collision{hashId.shared > 1 ? 's' : ''}</a
								>
							</Tooltip>
						{/if}
					</div>
					{#if hashId.artifactOf}
						<div class="text-coral/90 mt-2 text-xs leading-relaxed">
							⚠ Likely a packet-corruption artifact of
							<span class="text-signal">{hashId.artifactOf.name || 'a real node'}</span> — {hashId.reason}.
							This isn't a real node; consider scrubbing it.
						</div>
					{/if}
				{:else}
					<div class="text-fg-faint text-sm">Unknown — not seen advertising yet.</div>
				{/if}
			</div>

			{#if hasLoc}
				{#snippet inset()}
					<!-- Mouse/touch shortcut only: the coordinates in the Location row are the keyboard route. -->
					<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
					<div class="border-line h-44 w-full relative overflow-hidden rounded-[var(--radius)] border {canCopyLoc ? 'cursor-pointer' : ''}" onclick={mapClick}>
						{#if webglOk}
							<div bind:this={mapEl} class="h-full w-full"></div>
						{:else}
							<LeafletInset lat={node!.latitude!} lon={node!.longitude!} />
						{/if}
						{#if canCopyLoc}
							<!-- MapLibre: under the credits (z 2), which cover it when opened. Leaflet: above its panes, and raised clear of the credits strip. -->
							<span class="bg-ink-2/80 text-fg-dim pointer-events-none absolute left-2 rounded px-1.5 py-0.5 text-[0.62rem] {webglOk ? 'bottom-2 z-[1]' : 'bottom-9 z-[1000]'}">Click to copy lat/long</span>
						{/if}
					</div>
				{/snippet}
				{#if canCopyLoc}
					<Tooltip text="Click to copy lat/long" class="!flex w-full">{@render inset()}</Tooltip>
				{:else}
					{@render inset()}
				{/if}
			{/if}

			{#if qrSvg && !compact}
				<div class="panel flex flex-col items-center gap-2 px-5 py-4">
					<div class="label self-start">MeshCore Contact</div>
					<div class="qr w-44 rounded-[var(--radius)] bg-white p-2.5">{@html qrSvg}</div>
					<div class="text-fg-faint text-center text-[0.62rem]">Scan from the MeshCore app: Contacts → + → Scan QR</div>
					<div class="flex items-center gap-3 text-xs">
						<a href={contactUri} class="text-signal font-600 hover:underline">Open in MeshCore</a>
						<button type="button" onclick={() => copyText(contactUri, 'Contact link')} class="text-fg-faint hover:text-fg">Copy link</button>
					</div>
				</div>
			{/if}

			<!-- Overview -->
			<div class="panel divide-line/40 divide-y">
				{#each facts as f (f.k)}
					<div class="flex items-center justify-between gap-3 px-5 py-2.5">
						<span class="label normal-case shrink-0">{f.k}</span>
						<span class="flex min-w-0 items-center justify-end gap-1.5">
							{#if f.declared}
								<!-- Nothing on this side can hear the far segment, so this value
								     was typed in rather than measured. Saying so next to the
								     number keeps the row from reading like a reading. -->
								<Tooltip expert={EX.farSideDeclared}
									text="Declared by the operator for the far side of the bridge — no receiver on this side can measure it."
									><span class="label !text-violet/70 normal-case">declared</span></Tooltip
								>
							{/if}
							{#if f.k === 'Location' && canCopyLoc}
								<Tooltip text="Click to copy lat/long">
									<button
										type="button"
										onclick={copyLocation}
										aria-label="Copy latitude and longitude, {f.v}"
										class="label !text-fg hover:!text-signal cursor-pointer normal-case tnum text-right">{f.v}</button
									>
								</Tooltip>
							{:else}
								<span
									class="label normal-case tnum text-right"
									style="color:{f.c ?? 'var(--color-fg)'}{f.k === 'Radio' ? ';letter-spacing:0' : ''}"
									>{f.v}</span
								>
							{/if}
						</span>
					</div>
				{/each}
			</div>

			<!-- Advert activity sparkline (per-hour over the window) -->
			{#if detail?.activity?.length && !compact}
				<div class="panel px-5 py-4">
					<div class="label mb-3 flex items-center justify-between">
						<span>Advert Activity</span>
						<span class="font-mono text-fg-faint normal-case">last {detail.windowHours}h</span>
					</div>
					<div class="flex h-12 items-end gap-1">
						{#each detail.activity as count, i (i)}
							<Tooltip expert={EX.activityBar}
								text="{count} advert{count === 1 ? '' : 's'} · {detail.windowHours - 1 - i === 0 ? 'this hour' : `${detail.windowHours - 1 - i}h ago`}"
								class="h-full min-w-0 flex-1 items-end"
							>
								<div
									class="bg-signal/80 hover:bg-signal w-full rounded-sm transition-all"
									style="height:{count === 0 ? 2 : Math.max(8, (count / activityMax) * 100)}%;{count === 0 ? 'opacity:0.25' : ''}"
								></div>
							</Tooltip>
						{/each}
					</div>
					<div class="text-fg-faint mt-1.5 flex justify-between text-[0.58rem]">
						<span>-{detail.windowHours}h</span><span>now</span>
					</div>
				</div>
			{/if}

			<!-- Relay role + scores (repeaters / room servers) -->
			{#if isRelay && detail && !compact}
				<div class="panel px-5 py-4">
					<div class="label mb-3">Relay Activity</div>
					<div class="divide-line/40 divide-y text-sm">
						<div class="flex items-center justify-between py-2">
							<span class="label normal-case">Last relayed</span>
							<span class="font-mono text-xs tnum" style="color:{detail.relay.active ? 'var(--color-signal)' : 'var(--color-fg-dim)'}">
								{detail.relay.lastRelayed ? ago(detail.relay.lastRelayed) + ' ago' : 'never'}
							</span>
						</div>
						<div class="flex items-center justify-between py-2">
							<span class="label normal-case">Relays 1h / 24h</span>
							<span class="font-mono text-fg text-xs tnum">{detail.relay.count1h} / {detail.relay.count24h}</span>
						</div>
							<div class="py-2">
							<div class="mb-1 flex items-center justify-between">
								<Tooltip expert={EX.trafficShare} text="Share of all relayed channel time (last 24 h) on packets this node relayed, from every observer's copy: a node is counted if any observer heard the packet come through it. Weighted by time-on-air, so a long packet counts for more than a short ack. Well-placed repeaters on a flood mesh relay most packets, so this says how busy a node is; how important it is to the mesh's shape is the bridge score below. Shares add up to well over 100% because each packet passes several repeaters."><span class="label normal-case">Traffic share</span></Tooltip>
								<span class="font-mono text-xs" style="color:{tl.color}">{(detail.trafficShare * 100).toFixed(1)}% · {tl.label}</span>
							</div>
							<div class="bg-panel-2 h-1.5 w-full overflow-hidden rounded-full">
								<div class="h-full rounded-full" style="width:{Math.max(2, detail.trafficShare * 100)}%;background:{tl.color}"></div>
							</div>
							{#if detail.relayAirtimeMs > 0}
								<div class="text-fg-faint mt-1 text-right font-mono text-[0.62rem] tnum">{fmtAirtime(detail.relayAirtimeMs)} on air</div>
							{/if}
						</div>
							<div class="py-2">
							<div class="mb-1 flex items-center justify-between">
								<Tooltip expert={EX.bridgeScore} text="How often this node sits on the shortest route between other nodes (betweenness centrality), relative to the most central node (100%). Built from every observer's copy over the last 24 h, counting only links heard on 3 or more packets."><span class="label normal-case">Bridge score</span></Tooltip>
								<span class="font-mono text-xs" style="color:{bl.color}">{(detail.bridge * 100).toFixed(1)}% · {bl.label}</span>
							</div>
							<div class="bg-panel-2 h-1.5 w-full overflow-hidden rounded-full">
								<div class="h-full rounded-full" style="width:{Math.max(2, detail.bridge * 100)}%;background:{bl.color}"></div>
							</div>
						</div>
					</div>
				</div>
			{/if}

			{#if compact}
				<a href="/nodes/{pubkey}" class="panel panel-hover block px-5 py-3 text-center">
					<span class="label">Heard by {detail?.observers.length ?? 0} · {detail?.neighbors.length ?? 0} neighbour{(detail?.neighbors.length ?? 0) === 1 ? '' : 's'}</span>
					<span class="text-signal mt-1 block text-sm">Open full detail ↗</span>
				</a>
			{/if}
		</div>

		{#if !compact}
		<!-- RIGHT: observers, recent packets, neighbors -->
		<div class="@container min-w-0 space-y-4 {narrow ? '' : 'lg:col-span-2'}">
			<NodeTelemetryPanel {pubkey} />

			<!-- Activity heatmap (weekday × hour) -->
			<section class="panel">
				<div class="border-line/70 flex items-center gap-2.5 border-b px-5 py-3">
					<h3 data-caps class="font-display text-fg text-sm font-700 tracking-wide uppercase">Activity heatmap</h3>
					<span class="label ml-auto normal-case">last 7d · UTC{heatmap ? ` · ${heatmap.total} pkt` : ''}</span>
				</div>
				{#if !heatmap || heatmap.total === 0}
					<div class="text-fg-faint px-5 py-8 text-center text-sm">No activity in the last 7 days.</div>
				{:else}
					<div class="px-5 py-4">
						<div class="relative flex flex-col gap-[3px]" use:scrub={{ axis: 'xy', onpick: (i) => (heatI = i) }}>
							{#if heatI != null}
								{@const d = Math.floor(heatI / 24)}
								{@const h = heatI % 24}
								{@const n = heatmap.grid[d]?.[h] ?? 0}
								<ScrubReadout at={((h + 0.5) / 24) * 100}><b>{n} packet{n === 1 ? '' : 's'}</b><span class="text-fg-faint"> · {DAY[d]} {h.toString().padStart(2, '0')}:00 UTC</span></ScrubReadout>
							{/if}
							{#each heatmap.grid as row, d (d)}
								<div class="flex items-center gap-2">
									<span class="font-mono text-fg-faint w-7 shrink-0 text-[0.58rem]">{DAY[d]}</span>
									<div class="grid flex-1 gap-[2px]" style="grid-template-columns:repeat(24,1fr)">
										{#each row as count, h (h)}
											<div
												data-scrub-i={d * 24 + h}
												class="h-[13px] w-full rounded-[1px] {heatI === d * 24 + h ? 'ring-fg ring-2' : ''}"
												style={cellStyle(count, heatmap.max)}
											></div>
										{/each}
									</div>
								</div>
							{/each}
							<div class="text-fg-faint mt-0.5 flex gap-2 pl-9 font-mono text-[0.55rem]">
								<div class="grid flex-1" style="grid-template-columns:repeat(24,1fr)">
									{#each Array(24) as _, h (h)}
										<span class="text-center">{h % 6 === 0 ? h : ''}</span>
									{/each}
								</div>
							</div>
						</div>
					</div>
				{/if}
			</section>

			<!-- Heard By (observers that received this node's adverts or direct discover replies, over a
			     selectable range — adverts are ~30h apart, so 6h often shows none) -->
			<section class="panel">
				<div class="border-line/70 flex flex-wrap items-center gap-2.5 border-b px-5 py-3">
					<h3 data-caps class="font-display text-fg text-sm font-700 tracking-wide uppercase">Heard by</h3>
					<span class="label tnum">{observers.length} observer{observers.length === 1 ? '' : 's'}</span>
					<div class="ml-auto flex items-center gap-1">
						{#each obsRanges as r (r.sec)}
							<button
								onclick={() => setObsRange(r.sec)}
								class="label rounded-[var(--radius)] border px-2 py-0.5 transition-colors {obsRange === r.sec ? 'border-signal text-signal' : 'border-line text-fg-faint hover:text-fg'}"
								>{r.label}</button
							>
						{/each}
					</div>
				</div>
				{#if obsLoading && observers.length === 0}
					<div class="text-fg-faint px-5 py-8 text-center text-sm">Loading…</div>
				{:else if observers.length === 0}
					<div class="text-fg-faint px-5 py-8 text-center text-sm">Not heard in this range.</div>
				{:else}
					<div class="divide-line/40 divide-y">
						{#each observers as o (o.id)}
							<div class="flex items-center gap-3 px-5 py-2 text-sm @max-[22rem]:gap-1.5 @max-[22rem]:px-3">
								<span class="text-fg min-w-0 flex-1 truncate text-xs">{o.name ?? o.id}</span>
								{#if o.region}<span class="label !text-[0.58rem]">{o.region}</span>{/if}
								<span class="font-mono text-fg-faint w-32 shrink-0 whitespace-nowrap text-right text-xs tnum @max-[22rem]:w-auto">
									{#if o.discover}
										{@const adv = o.count - o.discover}
										<Tooltip expert={EX.directHeard} text="{adv} advert{adv === 1 ? '' : 's'} + {o.discover} node-discover repl{o.discover === 1 ? 'y' : 'ies'} heard directly">
											<span>{adv} adv · <span class="text-lime">{o.discover} disc</span></span>
										</Tooltip>
									{:else}
										{o.count} advert{o.count === 1 ? '' : 's'}
									{/if}
								</span>
								<span class="font-mono w-14 text-right text-xs tnum" style="color:{snrColor(o.avgSnr)}">{o.avgSnr != null ? o.avgSnr.toFixed(1) + ' dB' : '—'}</span>
								<span class="font-mono text-fg-faint w-16 text-right text-xs tnum">{o.avgRssi != null ? o.avgRssi.toFixed(0) + ' dBm' : '—'}</span>
							</div>
						{/each}
					</div>
				{/if}
			</section>

			<!-- Activity history (stored observations, on demand) -->
			<section class="panel">
				<div class="border-line/70 flex flex-wrap items-center gap-2.5 border-b px-5 py-3">
					<h3 data-caps class="font-display text-fg text-sm font-700 tracking-wide uppercase">Activity history</h3>
					<div class="ml-auto flex items-center gap-1">
						{#each ranges as r (r.sec)}
							<button
								onclick={() => setRange(r.sec)}
								class="label rounded-[var(--radius)] border px-2 py-0.5 transition-colors {histRange === r.sec ? 'border-signal text-signal' : 'border-line text-fg-faint hover:text-fg'}"
								>{r.label}</button
							>
						{/each}
					</div>
				</div>
				{#if histLoading && history.length === 0}
					<div class="text-fg-faint px-5 py-8 text-center text-sm">Loading…</div>
				{:else if history.length === 0}
					<div class="text-fg-faint px-5 py-8 text-center text-sm">No observations in this range.</div>
				{:else}
					<div class="divide-line/40 max-h-96 divide-y overflow-y-auto">
						{#each history as h (h.messageHash + h.receivedAt + h.kind + h.hopIndex)}
							{@const rk = h.messageHash + h.receivedAt + h.kind + h.hopIndex}
							<button
								type="button"
								onclick={() => openHistory(h, rk)}
								title="Open packet details"
								class="panel-hover flex w-full cursor-pointer flex-wrap items-center gap-3 px-5 py-2 text-left text-sm @max-[22rem]:gap-x-1.5 @max-[22rem]:gap-y-1 @max-[22rem]:px-3 {pktLoading === rk ? 'opacity-60' : ''}"
							>
								<Tooltip text={fmtAbs(h.receivedAt)} class="w-10 shrink-0"><span class="font-mono text-fg-faint text-xs tnum">{ago(h.receivedAt)}</span></Tooltip>
								<span class="label shrink-0 rounded px-1.5 py-0.5 text-[0.56rem] {h.kind === 'advert' ? 'text-signal bg-signal/10' : 'text-sky bg-sky/10'}">{h.kind === 'advert' ? 'SENT' : 'RELAY'}</span>
								<PayloadTag type={h.payloadType} />
								<span class="font-mono text-fg-dim min-w-0 flex-1 truncate text-xs @max-[22rem]:order-last @max-[22rem]:basis-full">via {h.observerName ?? h.observerId ?? '—'}</span>
								{#if h.kind === 'relay'}<Tooltip expert={EX.pathPosition} text="this node's position in the packet's path" class="shrink-0"><span class="font-mono text-fg-dim text-xs tnum">hop {h.hopIndex + 1}/{h.pathHops}</span></Tooltip>{/if}
								<span class="font-mono w-14 shrink-0 text-right text-xs tnum" style="color:{snrColor(h.snr)}">{fmtSnr(h.snr)} dB</span>
								{#if pktMissing === rk}<span class="text-fg-faint shrink-0 text-[0.6rem]">no longer stored</span>{:else}<span class="text-fg-faint shrink-0 text-xs" aria-hidden="true">›</span>{/if}
							</button>
						{/each}
					</div>
					<div class="text-fg-faint border-line/50 border-t px-5 py-2 text-center text-[0.62rem]">
						{history.length} observation{history.length === 1 ? '' : 's'} · adverts sent + packets relayed{history.length >= 300 ? ' (capped)' : ''}
					</div>
				{/if}
			</section>

			<!-- RF neighbours: zero-hop tables repeaters publish over MQTT (measured, not inferred) -->
			{#if rf}
				<section class="panel">
					<div class="border-line/70 flex items-center gap-2.5 border-b px-5 py-3">
						<h3 data-caps class="font-display text-fg text-sm font-700 tracking-wide uppercase">RF neighbours</h3>
						<Tooltip expert={EX.rfNeighbours} text="Nodes heard directly over the air, from the neighbour table a repeater publishes over MQTT (openHop and some firmware builds). Measured links — unlike Neighbors below, which are inferred from packet paths. SNR is how well the reporting repeater hears the other node.">
							<span class="text-fg-faint cursor-help text-xs">ⓘ</span>
						</Tooltip>
						<span class="label ml-auto tnum">{rf.reported.length + rf.heardBy.length}</span>
					</div>
					{#if rf.reportedAt}
						<div class="text-fg-faint px-5 pt-2.5 pb-1 text-[0.62rem] tracking-wide">
							HEARD BY THIS NODE · table {ago(rf.reportedAt)} ago{rf.selfScopes ? ` · scopes ${rf.selfScopes}` : ''}
						</div>
						{#if rf.reported.length === 0}
							<div class="text-fg-faint px-5 py-3 text-sm">Its last table listed no neighbours.</div>
						{:else}
							<div class="divide-line/40 divide-y">
								{#each rf.reported as nb (nb.publicKey)}
									<a href="/nodes/{nb.publicKey}" class="panel-hover flex items-center gap-3 px-5 py-2 text-sm" title={nb.scopes ? `scopes: ${nb.scopes}` : nb.status === 'timeout' ? 'did not answer the scope query' : ''}>
										<span class="h-2 w-2 shrink-0 rounded-full" style="background:{roleColor(nb.role ?? '')}"></span>
										<span class="text-fg min-w-0 flex-1 truncate">{nb.name || shortKey(nb.publicKey)}</span>
										<span class="text-fg-faint font-mono text-xs tnum">{ago(nb.heardAt)}</span>
										<span class="font-mono w-16 shrink-0 whitespace-nowrap text-right text-xs tnum" style="color:{snrColor(nb.snr)}">{fmtSnr(nb.snr)} dB</span>
									</a>
								{/each}
							</div>
						{/if}
					{/if}
					{#if rf.heardBy.length}
						<div class="text-fg-faint px-5 pt-2.5 pb-1 text-[0.62rem] tracking-wide">HEARS THIS NODE DIRECTLY</div>
						<div class="divide-line/40 divide-y">
							{#each rf.heardBy as nb (nb.publicKey)}
								<a href="/nodes/{nb.publicKey}" class="panel-hover flex items-center gap-3 px-5 py-2 text-sm">
									<span class="h-2 w-2 shrink-0 rounded-full" style="background:{roleColor(nb.role ?? '')}"></span>
									<span class="text-fg min-w-0 flex-1 truncate">{nb.name || shortKey(nb.publicKey)}</span>
									<span class="text-fg-faint font-mono text-xs tnum">{ago(nb.heardAt)}</span>
									<span class="font-mono w-16 shrink-0 whitespace-nowrap text-right text-xs tnum" style="color:{snrColor(nb.snr)}">{fmtSnr(nb.snr)} dB</span>
								</a>
							{/each}
						</div>
					{/if}
				</section>
			{/if}

			<!-- Neighbors -->
			<section class="panel">
				<div class="border-line/70 flex items-center gap-2.5 border-b px-5 py-3">
					<h3 data-caps class="font-display text-fg text-sm font-700 tracking-wide uppercase">Path neighbours</h3>
					<span class="label ml-auto tnum">{detail?.neighbors.length ?? 0}</span>
				</div>
				{#if !detail || detail.neighbors.length === 0}
					<div class="text-fg-faint px-5 py-8 text-center text-sm">No path-adjacent nodes observed in the window.</div>
				{:else}
					<div class="divide-line/40 divide-y">
						{#each detail.neighbors as nb (nb.publicKey)}
							<a href="/nodes/{nb.publicKey}" class="panel-hover flex items-center gap-3 px-5 py-2 text-sm">
								<span class="h-2 w-2 shrink-0 rounded-full" style="background:{roleColor(nb.role)}"></span>
								<span class="text-fg min-w-0 flex-1 truncate">{nb.name}</span>
								<span class="label !text-[0.58rem]">{roleLabel(nb.role)}</span>
								<span class="font-mono text-fg-faint text-xs tnum">×{nb.count}</span>
							</a>
						{/each}
					</div>
				{/if}
			</section>
		</div>
		{/if}
	</div>
{/if}

<LiveGroupModal
	group={pkt}
	initialObs={pktObs}
	initialAt={pktAt}
	onclose={() => {
		pkt = null;
		pktObs = null;
		pktAt = null;
	}}
/>

<style>
	.qr :global(svg) {
		display: block;
		width: 100%;
		height: auto;
	}
</style>
