// Expert ("behind the scenes") tooltip text: how each figure is computed, for
// signed-in users who switch on Expert tooltips (Account). The everyday text
// stays in each <Tooltip text>; this is the technical layer under it. Keep
// every entry in step with the code it describes (file named in the comment).
// No private data here: it ships to every visitor's browser.

export const EX = {
	// ── Mesh health (internal/analytics/health.go, cmd/ridgelined runMeshHealth) ──
	healthScore:
		'score = 100 − airtime − wasted − devices, clamped 0–100 and rounded; re-evaluated every 60 s from memory (repeat tracker + analytics snapshot), never per request. Bands: ≥75 green, ≥45 amber.',
	healthAirtime:
		'Each 5 min: per observer, Σ Semtech time-on-air of every copy it received in the last hour ÷ 3,600 s; take the median across observers. The score uses the mean of those samples over 3 h. Copies are counted at the observer, so overlapping rebroadcasts out of each other\'s range are not double-counted.',
	healthAirtimePenalty: 'p = 0 below 6 %; (u − 6)/6 × 25 for 6–12 %; min(50, 30 + (u − 12) × 2.5) from 12 %. u is the 3 h mean, not the last hour.',
	healthWasted:
		'Σ over listed devices of extra transmissions × time-on-air ÷ 1 h, each charged where it is heard most; penalty = min(30, waste % × 10).',
	healthDevices:
		'Rules: identical-bytes repeats from RepeatTracker (kind "rapid" = loop), adverts ≥12 in 6 h or ≥6 in any hour (amber; red at 24 / 10), flood requests by sender byte (≥48/day + 12/h amber, 24 in the last hour red). Penalty = min(40, 8 × red) + min(12, 3 × amber).',
	healthRed: 'Red: the rule is firing now (inside the last hour). Costs 8 points each, capped at 40.',
	healthAmber: 'Amber: it fired in the window but not in the last hour, or a milder threshold. Costs 3 points each, capped at 12. An admin "Fixed" mark discounts everything heard before it for 25 h.',
	healthUnnamed: 'Public meter shows role + cause only; an admin opt-in (mesh_health_named) attaches the name. Flood-request senders are only a 1-byte source hash, so they can never be named.',
	healthLastHeard: 'device.lastSeen = the latest reception of the traffic that listed it: the repeated packet, an advert over the rate, or a flood request.',
	healthPerHour: 'Extra transmissions attributed to the device in the trailing 60 min (repeats beyond the first copy, adverts beyond the normal cadence, or flood requests).',
	healthChannelPct: 'perHour × airtime(len) ÷ 3,600,000 ms × 100, at the observer that heard it most.',
	healthPoints: 'Points deducted from 100 by this factor at the latest evaluation (rounded half up).',

	// ── Node page (NodeDetail.svelte; internal/analytics/analytics.go) ──
	hashManual: 'hash_size_source = manual: set by the verified owner via PUT /api/nodes/{key}/hash-size. The 6-hourly consensus pass skips it and clears the pin once its own verdict matches.',
	hashConsensus:
		'Every 6 h: flood adverts from the last 7 days, path-length byte bits 7–6 + 1 = hash size. Copies grouped per transmission (message hash; a re-heard hash >90 s later is a replay), modal size per transmission = one vote; needs ≥2 votes and a strict majority. Zero-hop adverts are excluded (path_len 0 always decodes as 1 byte).',
	hashUnique:
		'Prefix = first N bytes of the Ed25519 public key, N = the node\'s path.hash.mode + 1. Compared against every routing node (repeaters, room servers) at that width; a packet\'s hops are written at the SENDER\'s width, so a 1-byte packet still exposes only the first byte.',
	hashShared: 'Collision: more than one routing node has these leading N bytes. Hop resolution only credits a hop that matches exactly one known node, so shared hops count as unknown.',
	farSideDeclared: 'Operator-declared radio config for a node behind a bridge; observers on this side never demodulate it directly, so no zero-hop reception can confirm or overwrite it.',
	activityBar: 'Advert transmissions per hour over the 6 h advert window (copies grouped by message hash, split at 90 s gaps), oldest bucket on the left.',
	trafficShare:
		'Over 24 h, per transmission: union of resolved hops across every received copy\'s path. share = Σ airtime of transmissions it relayed ÷ Σ airtime of all relayed transmissions. Airtime = Semtech formula at 62.5 kHz / SF7 / CR5. Coverage-biased: a hop is only seen if some observer is downstream of it.',
	bridgeScore:
		'Brandes betweenness on the undirected 24 h link graph (edges = hops adjacent on any copy\'s path, both ends resolved, heard on ≥3 transmissions), normalised so the most central node = 1. Edge weights are not used; only existence.',
	directHeard: 'Zero-hop receptions (path_len hop count 0) of this node\'s adverts or node-discover responses at this observer — proof of a direct RF link to it.',
	pathPosition: 'Index of this node\'s hop in the packet\'s path array (0 = the first repeater after the origin). The origin never appears in the path.',
	rfNeighbours:
		'From the repeater\'s own neighbour table published over MQTT (openHop /neighbors; some firmware). Each row is the reporting repeater\'s last SNR for that neighbour — a measured link, unlike path-inferred neighbours.',

	nodeTelemetry:
		'A bot logs in to the repeater (direct path, admin or guest password) and sends REQ_TYPE_GET_STATUS; the reply carries batt_milli_volts, uptime, noise_floor, last RSSI/SNR, airtime and packet counters. It POSTs that to Ridgeline with a bearer token; one sample per node per 5 min at most, kept 90 days. 24h trend = least-squares slope of battery mV, shown from 6 h of readings. 7d and 30d trend = mean difference between each reading and the one 24 h before it, so the daily solar swing cancels out, shown from 2 days; under 5 mV/day is steady. A restart = uptime going down.',
	batteryDailyLow:
		'Minimum batt_milli_volts per calendar day in your time zone. A day counts only with a reading before 6 am and one from 9 am on, so a day that missed the sunrise low is left out.',

	// ── Node list ──
	advertTx: 'advert_tx_count: incremented at ingest when a signature-valid advert copy has no stored copy of the same message hash within 90 s. advertCount is raw copies.',
	nodeStatus: 'age = now − MAX(lastSeen, lastHeard, lastRelayed at ≥2-byte width, lastObserved). Online <6 h, Idle <33 h (a ~30 h advert cycle + grace), else Offline. 1-byte relays never count: that space is ~97 % saturated.',
	gpsSuspect: 'flagGpsOutliers: 0,0 or out-of-range coordinates always; otherwise haversine distance from the median centroid > max(500 km, Q3 + 3×IQR of all nodes\' distances). Hidden from maps only; key and paths unaffected.',

	// ── Analytics (internal/analytics/mesh.go) ──
	util: 'Per bucket, per observer: Σ airtime(len) of every copy received ÷ bucket length; plotted value = median across observers active in the bucket ("busiest" = max). Airtime per Semtech AN1200.13: preamble 8 + 4.25 symbols, CRC on, explicit header.',
	tx: 'Distinct message hashes first received in the slice. The MeshCore hash covers payload type + payload, not the path, so every copy of one message collapses to one.',
	relayed: 'A transmission counts as relayed if any copy has ≥1 hop: flood with a non-empty path, or direct with hops still to go.',
	link: 'Per reception: s = clamp((SNR − floor)/10 × (1 − len/256), 0, 1), floor = −7.5 dB at SF7 (SF-specific table). Averaged over all receptions with an SNR. Length penalty approximates collision risk.',
	floodRedundancy: 'observations ÷ distinct transmissions in the window = mean copies stored per message (each observer × each path it arrived by).',
	channelUtil: 'Same as the utilisation series but over the whole window: per observer Σ airtime ÷ window seconds, median across observers.',
	loadTier: 'congestionTier(median util): <2 % Quiet, <6 % Normal, <12 % Busy, else Congested. Same thresholds as the mesh-health airtime penalty starts.',
	relayAirtime: 'Σ airtime(len) of distinct transmissions this relay appears in (any copy), in the window. Counted once per transmission.',
	distinctReached: 'Distinct advertiser public keys among signature-valid adverts this observer stored in the window.',
	zeroHop: 'Advertisers heard with path hop count 0, plus repeaters answering node-discover at zero hops: its RF neighbours.',
	clockSkew:
		'For each packet heard by ≥2 observers: each observer\'s server receive time − the median receive time of that packet; median of those per observer (≥5 samples). Receive time is when the MQTT message reached Ridgeline, so this measures reporting delay (network, batching) as much as the observer\'s clock.',

	// ── Observers ──
	noRadioReported: 'Radio guard: an observer must publish a /status with its radio config within the grace period; until then its packets wait in a holding pen (500 packets / 20 min) and are dropped if none arrives.',
	wrongPreset: 'Radio guard: the observer\'s reported freq/BW/SF is not on this mesh\'s segment list (SameSegment compares channel, BW and SF; CR is ignored since LoRa carries it per packet). Packets are refused while connected.',
	jwtAuth: 'Connected to the authenticated broker with an Ed25519-signed token from the observer\'s own node key (audience = broker host). Proves the publisher holds that private key.',
	standby: 'Admin standby: MQTT stays connected and messages are read, but RecordStandbyDrop counts and discards them before storage. Nothing is backfilled on resume.',
	reporting: 'Reporting = a packet or status from this observer within the observer-retention window (default 60 min); silent rows are swept and recreated on the next message.',

	// ── Live feed / paths ──
	routeFlood: 'ROUTE_TYPE_FLOOD (header bits 1–0 = 1): every repeater that has not seen the hash re-broadcasts it after a txdelay and appends its own hash to the path.',
	routeTransportFlood: 'ROUTE_TYPE_TRANSPORT_FLOOD (0): a flood with two 16-bit transport codes (region scope) before path_len; repeaters forward only scopes they are configured for.',
	routeDirect: 'ROUTE_TYPE_DIRECT (2): the path is the route ahead; each repeater forwards only if the next hop matches its hash, consuming it.',
	routeTransportDirect: 'ROUTE_TYPE_TRANSPORT_DIRECT (3): direct routing with transport codes (region scope).',
	unscopedFilter: 'Filters route type FLOOD (no transport codes). A repeater with flood.max.unscoped 0 forwards only TRANSPORT_FLOOD, so seeing it relay these means it is not set that way.',
	hopUnknown: 'No single located node starts with this hop\'s bytes (none, or several). The path solver leaves it unknown rather than guess, and checks the hops either side stay within 220 km of each other.',
	livePill: 'Distinct message hashes received in the last 60 s (server clock), from the live WebSocket feed; the name is the latest signature-valid advert.',

	// ── Channels (MeshCore group text) ──
	channelShared: 'A user added it with sharing on; it is listed once a GroupText decrypts with its key (AES-128-ECB, 2-byte HMAC-SHA256 MAC verifies).',
	channelMentioned: 'A #name seen inside a decrypted message; its key = first 16 bytes of SHA-256("#name"), channel hash = first byte of SHA-256(key). Listed after real traffic verifies under that key.',
	channelBruteForce: 'Dictionary pass (≈370k words + themes): derive each candidate\'s key, match the 1-byte channel hash, then require two distinct payloads whose MAC verifies — a 1-byte hash alone collides constantly.',

	// ── Hash-ID planner ──
	plannerOrigin: 'path.hash.mode (0/1/2 → 1/2/3 bytes) sets the width of the path entries in packets this node ORIGINATES; relays append at the packet\'s width, not their own.',
	noGps: 'The advert\'s flags byte lacks 0x10 (has-location), so the advert carries no lat/lon.',

	// ── Admin: bridge / injector detection ──
	unresolvedHops: 'Hops resolving to zero or several known nodes at their width. Kept as unknown in the candidate\'s evidence so a score built mostly on ambiguous 1-byte hops is visibly weaker.',
	badSignatures: 'Advert signature = Ed25519 over pubkey ‖ timestamp ‖ app_data[:32]. Failing adverts never create or update a node row and are excluded from scoring.',
	captiveShare: 'Nodes whose transmissions transit this relay in ≥95 % of observed paths, i.e. no alternative route: the far-side cluster a bridge would explain.',
	captiveDistance: 'Haversine km from the mesh centroid to the captive cluster\'s centroid (ForeignKm). Corroborating only: excluded from ranking so a co-located bridge ranks the same as a distant one.',
	neverLastHop: 'Count of packets where this relay is the final path entry (an observer demodulated its own transmission). Zero over many packets suggests it transmits on a channel no observer listens to.',
	lastHopShare: 'TerminalShare = packets where this relay is the last path entry ÷ packets it carried (PathVolume).',
	nextHopDiversity: 'NextHops = distinct resolved hops following this relay across PathVolume packets; NextHopTopShare = the commonest one\'s share. RF broadcast gives many; exactly one over many packets fits a wired link.',
	movedFarSide: 'A bridge candidate started carrying this node\'s traffic after its last direct reception, consistent with relocation across the bridge.'
} as const;
