package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
	"github.com/jjkroell/ridgeline/internal/radio"
)

// Node is a row from the nodes table, shaped for API responses.
type Node struct {
	PublicKey   string   `json:"publicKey"`
	Name        string   `json:"name"`
	Role        string   `json:"role"`
	Latitude    *float64 `json:"latitude,omitempty"`
	Longitude   *float64 `json:"longitude,omitempty"`
	HasLocation bool     `json:"hasLocation"`
	FirstSeen   string   `json:"firstSeen"`
	LastSeen    string   `json:"lastSeen"`
	LastAdvert  string   `json:"lastAdvert,omitempty"`
	// LastHeard is the latest advert or node-discover reply from this node (see
	// the nodes.last_heard migration). Relays and observer reports are added on
	// top by the API/UI, which hold those signals.
	LastHeard   string `json:"lastHeard,omitempty"`
	AdvertCount int    `json:"advertCount"`
	// AdvertTxCount is the number of actual advert *transmissions* — re-flood and
	// multi-observer copies of one advert collapsed by a 30s gap — vs AdvertCount
	// which counts every observation.
	AdvertTxCount int `json:"advertTxCount"`
	// HashSize is the node's path-hash length in bytes (1, 2, or 3), learned
	// from its advert. 0 means not yet known.
	HashSize int `json:"hashSize"`
	// HashSizeSource is "auto" (learned by the majority-vote consensus) or
	// "manual" (pinned by the node's verified owner; the consensus won't override it).
	HashSizeSource string `json:"hashSizeSource"`
	// RetiredAt is set when the node's verified owner has withdrawn it from the
	// map and node lists. Everything it sent is kept. ListNodes still RETURNS
	// retired nodes — they remain subject to retention and still resolve as relay
	// hops — so the public API filters them out at its own boundary.
	RetiredAt string `json:"retiredAt,omitempty"`
	// GpsSuspect marks a located node whose coordinates can't be plotted: either
	// structurally invalid (null island, out of range) or implausibly far from
	// the rest of the mesh. See flagGpsOutliers.
	GpsSuspect bool `json:"gpsSuspect"`
	// Radio is the node's "freq,bw,sf,cr" config, inherited from the observer
	// that heard it (nodes don't broadcast their own). Empty until known.
	//
	// ⚠ For a node beyond a bridge this describes a receiver on THIS side and is
	// therefore wrong for the node. The API blanks it whenever ViaBridge is set
	// and reports ViaBridgeRadio instead.
	Radio string `json:"radio,omitempty"`
	// ViaBridge is the uppercase pubkey of the sanctioned bridge this node is
	// reached through — set only when the node lives on the far segment, i.e. it
	// is never heard directly and essentially all of its traffic crosses.
	ViaBridge string `json:"viaBridge,omitempty"`
	// ViaBridgeName / ViaBridgeRadio are resolved for display: the bridge's near
	// end, and the far segment's OPERATOR-DECLARED radio config (unobservable —
	// nothing on this side can hear the far side's settings).
	ViaBridgeName  string `json:"viaBridgeName,omitempty"`
	ViaBridgeRadio string `json:"viaBridgeRadio,omitempty"`
	// ViaBridgeConfidence is how membership was established: "observed" (a
	// receiver on the far segment heard this node directly — measured, not
	// inferred), "confirmed" (>=2-byte path hops proved the crossing) or
	// "probable" (a 1-byte path, where only the far end's byte is unique).
	ViaBridgeConfidence string `json:"viaBridgeConfidence,omitempty"`
}

// gpsFloorKm is the radius around the mesh centroid inside which a node is
// NEVER flagged as an outlier, however tightly the rest of the population is
// clustered. A mesh with one dense metro cluster produces a very small spread,
// and a real regional group sitting outside it is not corrupt GPS — it is
// coverage. Without this floor the north-island group (~330 km out) was being
// hidden from every map by a whisker it missed by under a kilometre.
const gpsFloorKm = 500

// validCoords reports whether a node carries coordinates worth plotting at all.
// Null island is the common corrupt-GPS value — a node that has never had a fix
// reports 0,0 — and it is a structural error, not a statistical one, so it is
// tested directly rather than left to the outlier maths to catch by luck.
func validCoords(lat, lon float64) bool {
	if lat == 0 && lon == 0 {
		return false
	}
	return math.Abs(lat) <= 90 && math.Abs(lon) <= 180
}

// flagGpsOutliers marks located nodes whose coordinates can't be trusted. Two
// separate tests: structurally invalid coordinates always fail, and valid ones
// fail only when they sit both beyond gpsFloorKm and beyond the 3×IQR whisker
// of the population's distances from the mesh centroid.
//
// Distance from a median centroid is one number, so a node that is moderately
// north AND moderately west no longer compounds two independent axis tests into
// a rejection. Invalid coordinates are excluded from the centroid and the
// whisker — 0,0 rows would otherwise drag both, and the flagging of real nodes
// would depend on how many broken ones happened to be on air.
func flagGpsOutliers(nodes []Node) {
	var lats, lons []float64
	for i := range nodes {
		if nodes[i].Latitude == nil || nodes[i].Longitude == nil {
			continue
		}
		lat, lon := *nodes[i].Latitude, *nodes[i].Longitude
		if !validCoords(lat, lon) {
			nodes[i].GpsSuspect = true
			continue
		}
		lats = append(lats, lat)
		lons = append(lons, lon)
	}
	if len(lats) < 8 {
		return // too few to judge a distance outlier
	}
	cLat, cLon := median(lats), median(lons)

	dists := make([]float64, 0, len(lats))
	for i := range lats {
		dists = append(dists, haversineKm(cLat, cLon, lats[i], lons[i]))
	}
	limit := math.Max(gpsFloorKm, iqrUpperWhisker(dists))

	for i := range nodes {
		if nodes[i].Latitude == nil || nodes[i].Longitude == nil || nodes[i].GpsSuspect {
			continue
		}
		if haversineKm(cLat, cLon, *nodes[i].Latitude, *nodes[i].Longitude) > limit {
			nodes[i].GpsSuspect = true
		}
	}
}

