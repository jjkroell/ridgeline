<script lang="ts">
	import Skeleton from '$lib/components/Skeleton.svelte';
	import Seo from '$lib/components/Seo.svelte';
	import { nodeSeo } from '$lib/node-seo';
	import { onMount, untrack } from 'svelte';
	import { page } from '$app/state';
	import maplibregl from 'maplibre-gl';
	import 'maplibre-gl/dist/maplibre-gl.css';
	import QRCode from 'qrcode';
	import { copyText } from '$lib/mobile/context-menu.svelte';
	import { api, type Node, type NodeAnalytics, type NodeObserverStat, type BlockEntry, type RFNeighbors, type NodeHistoryEntry, type Repeat } from '$lib/api';
	import { ago, shortKey, fmtNum, fmtSnr, snrColor, roleColor, roleLabel, nodeStatus, lastHeard, fmtRadio, fmtCoord, coordText, fmtAirtime, fmtClockDrift, clockDriftLevel } from '$lib/format';
	import { nodeHashId } from '$lib/hash-ids';
	import { favorites } from '$lib/favorites.svelte';
	import { basemapStyleUrl, brightenDarkInset, collapseAttribution } from '$lib/map-basemap';
	import { ensureHillshade } from '$lib/map-hillshade';
	import { theme } from '$lib/theme.svelte';
	import { hasWebGL } from '$lib/webgl';
	import LeafletInset from '$lib/components/LeafletInset.svelte';
	import NodeAdmin from '$lib/components/NodeAdmin.svelte';
	import { nodeNotices } from '$lib/node-notices.svelte';
	import ObserverBadge from '$lib/components/ObserverBadge.svelte';
	import PayloadTag from '$lib/components/PayloadTag.svelte';
	import LiveGroupModal from '$lib/components/LiveGroupModal.svelte';
	import { groupLive, type LiveGroup } from '$lib/live.svelte';
	import NodeTelemetryPanel from '$lib/components/NodeTelemetryPanel.svelte';

	const pubkey = $derived((page.params.pubkey ?? '').toUpperCase());

	let node = $state<Node | null>(null);
	let detail = $state<NodeAnalytics | null>(null);
	let nodesList = $state<Node[]>([]);
	let quarantined = $state(false);
	let block = $state<BlockEntry | null>(null);
	let rf = $state<RFNeighbors | null>(null);
	let repeating = $state<Repeat[]>([]);
	let loaded = $state(false);
	let qrSvg = $state('');
	let contactUri = $state('');
	let copied = $state(false);

	async function refresh() {
		try {
			const [resp, list] = await Promise.all([api.nodeDetail(pubkey), api.nodes()]);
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
	// "Heard by" observers over a selectable range. Queried on demand so the range
	// can span a node's advert cadence (~30h) — the fixed snapshot window can't.
	const obsRanges = [
		{ label: '6h', sec: 21600 },
		{ label: '24h', sec: 86400 },
		{ label: '3d', sec: 259200 },
		{ label: '7d', sec: 604800 }
	];
	let observers = $state<NodeObserverStat[]>([]);
	let obsRange = $state(259200); // 3d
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

	// Activity history (adverts sent + packets relayed), same feed as desktop.
	// Shown a page at a time — 300 rows is too long a scroll on a phone.
	const histRanges = [
		{ label: '6h', sec: 21600 },
		{ label: '24h', sec: 86400 },
		{ label: '3d', sec: 259200 }
	];
	let history = $state<NodeHistoryEntry[]>([]);
	let histRange = $state(86400);
	let histLoading = $state(false);
	let histShown = $state(30);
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
	function setHistRange(sec: number) {
		if (sec === histRange) return;
		histRange = sec;
		histShown = 30;
		loadHistory();
	}
	const rowKey = (h: NodeHistoryEntry) => h.messageHash + h.receivedAt + h.kind + h.hopIndex;

	// Tap a row → the live feed's packet modal, opened on that exact observation.
	let pkt = $state<LiveGroup | null>(null);
	let pktObs = $state<string | null>(null);
	let pktAt = $state<string | null>(null);
	let pktLoading = $state<string | null>(null);
	let pktMissing = $state<string | null>(null);
	async function openHistory(h: NodeHistoryEntry) {
		const key = rowKey(h);
		pktLoading = key;
		pktMissing = null;
		try {
			const g = groupLive(await api.packet(h.messageHash))[0];
			if (!g) {
				pktMissing = key;
				return;
			}
			// match by instant, not string — the endpoints may format it differently
			const t = +new Date(h.receivedAt);
			const ev = g.events.find((e) => e.observerId === h.observerId && Math.abs(+new Date(e.receivedAt) - t) < 1) ?? null;
			pktObs = ev?.observerId ?? null;
			pktAt = ev?.receivedAt ?? null;
			pkt = g;
		} catch {
			pktMissing = key;
		} finally {
			pktLoading = null;
		}
	}

	onMount(() => {
		refresh();
		loadObservers();
		loadHistory();
		const t = setInterval(refresh, 15000);
		return () => clearInterval(t);
	});

	const status = $derived(nodeStatus({ lastSeen: node?.lastSeen, lastHeard: node?.lastHeard, lastRelayed: detail?.relay.lastRelayed, lastObserved: node?.lastObserved }));
	const isRelay = $derived(node?.role === 'Repeater' || node?.role === 'RoomServer');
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

	const hashId = $derived(nodeHashId(nodesList, node, pubkey));

	function cadence(sec?: number): string {
		if (sec == null) return '—';
		if (sec < 3600) return `every ~${Math.round(sec / 60)}m`;
		return `every ~${(sec / 3600).toFixed(1)}h`;
	}
	const facts = $derived<{ k: string; v: string; c?: string; declared?: boolean }[]>(
		node
			? [
					{ k: 'Status', v: status.label, c: status.color },
					// Mirrors the desktop node page: a far-side node's own radio is blanked
					// server-side and a bridge's far end never had a measurable one, so both
					// fall back to the operator-declared config for the far segment.
					// viaBridgeRadio being set is exactly "declared, not measured".
					// A measured far-segment radio outranks the declared stand-in, so
					// node.radio is consulted before the far-side fallback. Kept
					// identical to the desktop page on purpose.
					node.viaBridgeRadio
						? { k: 'Radio', v: fmtRadio(node.viaBridgeRadio), declared: true }
						: node.radio
							? { k: 'Radio', v: fmtRadio(node.radio) }
							: node.viaBridge
								? { k: 'Radio', v: 'unknown — far side of a bridge' }
								: null, // single-band mesh: shown site-wide instead
					{ k: 'Location', v: fmtCoord(node.latitude, node.longitude) },
					{ k: 'Last heard', v: ((h) => (h ? ago(h) + ' ago' : '—'))(lastHeard({ lastSeen: node.lastSeen, lastHeard: node.lastHeard, lastRelayed: detail?.relay.lastRelayed, lastObserved: node.lastObserved })) },
					{ k: 'Last advert', v: ago(node.lastAdvert || node.lastSeen) + ' ago' },
					{ k: 'Last relay', v: detail?.relay.lastRelayed ? ago(detail.relay.lastRelayed) + ' ago' : '—' },
					{ k: 'Packets', v: detail ? `${fmtNum(detail.totalPackets)} · seen ${fmtNum(detail.totalObservations)}×` : '—' },
					{ k: 'Adverts (all-time)', v: fmtNum(node.advertTxCount) },
					{ k: 'Avg SNR', v: detail?.avgSnr != null ? detail.avgSnr.toFixed(1) + ' dB' : '—', c: snrColor(detail?.avgSnr) },
					{ k: 'Avg hops', v: detail?.avgHops != null ? detail.avgHops.toFixed(1) : '—' },
					{ k: 'Advert cadence', v: cadence(detail?.advertIntervalSec) },
					detail?.clockUnset
						? { k: 'Clock', v: 'never set', c: 'var(--color-coral)' }
						: detail?.clockDriftSec != null
							? {
									k: 'Clock',
									v: fmtClockDrift(detail.clockDriftSec),
									c: { ok: 'var(--color-fg)', warn: 'var(--color-amber)', bad: 'var(--color-coral)' }[
										clockDriftLevel(detail.clockDriftSec)
									]
								}
							: { k: 'Clock', v: '—' }
				].filter((f): f is NonNullable<typeof f> => f !== null)
			: []
	);
	const activityMax = $derived(Math.max(1, ...(detail?.activity ?? [])));

	// QR — meshcore://contact/add per spec; lowercase 64-hex key (canonical),
	// type 1=Companion 2=Repeater 3=RoomServer 4=Sensor. EC 'L' keeps the code
	// low-density so it scans easily even for long / emoji node names.
	$effect(() => {
		if (!node) return;
		const n = node;
		const role = n.role === 'Repeater' ? 2 : n.role === 'RoomServer' ? 3 : n.role === 'Sensor' ? 4 : 1;
		const url = `meshcore://contact/add?name=${encodeURIComponent(n.name || 'Unknown')}&public_key=${n.publicKey.toLowerCase()}&type=${role}`;
		contactUri = url; // also a link: opens the app directly on this phone
		QRCode.toString(url, { type: 'svg', margin: 1, errorCorrectionLevel: 'L' }).then((s) => (qrSvg = s)).catch(() => (qrSvg = ''));
	});

	async function copyKey() {
		try {
			await navigator.clipboard.writeText(pubkey);
			copied = true;
			setTimeout(() => (copied = false), 1200);
		} catch {
			/* clipboard unavailable */
		}
	}

	// Inset map — created once when a location is known.
	let mapEl = $state<HTMLDivElement>();
	let map: maplibregl.Map | null = null;
	let marker: maplibregl.Marker | null = null;
	const webglOk = hasWebGL();
	$effect(() => {
		if (!hasLoc || !mapEl || map || !webglOk) return;
		const lat = untrack(() => node!.latitude!);
		const lng = untrack(() => node!.longitude!);
		const light = theme.isLight;
		map = new maplibregl.Map({ container: mapEl, style: basemapStyleUrl(light), center: [lng, lat], zoom: 11, attributionControl: { compact: true }, interactive: false });
		marker = new maplibregl.Marker({ color: '#34e3c4' }).setLngLat([lng, lat]).addTo(map);
		// Terrain relief, matching the desktop inset and the full maps' "Hillshade"
		// default. Must be 'idle', NOT 'styledata': styledata fires mid-load with
		// isStyleLoaded()===false so ensureHillshade bails, and this map never swaps
		// style afterwards, so there is no later event to retry on.
		const m = map;
		m.once('idle', () => ensureHillshade(m, light));
		// Repaint before the first tiles draw, so the near-black original never shows.
		if (!light) m.once('style.load', () => brightenDarkInset(m));
		map.on('load', () => { map?.resize(); if (map) collapseAttribution(map); });
	});
	$effect(() => {
		if (map && marker && node?.latitude != null && node?.longitude != null) marker.setLngLat([node.longitude, node.latitude]);
	});
	onMount(() => () => { map?.remove(); map = null; });
</script>

<Seo {...nodeSeo(node, pubkey)} path={`/m/nodes/${pubkey}`} />

<div class="px-4 py-4">
	{#if !loaded}
		<div class="py-4"><Skeleton variant="detail" rows={4} /></div>
	{:else if quarantined}
		<div class="border-coral/40 bg-coral/5 rounded-2xl border p-5">
			<div class="text-coral flex items-center gap-2 text-sm font-700"><span class="text-base">⚠</span> QUARANTINED NODE</div>
			<p class="text-fg mt-3 text-sm leading-relaxed">Suspected of acting as an RF bridge or MQTT injector, feeding traffic from another mesh. Hidden from the maps, list, and feed pending review.</p>
			<div class="text-fg-faint mt-3 font-mono text-xs">{block?.name || shortKey(pubkey)} · {block?.reason || ''}</div>
			<a href="/m/admin" class="text-signal mt-3 inline-block text-xs">Manage in Admin →</a>
		</div>
	{:else if !node}
		<div class="text-fg-faint py-16 text-center text-sm">Node not found — it may not have advertised yet.</div>
	{:else}
		<!-- heading -->
		<div class="mb-3 flex items-center gap-2.5">
			<button onclick={() => favorites.toggle(pubkey)} aria-label="Favorite" class="-ml-1 shrink-0 p-1">
				<svg viewBox="0 0 24 24" class="h-6 w-6 {favorites.has(pubkey) ? 'text-amber' : 'text-fg-faint'}" fill={favorites.has(pubkey) ? 'currentColor' : 'none'} stroke="currentColor" stroke-width="1.5"><path d="M12 2.5l2.9 5.9 6.5.95-4.7 4.6 1.1 6.45L12 17.9l-5.8 3.05 1.1-6.45-4.7-4.6 6.5-.95z" /></svg>
			</button>
			<h1 class="text-fg min-w-0 flex-1 truncate text-lg font-700">{node.name || shortKey(pubkey)}</h1>
			<span class="rounded-full px-2 py-0.5 text-[0.6rem] font-700" style="color:{roleColor(node.role)};background:color-mix(in srgb, {roleColor(node.role)} 14%, transparent)">{roleLabel(node.role)}</span>
		</div>
		<div class="mb-4 flex items-center gap-2">
			<span class="h-2 w-2 rounded-full" style="background:{status.color}"></span>
			<span class="font-mono text-xs" style="color:{status.color}">{status.label}</span>
			{#if node.observerId}<span class="ml-auto"><ObserverBadge id={node.observerId} variant="link" mobile /></span>{/if}
		</div>

		<!-- Repeating advert (see NodeDetail.svelte for the reasoning). -->
		{#each repeating as r (r.hash)}
			<div class="border-coral/40 bg-coral/5 mb-3 rounded-2xl border px-4 py-3">
				<div class="text-coral flex items-center gap-2 text-sm font-600">
					<span class="bg-coral inline-block h-2 w-2 shrink-0 rounded-full"></span>
					{r.active ? 'Sending the same advert over and over' : 'Was sending the same advert over and over'}
				</div>
				<div class="text-coral/80 mt-1 text-xs tnum">
					{r.transmissions.toLocaleString()} times in {ago(r.firstSeen)}{r.kind === 'rapid' ? `, up to ${r.maxPerHour} an hour` : ''} · {r.active
						? 'still going'
						: `stopped ${ago(r.lastSeen)}`}
				</div>
				<div class="text-fg-dim mt-1.5 text-xs">
					{#if r.clockUnset}
						Every copy carries the time a node's clock shows just after starting up, so it keeps restarting —
						often a weak battery, failing solar supply or brown-out. Worth checking the power.
					{:else}
						Every copy is byte-for-byte identical. Repeaters drop them as duplicates, but each still uses airtime.
					{/if}
				</div>
				{#if nodeNotices.isHidden(pubkey)}
					<div class="text-fg-faint mt-1.5 text-xs">
						You've hidden its marker on your maps.
						<button type="button" onclick={() => nodeNotices.setHidden(pubkey, false)} class="text-signal">Show it again</button>
					</div>
				{/if}
			</div>
		{/each}

		<!-- pubkey -->
		<div class="border-line/60 bg-panel mb-3 rounded-2xl border px-4 py-3">
			<div class="flex items-center justify-between">
				<span class="label">Public key</span>
				<button onclick={copyKey} class="text-xs {copied ? 'text-signal' : 'text-fg-faint active:text-fg'}">{copied ? 'copied' : 'copy'}</button>
			</div>
			<div class="text-fg-dim mt-1.5 font-mono text-[0.7rem] break-all">{pubkey}</div>
		</div>

		<!-- Node Admin: claim, private location, notes — each in its own modal -->
		<div class="mb-3">
			<NodeAdmin
				{pubkey}
				seedLat={node?.latitude}
				seedLon={node?.longitude}
				hashSize={node?.hashSize ?? 0}
				hashSizeSource={node?.hashSizeSource ?? 'auto'}
			/>
		</div>

		<!-- hash id -->
		<div class="border-line/60 bg-panel mb-3 rounded-2xl border px-4 py-3">
			<div class="label mb-1.5 flex items-center gap-1.5">
				<span>Hash ID {#if hashId}· {hashId.bytes}-byte{/if}</span>
				{#if hashId}<span class="rounded px-1.5 py-0.5 text-[0.6rem] normal-case {node?.hashSizeSource === 'manual' ? 'text-signal bg-signal/10 font-600' : 'text-fg-faint bg-panel-2/60'}">{node?.hashSizeSource === 'manual' ? 'Owner-set' : 'Auto'}</span>{/if}
			</div>
			{#if hashId}
				<div class="flex items-baseline gap-2.5">
					<span class="font-mono text-signal glow-signal text-2xl font-700 tracking-[0.12em]">{hashId.hex}</span>
					{#if hashId.artifactOf}
						<span class="text-coral bg-coral/10 rounded px-1.5 py-0.5 font-mono text-[0.6rem]">corrupted copy</span>
					{:else if hashId.shared === 0}
						<!-- Scoped to this node's own width: a narrower sender exposes it at
						     that width, where it may not be unique. -->
						<span class="text-signal bg-signal/10 rounded px-1.5 py-0.5 font-mono text-[0.6rem]">unique at {hashId.bytes} byte{hashId.bytes > 1 ? 's' : ''}</span>
					{:else}
						<a
							href="/m/identity?len={hashId.bytes}&id={hashId.hex}"
							class="text-amber bg-amber/10 active:bg-amber/20 rounded px-1.5 py-0.5 font-mono text-[0.6rem] tnum"
							>+{hashId.shared} collision{hashId.shared > 1 ? 's' : ''} ›</a
						>
					{/if}
				</div>
				{#if hashId.artifactOf}
					<div class="text-coral/90 mt-2 text-xs leading-relaxed">
						⚠ Likely a packet-corruption artifact of <span class="text-signal"
							>{hashId.artifactOf.name || 'a real node'}</span
						> — {hashId.reason}.
					</div>
				{/if}
			{:else}
				<div class="text-fg-faint text-sm">Unknown — not seen advertising yet.</div>
			{/if}
		</div>

		<!-- location -->
		{#if hasLoc}
			<!-- Mouse/touch shortcut only: the coordinates in the Location row are the keyboard route. -->
			<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
			<div class="border-line/60 mb-3 h-48 w-full relative overflow-hidden rounded-2xl border{canCopyLoc ? ' cursor-pointer' : ''}" onclick={mapClick} title={canCopyLoc ? 'Click to copy lat/long' : undefined}>
				{#if webglOk}
					<div bind:this={mapEl} class="h-full w-full"></div>
				{:else}
					<LeafletInset lat={node!.latitude!} lon={node!.longitude!} />
				{/if}
				{#if canCopyLoc}
					<!-- MapLibre: under the credits (z 2), which cover it when opened. Leaflet: above its panes, and raised clear of the credits strip. -->
					<span class="bg-ink-2/80 text-fg-dim pointer-events-none absolute left-2 rounded px-1.5 py-0.5 text-[0.62rem] {webglOk ? 'bottom-2 z-[1]' : 'bottom-9 z-[1000]'}">Tap to copy lat/long</span>
				{/if}
			</div>
		{/if}

		<!-- QR -->
		{#if qrSvg}
			<div class="border-line/60 bg-panel mb-3 flex flex-col items-center gap-2 rounded-2xl border px-4 py-4">
				<span class="label self-start">MeshCore Contact</span>
				<div class="w-48 rounded-lg bg-white p-2.5">{@html qrSvg}</div>
				<span class="text-fg-faint text-center text-[0.62rem]">Scan from the MeshCore app: Contacts → + → Scan QR</span>
				<div class="flex items-center gap-4 text-sm">
					<a href={contactUri} class="text-signal font-600 active:opacity-60">Open in MeshCore</a>
					<button type="button" onclick={() => copyText(contactUri, 'Contact link')} class="text-fg-dim active:text-fg">Copy link</button>
				</div>
			</div>
		{/if}

		<!-- facts -->
		<div class="border-line/60 bg-panel divide-line/50 mb-3 divide-y overflow-hidden rounded-2xl border">
			{#each facts as f (f.k)}
				<div class="flex items-center justify-between gap-3 px-4 py-2.5">
					<span class="label normal-case shrink-0">{f.k}</span>
					<span class="flex min-w-0 items-center justify-end gap-1.5">
						{#if f.declared}
							<!-- Nothing on this side can hear the far segment, so this value was
							     typed in rather than measured. No hover on touch, so the word
							     carries the caveat on its own. -->
							<span class="label !text-violet/70 normal-case shrink-0">declared</span>
						{/if}
						{#if f.k === 'Location' && canCopyLoc}
							<button type="button" onclick={copyLocation} title="Click to copy lat/long" aria-label="Copy latitude and longitude, {f.v}" class="text-fg active:text-signal -my-2 py-2 text-right font-mono text-sm tnum break-all">{f.v}</button>
						{:else}
							<span class="font-mono text-right text-sm tnum break-all" style="color:{f.c ?? 'var(--color-fg)'}">{f.v}</span>
						{/if}
					</span>
				</div>
			{/each}
		</div>

		<!-- relay activity -->
		{#if isRelay && detail}
			<div class="border-line/60 bg-panel mb-3 rounded-2xl border px-4 py-3.5">
				<div class="label mb-3">Relay Activity</div>
				{#each [{ k: 'Traffic share', v: detail.trafficShare }, { k: 'Bridge centrality', v: detail.bridge }] as r (r.k)}
					<div class="mb-2 flex items-center gap-3">
						<span class="text-fg-dim w-28 shrink-0 text-xs">{r.k}</span>
						<div class="bg-line/40 h-2.5 flex-1 overflow-hidden rounded-full"><div class="bg-signal h-full" style="width:{Math.min(100, r.v * 100)}%"></div></div>
						<span class="text-fg-faint w-10 text-right font-mono text-xs tnum">{(r.v * 100).toFixed(0)}%</span>
					</div>
				{/each}
				<div class="text-fg-faint mt-1 font-mono text-[0.62rem]">relayed {fmtNum(detail.relay.count24h)}× / 24h{#if detail.relay.count1h} · {detail.relay.count1h}× last hr{/if}{#if detail.relayAirtimeMs > 0} · {fmtAirtime(detail.relayAirtimeMs)} on air{/if}</div>
			</div>
		{/if}

		<!-- advert activity sparkline -->
		{#if detail?.activity?.length}
			<div class="border-line/60 bg-panel mb-3 rounded-2xl border px-4 py-3.5">
				<div class="label mb-3 flex items-center justify-between"><span>Advert Activity</span><span class="text-fg-faint font-mono normal-case">last {detail.windowHours}h</span></div>
				<div class="flex h-12 items-end gap-1">
					{#each detail.activity as count, i (i)}
						<div class="bg-signal/80 min-w-0 flex-1 rounded-sm" style="height:{count === 0 ? 2 : Math.max(8, (count / activityMax) * 100)}%;{count === 0 ? 'opacity:0.25' : ''}"></div>
					{/each}
				</div>
			</div>
		{/if}

		{#if pubkey}<NodeTelemetryPanel {pubkey} compact />{/if}

		<!-- heard by (adverts + direct discover replies, over a selectable range — ~30h cadence
		     means a short window often shows none) -->
		<div class="mt-5 mb-2 flex items-center gap-2 px-1">
			<h2 class="font-display text-fg text-xs font-700 tracking-wide">HEARD BY · {observers.length}</h2>
			<div class="ml-auto flex items-center gap-1">
				{#each obsRanges as r (r.sec)}
					<button
						onclick={() => setObsRange(r.sec)}
						class="rounded-full border px-2 py-0.5 text-[0.6rem] font-600 transition-colors {obsRange === r.sec ? 'border-signal text-signal' : 'border-line text-fg-faint'}"
						>{r.label}</button
					>
				{/each}
			</div>
		</div>
		{#if obsLoading && observers.length === 0}
			<div class="text-fg-faint px-1 py-3 text-xs">Loading…</div>
		{:else if observers.length === 0}
			<div class="border-line/60 bg-panel text-fg-faint rounded-2xl border px-4 py-4 text-center text-xs">
				Not heard in this range.
			</div>
		{:else}
			<div class="border-line/60 bg-panel divide-line/50 divide-y overflow-hidden rounded-2xl border">
				{#each observers as o (o.id)}
					<a href="/m/observers/{encodeURIComponent(o.id)}" class="active:bg-line/40 flex items-center gap-3 px-4 py-2.5">
						<span class="text-fg min-w-0 flex-1 truncate text-sm">{o.name ?? o.id}</span>
						<span class="font-mono text-xs tnum" style="color:{snrColor(o.avgSnr)}">{fmtSnr(o.avgSnr)} dB</span>
						{#if o.discover}
							<span class="text-fg-faint font-mono text-xs tnum">{o.count - o.discover} adv · <span class="text-lime">{o.discover} disc</span></span>
						{:else}
							<span class="text-fg-faint font-mono text-xs tnum">×{o.count}</span>
						{/if}
					</a>
				{/each}
			</div>
		{/if}

		<!-- activity history: tap a row for the packet -->
		<div class="mt-5 mb-2 flex items-center gap-2 px-1">
			<h2 class="font-display text-fg text-xs font-700 tracking-wide">ACTIVITY HISTORY · {history.length}{history.length >= 300 ? '+' : ''}</h2>
			<div class="ml-auto flex items-center gap-1">
				{#each histRanges as r (r.sec)}
					<button
						onclick={() => setHistRange(r.sec)}
						class="rounded-full border px-2 py-0.5 text-[0.6rem] font-600 transition-colors {histRange === r.sec ? 'border-signal text-signal' : 'border-line text-fg-faint'}"
						>{r.label}</button
					>
				{/each}
			</div>
		</div>
		{#if histLoading && history.length === 0}
			<div class="text-fg-faint px-1 py-3 text-xs">Loading…</div>
		{:else if history.length === 0}
			<div class="border-line/60 bg-panel text-fg-faint rounded-2xl border px-4 py-4 text-center text-xs">
				No observations in this range.
			</div>
		{:else}
			<div class="border-line/60 bg-panel divide-line/50 divide-y overflow-hidden rounded-2xl border">
				{#each history.slice(0, histShown) as h (rowKey(h))}
					<button
						type="button"
						onclick={() => openHistory(h)}
						class="active:bg-line/40 flex w-full items-center gap-2.5 px-4 py-2.5 text-left {pktLoading === rowKey(h) ? 'opacity-60' : ''}"
					>
						<span class="font-mono text-fg-faint w-9 shrink-0 text-[0.65rem] tnum">{ago(h.receivedAt)}</span>
						<span class="shrink-0 rounded px-1.5 py-0.5 text-[0.55rem] font-700 tracking-wide {h.kind === 'advert' ? 'text-signal bg-signal/10' : 'text-sky bg-sky/10'}">{h.kind === 'advert' ? 'SENT' : 'RELAY'}</span>
						<PayloadTag type={h.payloadType} />
						<span class="min-w-0 flex-1">
							<span class="text-fg-dim block truncate text-xs">{h.observerName ?? h.observerId ?? '—'}</span>
							{#if pktMissing === rowKey(h)}
								<span class="text-fg-faint block text-[0.6rem]">packet no longer stored</span>
							{:else if h.kind === 'relay'}
								<span class="text-fg-faint block font-mono text-[0.6rem] tnum">hop {h.hopIndex + 1}/{h.pathHops}</span>
							{/if}
						</span>
						<span class="font-mono shrink-0 text-xs tnum" style="color:{snrColor(h.snr)}">{fmtSnr(h.snr)} dB</span>
						<span class="text-fg-faint shrink-0" aria-hidden="true">›</span>
					</button>
				{/each}
			</div>
			{#if history.length > histShown}
				<button
					onclick={() => (histShown += 30)}
					class="border-line/60 text-signal mt-2 w-full rounded-2xl border py-2 text-xs font-600 active:bg-line/40"
					>Show {Math.min(30, history.length - histShown)} more</button
				>
			{/if}
		{/if}

		<!-- RF neighbours: published zero-hop tables (measured, not inferred) -->
		{#if rf}
			{#if rf.reportedAt}
				<h2 class="font-display text-fg mt-5 mb-2 px-1 text-xs font-700 tracking-wide">HEARD DIRECTLY · {rf.reported.length} <span class="text-fg-faint font-400">· table {ago(rf.reportedAt)} ago</span></h2>
				{#if rf.reported.length}
					<div class="border-line/60 bg-panel divide-line/50 divide-y overflow-hidden rounded-2xl border">
						{#each rf.reported as n (n.publicKey)}
							<a href="/m/nodes/{n.publicKey}" class="active:bg-line/40 flex items-center gap-3 px-4 py-2.5">
								<span class="h-2 w-2 shrink-0 rounded-full" style="background:{roleColor(n.role ?? '')}"></span>
								<span class="text-fg min-w-0 flex-1 truncate text-sm">{n.name || shortKey(n.publicKey)}</span>
								<span class="text-fg-faint font-mono text-xs tnum">{ago(n.heardAt)}</span>
								<span class="font-mono w-16 shrink-0 whitespace-nowrap text-right text-xs tnum" style="color:{snrColor(n.snr)}">{fmtSnr(n.snr)} dB</span>
							</a>
						{/each}
					</div>
				{/if}
			{/if}
			{#if rf.heardBy.length}
				<h2 class="font-display text-fg mt-5 mb-2 px-1 text-xs font-700 tracking-wide">HEARS THIS NODE DIRECTLY · {rf.heardBy.length}</h2>
				<div class="border-line/60 bg-panel divide-line/50 divide-y overflow-hidden rounded-2xl border">
					{#each rf.heardBy as n (n.publicKey)}
						<a href="/m/nodes/{n.publicKey}" class="active:bg-line/40 flex items-center gap-3 px-4 py-2.5">
							<span class="h-2 w-2 shrink-0 rounded-full" style="background:{roleColor(n.role ?? '')}"></span>
							<span class="text-fg min-w-0 flex-1 truncate text-sm">{n.name || shortKey(n.publicKey)}</span>
							<span class="text-fg-faint font-mono text-xs tnum">{ago(n.heardAt)}</span>
							<span class="font-mono w-16 shrink-0 whitespace-nowrap text-right text-xs tnum" style="color:{snrColor(n.snr)}">{fmtSnr(n.snr)} dB</span>
						</a>
					{/each}
				</div>
			{/if}
		{/if}

		<!-- neighbours -->
		{#if detail?.neighbors?.length}
			<h2 class="font-display text-fg mt-5 mb-2 px-1 text-xs font-700 tracking-wide">PATH NEIGHBOURS · {detail.neighbors.length}</h2>
			<div class="border-line/60 bg-panel divide-line/50 divide-y overflow-hidden rounded-2xl border">
				{#each detail.neighbors as n (n.publicKey)}
					<a href="/m/nodes/{n.publicKey}" class="active:bg-line/40 flex items-center gap-3 px-4 py-2.5">
						<span class="h-2 w-2 shrink-0 rounded-full" style="background:{roleColor(n.role)}"></span>
						<span class="text-fg min-w-0 flex-1 truncate text-sm">{n.name || shortKey(n.publicKey)}</span>
						<span class="text-fg-faint font-mono text-xs tnum">×{n.count}</span>
					</a>
				{/each}
			</div>
		{/if}

	{/if}
</div>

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