// median of v (v is not modified). The centroid is a median rather than a mean
// so a handful of wild coordinates can't drag the centre out to sea.
func median(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return s[int(math.Round(float64(len(s)-1)*0.5))]
}

func iqrUpperWhisker(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	q := func(p float64) float64 { return s[int(math.Round(float64(len(s)-1)*p))] }
	q1, q3 := q(0.25), q(0.75)
	return q3 + 3*(q3-q1)
}

const earthRadiusKm = 6371

// haversineKm is the great-circle distance between two points in kilometres.
func haversineKm(lat1, lon1, lat2, lon2 float64) float64 {
	rad := math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLon := (lon2 - lon1) * rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusKm * math.Asin(math.Min(1, math.Sqrt(a)))
}

// Stats is a high-level snapshot of the database.
type Stats struct {
	Nodes        int    `json:"nodes"`
	Observers    int    `json:"observers"`
	Observations int    `json:"observations"`
	LastPacketAt string `json:"lastPacketAt,omitempty"`
	// DBBytes is the database's size on disk (main file + WAL).
	DBBytes int64 `json:"dbBytes,omitempty"`
	// RetentionDays is how many days of observations are kept; 0 = forever.
	// Filled in by the API from config, not by the store.
	RetentionDays int `json:"retentionDays,omitempty"`
}

// ListNodes returns all known nodes, most recently seen first.
func (s *Store) ListNodes() ([]Node, error) {
	rows, err := s.db.Query(`
		SELECT pubkey, COALESCE(name,''), COALESCE(role,''),
		       latitude, longitude, has_location,
		       first_seen, last_seen, COALESCE(last_advert,''), advert_count, advert_tx_count,
		       COALESCE(hash_size, 0), COALESCE(hash_size_source,'auto'), COALESCE(radio,''), COALESCE(retired_at,''),
		       COALESCE(via_bridge,''), COALESCE(via_bridge_conf,''), COALESCE(last_heard,'')
		FROM nodes
		ORDER BY last_seen DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	nodes := []Node{}
	for rows.Next() {
		var n Node
		var hasLoc int
		if err := rows.Scan(&n.PublicKey, &n.Name, &n.Role,
			&n.Latitude, &n.Longitude, &hasLoc,
			&n.FirstSeen, &n.LastSeen, &n.LastAdvert, &n.AdvertCount, &n.AdvertTxCount, &n.HashSize, &n.HashSizeSource, &n.Radio, &n.RetiredAt,
			&n.ViaBridge, &n.ViaBridgeConfidence, &n.LastHeard); err != nil {
			return nil, err
		}
		n.HasLocation = hasLoc != 0
		nodes = append(nodes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	flagGpsOutliers(nodes)
	if err := s.annotateBridgeSegments(nodes); err != nil {
		return nil, err
	}
	s.hideSingleBandRadios(nodes)
	return nodes, nil
}

// hideSingleBandRadios drops the per-node radio label on a single-band mesh
// (exactly one configured preset — see MeshRadio). There it carries no
// information, and it is the one value that goes stale: it is inherited only
// from a zero-hop reception, so a node no observer hears directly keeps
// whatever band it was last heard on directly — after the 909 cutover, 910.425
// on 82 nodes that had moved. The site shows the mesh's settings once instead.
//
// Nodes beyond a bridge keep theirs: a far segment is by definition another
// band, and annotateBridgeSegments has already left only a measured or declared
// value there. With several presets (or none) configured, nothing changes.
func (s *Store) hideSingleBandRadios(nodes []Node) {
	if s.MeshRadio() == "" {
		return
	}
	for i := range nodes {
		if nodes[i].ViaBridge == "" && nodes[i].ViaBridgeRadio == "" {
			nodes[i].Radio = ""
		}
	}
}

// annotateBridgeSegments fills in the display fields for nodes beyond a bridge
// and BLANKS their inherited radio.
//
// nodes.radio is copied from whichever observer heard the node. For a far-side
// node that observer is on this side of the bridge, so the value describes the
// listener and is simply wrong for the node — reporting it would state a
// falsehood with more confidence than reporting nothing. The operator-declared
// far-segment config replaces it, and is absent until they declare one.
//
// The bridge's own far end gets the declared config too, and for the same
// reason. It is not a MEMBER of the far segment — a bridge is not beyond itself
// — so ViaBridge stays empty and its page shows none of the "reached across a
// link" framing; but it does transmit over there, and with nothing on this side
// able to hear it, the operator's declaration is the only description of its PHY
// that exists. A value it was actually MEASURED on wins: a far-side receiver
// hearing it directly is evidence, and evidence outranks a declaration.
//
// ViaBridgeRadio being set is what marks a value as declared rather than
// measured, on both kinds of node — the UI reads it that way.
func (s *Store) annotateBridgeSegments(nodes []Node) error {
	// Cheap in-memory gate: no sanctioned bridge, nothing to annotate, and no
	// query. This runs on every ListNodes, which every client polls.
	s.blockMu.RLock()
	known := len(s.knownBridges)
	s.blockMu.RUnlock()
	if known == 0 {
		return nil
	}
	links, err := s.KnownBridgeLinks()
	if err != nil {
		return err
	}
	// Keyed by the bridge's identity, which is what via_bridge stores — not by
	// either end, whose labelling is a separate question (see BridgeLink).
	byKey := make(map[string]BridgeLink, len(links))
	for _, l := range links {
		byKey[l.Key] = l
	}
	byFarEnd := make(map[string]BridgeLink, len(links))
	for _, l := range links {
		byFarEnd[l.FarEnd()] = l
	}
	for i := range nodes {
		if key := nodes[i].ViaBridge; key != "" {
			l, ok := byKey[key]
			// A far-side node's stored radio is USUALLY a near-side receiver's
			// config, inherited before v0.15.1 from a relayed copy, and describes
			// the listener rather than the node — hence the blanket blanking this
			// used to do. But once a receiver sits on the far segment, the same
			// column can hold a genuine measurement of that segment, and blanking
			// it threw away the only real evidence we have.
			//
			// The two cases are told apart by the value itself: a config naming
			// the FAR segment cannot have come from a near-side receiver, because
			// nothing on this side transmits or demodulates over there. Compared
			// numerically — 909.0 and 909.000 are one channel.
			if ok && l.PeerRadio != "" && radio.SameSegmentString(nodes[i].Radio, l.PeerRadio) {
				nodes[i].ViaBridgeName = l.Name
				// ViaBridgeRadio deliberately left empty: this value was measured,
				// so it must not carry the "declared" marker.
				continue
			}
			nodes[i].Radio = ""
			if ok {
				// The bridge's own name, not an end's: the callout reads "reaches
				// the network through the X link", and the link is the pair.
				nodes[i].ViaBridgeName = l.Name
				nodes[i].ViaBridgeRadio = l.PeerRadio
			}
			continue
		}
		// A bridge's far end describes itself with the declared config, but only
		// while nothing has measured it.
		if l, ok := byFarEnd[strings.ToUpper(nodes[i].PublicKey)]; ok && nodes[i].Radio == "" {
			nodes[i].ViaBridgeRadio = l.PeerRadio
		}
	}
	return nil
}

// Stats returns counts and the most recent packet time.
func (s *Store) Stats() (Stats, error) {
	var st Stats
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM nodes`).Scan(&st.Nodes); err != nil {
		return st, err
	}
	// Retired observers are excluded so this agrees with the observers page,
	// which lists only the active ones.
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM observers`).Scan(&st.Observers); err != nil {
		return st, err
	}
	// The total comes from the in-memory counter: COUNT(*) over the whole
	// table took 1.1 s on prod and the Overview polls this every 5 s per tab.
	// The newest packet time is one step down the received_at index.
	st.Observations = int(s.obsCount.Load())
	st.DBBytes = s.DBBytes()
	var last string
	err := s.db.QueryRow(`SELECT received_at FROM observations ORDER BY received_at DESC LIMIT 1`).Scan(&last)
	if err != nil && err != sql.ErrNoRows {
		return st, err
	}
	st.LastPacketAt = last
	return st, nil
}

// Observer is a row from the observers table. Latitude/Longitude are resolved
// by matching the observer's public key to an advertised node, when available.
type Observer struct {
	// ID is the observer's stable identity — its public key (or, for rows that
	// never carried one, its name). Use Name for anything shown to a person.
	ID string `json:"id"`
	// Name is the operator-chosen label. It changes freely and identifies nothing.
	Name         string          `json:"name,omitempty"`
	Region       string          `json:"region"`
	PublicKey    string          `json:"publicKey,omitempty"`
	Latitude     *float64        `json:"latitude,omitempty"`
	Longitude    *float64        `json:"longitude,omitempty"`
	FirstSeen    string          `json:"firstSeen"`
	LastSeen     string          `json:"lastSeen"`
	PacketCount  int             `json:"packetCount"`
	Status       *ObserverStatus `json:"status,omitempty"`
	LastStatusAt string          `json:"lastStatusAt,omitempty"`
	// StandbySince is set while an observer is connected but having its packets
	// discarded at ingest. It does NOT hide the observer — staying visible is the
	// point, so the operator can see the stand-down.
	StandbySince string `json:"standbySince,omitempty"`
	// JWTAuthAt is the last time this observer authenticated to the broker with a
	// token signed by its own node key. Empty means it never has — i.e. it is
	// still publishing to the anonymous broker.
	JWTAuthAt string `json:"jwtAuthAt,omitempty"`
	// StandbyDropped counts packets discarded since this daemon started (see
	// Store.StandbyDropped). Only meaningful while StandbySince is set.
	StandbyDropped int64 `json:"standbyDropped,omitempty"`
	// Radio is the receiver's own "freq,bw,sf,cr", from its latest /status and
	// normalized to kHz on write. This is what segment detection sorts observers
	// by: a receiver reporting the far side's channel can hear that segment
	// directly, so its zero-hop sightings prove membership rather than refuting
	// it. Empty when the observer has never reported one.
	Radio string `json:"radio,omitempty"`
	// RadioQuarantinedAt is set while this observer's packets are being dropped
	// because the preset it reports is not one this mesh runs (config
	// observerRadios). Like standby it does NOT hide the observer: staying
	// visible, with the offending preset alongside, is the only way the operator
	// can see what is wrong and tell its owner.
	RadioQuarantinedAt string `json:"radioQuarantinedAt,omitempty"`
	// RadioQuarantineRadio is the preset that failed, kept separately from Radio
	// so the reason survives even if the observer later stops reporting one.
	RadioQuarantineRadio string `json:"radioQuarantineRadio,omitempty"`
	// RadioQuarantineDropped counts packets refused since this daemon started.
	RadioQuarantineDropped int64 `json:"radioQuarantineDropped,omitempty"`
	// RadioQuarantineReason is "preset" when the observer reported a config this
	// mesh does not run, or "no-status" when it published packets for the whole
	// grace period without ever saying what radio it was on. The second is not a
	// wrong answer but no answer, and it is the one worth chasing.
	RadioQuarantineReason string `json:"radioQuarantineReason,omitempty"`
	// Reporting is true when the observer was heard within ObserverFreshWindow,
	// judged by THIS server's clock. The page used to work it out in the browser
	// against the viewer's own clock, so a device running an hour fast (missed
	// DST change, wrong time zone) saw every observer as Silent.
	Reporting bool `json:"reporting"`
}

// ObserverFreshWindow is how recently an observer must have been heard to
// count as reporting.
const ObserverFreshWindow = 5 * time.Minute

// observerReporting reports whether lastSeen falls within ObserverFreshWindow
// of now. An unparseable or empty timestamp is not reporting.
func observerReporting(lastSeen string, now time.Time) bool {
	t, err := time.Parse(time.RFC3339Nano, lastSeen)
	if err != nil {
		return false
	}
	return now.Sub(t) < ObserverFreshWindow
}

// ObserverStatus is an observer's latest self-reported device telemetry, parsed
// from its /status message (radio config + battery/uptime/noise/airtime/errors).
type ObserverStatus struct {
	State           string   `json:"state,omitempty"` // online | offline
	Radio           string   `json:"radio,omitempty"` // raw "freq,bw,sf,cr"
	FreqMHz         *float64 `json:"freqMhz,omitempty"`
	BandwidthKHz    *float64 `json:"bandwidthKhz,omitempty"`
	SpreadingFactor *int     `json:"spreadingFactor,omitempty"`
	CodingRate      *int     `json:"codingRate,omitempty"`
	Model           string   `json:"model,omitempty"`
	Firmware        string   `json:"firmware,omitempty"`
	ClientVersion   string   `json:"clientVersion,omitempty"`
	BatteryMV       *int     `json:"batteryMv,omitempty"`
	UptimeSecs      *int64   `json:"uptimeSecs,omitempty"`
	NoiseFloor      *float64 `json:"noiseFloor,omitempty"`
	TxAirSecs       *float64 `json:"txAirSecs,omitempty"`
	RxAirSecs       *float64 `json:"rxAirSecs,omitempty"`
	RecvErrors      *int     `json:"recvErrors,omitempty"`
	QueueLen        *int     `json:"queueLen,omitempty"`
}

// ListObservers returns every known observer, most recently active first, with a
// location joined from the nodes table when the observer's key has advertised.
//
// There is no hidden set. Observer retirement was removed in v0.9.9: an observer
// is in service, on standby (visible, badged, packets discarded), or deleted.
// A receiver that simply goes quiet is swept by DeleteStaleObservers and returns
// on its next packet, which is what retirement was really being used for.
func (s *Store) ListObservers() ([]Observer, error) {
	return s.listObservers()
}

func (s *Store) listObservers() ([]Observer, error) {
	rows, err := s.db.Query(`
		SELECT o.id, COALESCE(o.name,''), COALESCE(o.region,''), COALESCE(o.pubkey,''),
		       n.latitude, n.longitude, o.first_seen, o.last_seen, o.packet_count,
		       o.status_json, COALESCE(o.last_status_at,''),
		       COALESCE(o.standby_since,''), COALESCE(o.jwt_auth_at,''),
		       COALESCE(o.radio,''),
		       COALESCE(o.radio_quarantined_at,''), COALESCE(o.radio_quarantine_radio,''),
		       COALESCE(o.radio_quarantine_reason,'')
		FROM observers o
		LEFT JOIN nodes n ON n.pubkey = o.pubkey
		ORDER BY o.last_seen DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Observer{}
	for rows.Next() {
		var o Observer
		var statusJSON *string
		if err := rows.Scan(&o.ID, &o.Name, &o.Region, &o.PublicKey,
			&o.Latitude, &o.Longitude, &o.FirstSeen, &o.LastSeen, &o.PacketCount,
			&statusJSON, &o.LastStatusAt, &o.StandbySince, &o.JWTAuthAt,
			&o.Radio, &o.RadioQuarantinedAt, &o.RadioQuarantineRadio,
			&o.RadioQuarantineReason); err != nil {
			return nil, err
		}
		if statusJSON != nil && *statusJSON != "" {
			var st ObserverStatus
			if json.Unmarshal([]byte(*statusJSON), &st) == nil {
				// The blob is stored verbatim as it arrived, so its radio string
				// still carries whatever spelling the device sent. The column is
				// normalized; prefer it, or one channel reads as two again in
				// anything that groups on this field.
				if o.Radio != "" {
					st.Radio = o.Radio
				}
				o.Status = &st
			}
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Discard counts live in memory, so they are joined in after the query.
	dropped := s.StandbyDropped()
	refused := s.RadioQuarantineDropped()
	now := time.Now()
	for i := range out {
		out[i].Reporting = observerReporting(out[i].LastSeen, now)
		if out[i].StandbySince != "" {
			out[i].StandbyDropped = dropped[out[i].ID]
		}
		if out[i].RadioQuarantinedAt != "" {
			out[i].RadioQuarantineDropped = refused[out[i].ID]
		}
	}
	return out, nil
}

// RecentObservation is a lightweight view of a recent packet sighting.
type RecentObservation struct {
	MessageHash string   `json:"messageHash"`
	RouteType   string   `json:"routeType"`
	PayloadType string   `json:"payloadType"`
	PathHops    int      `json:"pathHops"`
	ObserverID  string   `json:"observerId,omitempty"`
	Region      string   `json:"region,omitempty"`
	SNR         *float64 `json:"snr,omitempty"`
	RSSI        *float64 `json:"rssi,omitempty"`
	ReceivedAt  string   `json:"receivedAt"`
}

// RecentObservations returns the most recent observations, newest first.
func (s *Store) RecentObservations(limit int) ([]RecentObservation, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`
		SELECT message_hash, route_type, payload_type, path_hops,
		       COALESCE(observer_id,''), COALESCE(region,''), snr, rssi, received_at
		FROM observations
		ORDER BY id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []RecentObservation{}
	for rows.Next() {
		var o RecentObservation
		if err := rows.Scan(&o.MessageHash, &o.RouteType, &o.PayloadType, &o.PathHops,
			&o.ObserverID, &o.Region, &o.SNR, &o.RSSI, &o.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// RawObservation carries the stored raw packet hex plus reception envelope,
// for callers that re-decode history into the full live-event shape.
type RawObservation struct {
	RawHex     string
	ObserverID string
	Region     string
	SNR        *float64
	RSSI       *float64
	ReceivedAt string // stored RFC3339Nano UTC string
}

// RawWindow returns raw observations received at or after sinceISO, newest
// first, capped at max. Like RecentRaw but allows a larger cap for analytics
// passes (which decode the whole window).
func (s *Store) RawWindow(sinceISO string, max int) ([]RawObservation, error) {
	if max <= 0 || max > 500000 {
		max = 200000
	}
	return s.rawSince(sinceISO, max)
}

// RawWindowEach streams raw observations received at or after sinceISO to fn,
// newest first, one time slice at a time, stopping after max rows.
//
// It exists for windows too big to read in one statement. The store has ONE
// connection, so a single 24h read (~280k rows) would hold it — blocking ingest
// and every page — for the whole read. Each slice is its own short indexed range
// query (SEARCH idx_obs_received, ~16 ms per hour of traffic), read fully and
// closed before fn runs, so the connection is free between slices and while the
// caller decodes. Returns the rows delivered.
//
// Slice bounds are whole seconds written with a fixed 9-digit fraction, so they
// sort correctly against the RFC3339Nano strings in received_at (which drop
// trailing zeros): every row falls in exactly one slice.
func (s *Store) RawWindowEach(sinceISO string, slice time.Duration, max int, fn func(RawObservation)) (int, error) {
	since, err := time.Parse(time.RFC3339Nano, sinceISO)
	if err != nil {
		return 0, fmt.Errorf("store: RawWindowEach since: %w", err)
	}
	if slice <= 0 {
		slice = time.Hour
	}
	const boundFmt = "2006-01-02T15:04:05.000000000Z"
	// Upper bound for the first (newest) slice: past any plausible row.
	hi := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	n := 0
	for n < max && hi.After(since) {
		lo := hi.Add(-slice)
		loStr := lo.Format(boundFmt)
		if !lo.After(since) {
			loStr = sinceISO // last slice: the caller's exact cutoff, as RawWindow uses it
		}
		rows, err := s.db.Query(`
			SELECT raw_hex, COALESCE(observer_id,''), COALESCE(region,''), snr, rssi, received_at
			FROM observations
			WHERE received_at >= ? AND received_at < ?
			ORDER BY received_at DESC
			LIMIT ?`, loStr, hi.Format(boundFmt), max-n)
		if err != nil {
			return n, err
		}
		chunk := []RawObservation{}
		for rows.Next() {
			var o RawObservation
			if err := rows.Scan(&o.RawHex, &o.ObserverID, &o.Region, &o.SNR, &o.RSSI, &o.ReceivedAt); err != nil {
				rows.Close()
				return n, err
			}
			chunk = append(chunk, o)
		}
		err = rows.Err()
		rows.Close() // release the connection before the caller's work
		if err != nil {
			return n, err
		}
		for _, o := range chunk {
			fn(o)
		}
		n += len(chunk)
		hi = lo
	}
	return n, nil
}

// RecentRaw returns raw observations received at or after sinceISO (an
// RFC3339Nano UTC string), newest first, capped at limit.
func (s *Store) RecentRaw(sinceISO string, limit int) ([]RawObservation, error) {
	if limit <= 0 || limit > 5000 {
		limit = 2000
	}
	return s.rawSince(sinceISO, limit)
}

// RawByHash returns every raw observation of ONE transmission (all observer
// copies sharing a message_hash), newest first. Backs the shareable per-packet
// deep link — re-opening a specific packet from a copied URL.
func (s *Store) RawByHash(hash string) ([]RawObservation, error) {
	rows, err := s.db.Query(`
		SELECT raw_hex, COALESCE(observer_id,''), COALESCE(region,''), snr, rssi, received_at
		FROM observations
		WHERE message_hash = ?
		ORDER BY received_at DESC
		LIMIT 500`, hash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RawObservation{}
	for rows.Next() {
		var o RawObservation
		if err := rows.Scan(&o.RawHex, &o.ObserverID, &o.Region, &o.SNR, &o.RSSI, &o.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// RecentGroupText returns one raw observation per distinct channel message
// (grouped by message_hash), newest first, for GroupText payloads received at
// or after sinceISO. Collapsing the ~N observer copies of each transmission
// keeps a long (24h) channel-history window compact — the channel reader dedups
// by message hash anyway, so it only needs one copy of each.
const recentGroupTextSQL = `
		SELECT raw_hex, COALESCE(observer_id,''), COALESCE(region,''), snr, rssi, received_at, MAX(id)
		FROM observations
		WHERE payload_type = 'GroupText' AND received_at >= ?
		GROUP BY +message_hash
		ORDER BY MAX(id) DESC
		LIMIT ?`

func (s *Store) RecentGroupText(sinceISO string, limit int) ([]RawObservation, error) {
	if limit <= 0 || limit > 20000 {
		limit = 10000
	}
	// ⚠ GROUP BY +message_hash — the unary + is load-bearing. Plain
	// `GROUP BY message_hash` lets SQLite satisfy the grouping by walking
	// idx_obs_hash, i.e. `SCAN observations` — every row in the table, on the
	// single connection, for an anonymous request. The + hides that index from
	// the grouping, so the window is read via idx_obs_received and grouped in a
	// temp b-tree. Pinned by TestRecentGroupTextUsesWindowIndex.
	rows, err := s.db.Query(recentGroupTextSQL, sinceISO, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []RawObservation{}
	for rows.Next() {
		var o RawObservation
		var id int64 // MAX(id): drives newest-per-hash ordering, not returned
		if err := rows.Scan(&o.RawHex, &o.ObserverID, &o.Region, &o.SNR, &o.RSSI, &o.ReceivedAt, &id); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// rawSince runs the shared "raw observations since a timestamp, newest first"
// query used by both RawWindow and RecentRaw.
//
// ⚠ ORDER BY received_at, NOT id — do not "simplify" this back.
// The window is selected on received_at, which is indexed (idx_obs_received).
// Ordering by id instead made SQLite abandon that index and plan a full
// `SCAN observations` — every row in the table, raw_hex included, to return the
// ~105k in the window. At 4.27M rows that scan took longer than the 90s analytics
// interval it feeds, so the recompute ran essentially continuously, and because
// the pool is pinned to one connection (see Open) it held that connection the
// whole time: the site sat at 10-90s per request with a core pegged.
//
// Ordering by the same column the window filters on lets SQLite seek into the
// index and read only the window: `SEARCH observations USING INDEX
// idx_obs_received (received_at>?)`. Verified against a 3.7M-row copy as an
// identical result set in an identical order (0 of 105,045 positions differed —
// id and received_at agree because ingest only ever appends), for 105k rows read
// instead of 3.7M.
func (s *Store) rawSince(sinceISO string, limit int) ([]RawObservation, error) {
	rows, err := s.db.Query(`
		SELECT raw_hex, COALESCE(observer_id,''), COALESCE(region,''), snr, rssi, received_at
		FROM observations
		WHERE received_at >= ?
		ORDER BY received_at DESC
		LIMIT ?`, sinceISO, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []RawObservation{}
	for rows.Next() {
		var o RawObservation
		if err := rows.Scan(&o.RawHex, &o.ObserverID, &o.Region, &o.SNR, &o.RSSI, &o.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// RelayHopPrefixesSince returns the set of distinct relay-hop identifiers
// (uppercase hex, as they appear in packet paths) seen in any multi-hop
// observation since sinceISO. It's used by the node-retention sweep to detect a
// node that stopped advertising but is still relaying traffic within the window
// — the hop identifier is the relay's hash-ID prefix (1/2/3 bytes), so a node
// whose pubkey starts with one of these prefixes was relaying. Zero-hop packets
// carry no relay hops and are skipped (path_hops = 0), which also keeps the scan
// cheap since most adverts are zero-hop.
//
// Only FLOOD paths count: RelayPath returns nothing for a direct packet, whose
// path is the route still to go rather than the relays that carried it.
func (s *Store) RelayHopPrefixesSince(sinceISO string) (map[string]bool, error) {
	// ⚠ The retention window is days of traffic (~800k rows on prod). Reading
	// and decoding it in ONE query held the single DB connection for the whole
	// pass and froze the site. Walk it an hour at a time instead — each window
	// is an index range on received_at — copy the rows out, release the
	// connection, then decode.
	since, err := time.Parse(time.RFC3339Nano, sinceISO)
	if err != nil {
		return nil, fmt.Errorf("store: relay hop scan: bad since %q: %w", sinceISO, err)
	}
	set := make(map[string]bool)
	end := time.Now().UTC().Add(time.Minute) // include rows stamped a little ahead
	for from := since.UTC(); from.Before(end); from = from.Add(relayScanWindow) {
		to := from.Add(relayScanWindow)
		raws, err := s.relayRawsBetween(from.Format(time.RFC3339Nano), to.Format(time.RFC3339Nano))
		if err != nil {
			return nil, err
		}
		for _, raw := range raws {
			pkt, err := meshcore.DecodeHex(raw)
			if err != nil || pkt == nil {
				continue
			}
			for _, hop := range pkt.RelayPath() {
				if hop != "" {
					set[strings.ToUpper(hop)] = true
				}
			}
		}
	}
	return set, nil
}

// relayScanWindow is the slice of time RelayHopPrefixesSince reads per query.
const relayScanWindow = time.Hour

// relayRawsBetween returns the raw packets of relayed observations received in
// [from, to). Rows are copied out so the connection is free before decoding.
func (s *Store) relayRawsBetween(from, to string) ([]string, error) {
	rows, err := s.db.Query(`SELECT raw_hex FROM observations
		WHERE received_at >= ? AND received_at < ? AND path_hops > 0`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, rows.Err()
}

// NeedsAdvertTxBackfill reports whether the advert_tx_count column was just added
// on this open and should be seeded from history.
func (s *Store) NeedsAdvertTxBackfill() bool { return s.needAdvertTxBackfill }

// AdvertObservationsChrono returns every stored advert observation's raw hex and
// reception time, oldest first — for the one-time backfill of advert_tx_count.
func (s *Store) AdvertObservationsChrono() ([]RawObservation, error) {
	rows, err := s.db.Query(`
		SELECT raw_hex, received_at
		FROM observations
		WHERE payload_type = 'Advert'
		ORDER BY received_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RawObservation{}
	for rows.Next() {
		var o RawObservation
		if err := rows.Scan(&o.RawHex, &o.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// AdvertObservationsSince returns FLOOD advert observations received at or after
// sinceISO, oldest first, with raw hex and reception time — for the periodic
// hash-size consensus vote. Only flood adverts carry the originator's configured
// hash size; zero-hop (direct) adverts always encode size 1, so they're filtered
// out here. Scanning only those rows in a bounded window keeps a wide (multi-day)
// pass cheap versus decoding every stored packet.
func (s *Store) AdvertObservationsSince(sinceISO string) ([]RawObservation, error) {
	rows, err := s.db.Query(`
		SELECT raw_hex, received_at
		FROM observations
		WHERE payload_type = 'Advert'
		  AND route_type IN ('Flood', 'TransportFlood')
		  AND received_at >= ?
		ORDER BY received_at ASC`, sinceISO)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RawObservation{}
	for rows.Next() {
		var o RawObservation
		if err := rows.Scan(&o.RawHex, &o.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// SetAdvertTxCounts bulk-updates per-node advert transmission counts (keyed by
// pubkey) in a single transaction.
func (s *Store) SetAdvertTxCounts(counts map[string]int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`UPDATE nodes SET advert_tx_count = ? WHERE pubkey = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for k, v := range counts {
		if _, err := stmt.Exec(v, k); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetHashSizes bulk-updates per-node hash sizes (keyed by pubkey) in a single
// transaction. Used by the periodic consensus correction to repair a stored
// hash size that a corrupt advert (flipped path-length byte) flipped at ingest.
func (s *Store) SetHashSizes(sizes map[string]int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Never override an owner's manual pin: the consensus only writes 'auto' rows.
	stmt, err := tx.Prepare(`UPDATE nodes SET hash_size = ? WHERE pubkey = ? AND hash_size_source != 'manual'`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for k, v := range sizes {
		if _, err := stmt.Exec(v, k); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetHashSizeManual pins a node's hash size to an owner-chosen value and marks it
// manual, so the consensus vote stops touching it. Caller must have verified the
// requester owns the node.
func (s *Store) SetHashSizeManual(pubkey string, size int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`UPDATE nodes SET hash_size = ?, hash_size_source = 'manual' WHERE UPPER(pubkey) = UPPER(?)`,
		size, pubkey)
	return err
}

// ClearHashSizeManual returns a node to auto-detection. The stored value is left
// as-is until the next consensus pass produces a confident verdict.
func (s *Store) ClearHashSizeManual(pubkey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`UPDATE nodes SET hash_size_source = 'auto' WHERE UPPER(pubkey) = UPPER(?)`,
		pubkey)
	return err
}

// ObserverNames maps each observer's stable id (its public key) to the friendly
// label to show for it. Observations store the id, so anything presenting an
// observer to a person resolves the label through this.
func (s *Store) ObserverNames() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(NULLIF(name,''), id) FROM observers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// ObserverLastSeen maps each observer's id (its node's public key) to the last
// time it reported a packet or a live status. A retained status replayed by the
// broker does not move it (see UpdateObserverStatusIfPresent), so it is a real
// sign the device is up. Small (one row per observer).
func (s *Store) ObserverLastSeen() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(last_seen,'') FROM observers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, seen string
		if err := rows.Scan(&id, &seen); err != nil {
			return nil, err
		}
		out[id] = seen
	}
	return out, rows.Err()
}

// pruneBatchSize and prunePause bound PruneObservationsBefore: each batch is
// one short write transaction, and the pause lets ingest and page requests use
// the single connection between batches.
const (
	pruneBatchSize = 5000
	prunePause     = 50 * time.Millisecond
)

// PruneObservationsBefore deletes observations received before cutoff, oldest
// first, pruneBatchSize at a time, releasing the lock and connection between
// batches. A single DELETE over millions of rows would hold the only DB
// connection for minutes and freeze the site (see purgeTargets). Returns the
// number of rows deleted; stops early (keeping what it did) if ctx is cancelled.
func (s *Store) PruneObservationsBefore(ctx context.Context, cutoff string) (int64, error) {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, nil
		}
		s.mu.Lock()
		res, err := s.db.Exec(`DELETE FROM obs WHERE id IN (
			SELECT id FROM obs WHERE received_at < ? ORDER BY received_at LIMIT ?)`,
			cutoff, pruneBatchSize)
		s.mu.Unlock()
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		s.obsCount.Add(-n)
		if n < pruneBatchSize {
			s.gcPacketsAfterPrune(ctx)
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, nil
		case <-time.After(prunePause):
		}
	}
}

// RawRow is a stored observation's id, raw packet and reception time, for
// passes that walk the table forward by id (see RawAfterID).
type RawRow struct {
	ID         int64
	RawHex     string
	ReceivedAt string
	ObserverID string
	Region     string
	SNR        *float64
	RSSI       *float64
}

// RawAfterID returns up to limit observations with id > afterID, in id order.
// A rowid range — cheap at any table size — so callers can page forward a
// batch at a time and release the connection between batches.
func (s *Store) RawAfterID(afterID int64, limit int) ([]RawRow, error) {
	rows, err := s.db.Query(`SELECT id, raw_hex, received_at, COALESCE(observer_id,''), COALESCE(region,''), snr, rssi
		FROM observations WHERE id > ? ORDER BY id LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RawRow
	for rows.Next() {
		var r RawRow
		if err := rows.Scan(&r.ID, &r.RawHex, &r.ReceivedAt, &r.ObserverID, &r.Region, &r.SNR, &r.RSSI); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MaxObservationID returns the highest observation id (0 when empty) — the end
// of the rowid b-tree, so O(1).
func (s *Store) MaxObservationID() (int64, error) {
	var id sql.NullInt64
	if err := s.db.QueryRow(`SELECT MAX(id) FROM obs`).Scan(&id); err != nil {
		return 0, err
	}
	return id.Int64, nil
}

// RawBetween returns observations received in [from, to) with id <= maxID —
// an index range on received_at. Used to backfill a time window without
// assuming ids follow reception time (the holding pen stores packets late,
// with their original times).
func (s *Store) RawBetween(from, to string, maxID int64) ([]RawRow, error) {
	rows, err := s.db.Query(`SELECT id, raw_hex, received_at, COALESCE(observer_id,''), COALESCE(region,''), snr, rssi
		FROM observations WHERE received_at >= ? AND received_at < ? AND id <= ?`, from, to, maxID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RawRow
	for rows.Next() {
		var r RawRow
		if err := rows.Scan(&r.ID, &r.RawHex, &r.ReceivedAt, &r.ObserverID, &r.Region, &r.SNR, &r.RSSI); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RawWindowForObserver is RawWindow restricted to one observer's receptions —
// the received_at index range filtered by observer_id, so only that observer's
// packets come back to be decoded (the window itself reads in ~65 ms on prod;
// decoding every observer's packets was what cost ~1.8 s per observer page).
func (s *Store) RawWindowForObserver(sinceISO, observerID string, max int) ([]RawObservation, error) {
	rows, err := s.db.Query(`
		SELECT raw_hex, COALESCE(observer_id,''), COALESCE(region,''), snr, rssi, received_at
		FROM observations
		WHERE received_at >= ? AND observer_id = ?
		ORDER BY received_at DESC
		LIMIT ?`, sinceISO, observerID, max)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RawObservation{}
	for rows.Next() {
		var o RawObservation
		if err := rows.Scan(&o.RawHex, &o.ObserverID, &o.Region, &o.SNR, &o.RSSI, &o.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// Reception is one observer's arrival time for one transmission.
type Reception struct {
	MessageHash string
	ObserverID  string
	ReceivedAt  string
}

// ReceptionsOfObserverPackets returns every reception, by any observer and
// within the window, of the transmissions observerID heard in the window — the
// input to that observer's clock-skew estimate. Hash, observer and time only:
// nothing to decode. Uses idx_obs_hash per heard transmission.
func (s *Store) ReceptionsOfObserverPackets(sinceISO, observerID string) ([]Reception, error) {
	rows, err := s.db.Query(`
		SELECT o.message_hash, COALESCE(o.observer_id,''), o.received_at
		FROM observations o
		WHERE o.received_at >= ? AND o.message_hash IN (
			SELECT message_hash FROM observations WHERE received_at >= ? AND observer_id = ?)`,
		sinceISO, sinceISO, observerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reception
	for rows.Next() {
		var r Reception
		if err := rows.Scan(&r.MessageHash, &r.ObserverID, &r.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
