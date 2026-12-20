package analytics

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
	"github.com/jjkroell/ridgeline/internal/store"
)

// RepeatTracker finds packets that are transmitted again and again with
// identical bytes — a node stuck re-sending the same frame.
//
// Why it exists: on 2026-12-17 the NO Badges repeater was found sending the
// same zero-hop advert every 19–43 s, in bursts lasting hours, since early
// November. Every repeater and every analysis tool dropped the copies as
// duplicates, because a byte-identical packet has the same message hash, so
// nothing noticed. The advert carried the firmware's default clock (2024-05-15),
// which is what a node sends at boot before its clock is set: the node was
// rebooting in a loop. The 6,721 stored sightings were the only evidence.
//
// How it decides: by the SERVER's receive time only. Observer clocks cannot be
// used (several run hours off, some publish in batches up to 20 s late, some
// stamp whole seconds), and they are not needed — one transmission reaches a
// given observer as a cluster of copies within seconds, so the same bytes
// arriving at that observer again after a quiet gap mean a new transmission.
//
// Two rules, tuned on 6.5 days of dev data (95,973 packets):
//   - rapid: one observer hears it in >= repeatRapidMin separate clusters
//     (gap > repeatClusterGap) within an hour. Normal floods peak at 5 (a
//     multi-hop flood whose copies straggle in); NO Badges reached 124.
//   - recurring: it comes back >= repeatReturnMin times in 24 h with at least
//     repeatReturnGap between returns, from any observer. Only 8 packets did:
//     encrypted direct messages and their acks re-sent every 1–2 h for a week.
//
// Everything lives in memory and is fed as observations are stored, so it costs
// no database reads beyond a one-off backfill at startup — one slow query on
// the single DB connection stalls the whole site.
type RepeatTracker struct {
	mu     sync.Mutex
	hashes map[string]*repeatHash
	// cand holds hashes whose sightings already span more than repeatSpanMin —
	// the only ones worth evaluating. Nearly every packet never gets here.
	cand     map[string]bool
	obsIndex map[string]uint32
	obsIDs   []string
	obsNames []string

	// last is the most recent evaluation, served to the API; floodReq the
	// senders making too many flood requests (see flood_requests.go).
	last      []Repeat
	floodReq  []FloodRequester
	evaluated time.Time
	ready     bool
	// flagged remembers the kind each listed packet was flagged as. A flag
	// sticks until the packet has gone 24 h unheard (it is then pruned): a
	// packet re-sent every 1–2 h drifts above and below the 24 h threshold as
	// the window slides, and without this it would be listed and logged anew
	// each time. OnFlag fires on the first flag and on a rise to "rapid".
	flagged map[string]string

	// OnFlag, if set, is called (outside the lock) when a packet first meets a
	// rule. Used for a log line.
	OnFlag func(Repeat)
}

type sighting struct {
	at  int64 // server receive time, unix milliseconds
	obs uint32
}

type repeatHash struct {
	meta repeatMeta
	s    []sighting // sorted by at
}

type repeatMeta struct {
	payloadType, routeType string
	hops                   int
	nodeKey, nodeName      string
	advertAt               int64 // advert's own timestamp, unix seconds
	src, dst               string
	bytes                  int // on-air length, for the channel time it costs
}

// Tuning. See the type comment for where the numbers come from.
const (
	repeatClusterGap = 15 * time.Second
	repeatRapidMin   = 8
	repeatReturnGap  = 10 * time.Minute
	repeatReturnMin  = 6
	repeatKeep       = 24 * time.Hour
	repeatSpanMin    = 2 * time.Minute
	// repeatActive: still being heard, as opposed to a finished burst kept for
	// the 24 h record.
	repeatActive = 15 * time.Minute
	// repeatMaxPerHash bounds a runaway: NO Badges at its worst was ~500
	// sightings an hour across four observers.
	repeatMaxPerHash = 20000
	// clockUnsetAge: an advert stamped this far before it was heard was sent
	// with the clock not set — at boot, before a time sync.
	clockUnsetAge = 30 * 24 * time.Hour
)

// Repeat is one packet found re-sent with identical bytes.
type Repeat struct {
	Hash        string `json:"hash"`
	PayloadType string `json:"payloadType"`
	RouteType   string `json:"routeType"`
	// Kind is "rapid" (many times an hour) or "recurring" (keeps coming back
	// over the day).
	Kind string `json:"kind"`
	// Active: heard within the last 15 minutes.
	Active bool `json:"active"`
	// PerHour is the most separate transmissions one observer heard in the
	// last hour; MaxPerHour the most in any hour of the last 24.
	PerHour    int `json:"perHour"`
	MaxPerHour int `json:"maxPerHour"`
	// Returns counts comebacks at least 10 minutes apart over 24 h.
	Returns int `json:"returns"`
	// Transmissions estimates the total re-sends over 24 h: the best single
	// observer's cluster count.
	Transmissions int `json:"transmissions"`
	// IntervalSec is the median gap between transmissions at that observer.
	// A loop is irregular — NO Badges: median 32 s, mean 53 s, with minutes of
	// quiet between runs — so for the rate, use Transmissions over the span
	// (FirstSeen→LastSeen) and MaxPerHour, not this.
	IntervalSec float64   `json:"intervalSec"`
	FirstSeen   time.Time `json:"firstSeen"`
	LastSeen    time.Time `json:"lastSeen"`
	// Hops on the most recent sighting; 0 means the sender is within direct
	// radio range of that observer.
	Hops int `json:"hops"`
	// Bytes is the packet's length on air (header, path and payload), for the
	// channel time each copy costs.
	Bytes int `json:"bytes"`

	// For adverts: the node and the timestamp the advert itself carries.
	NodeKey  string     `json:"nodeKey,omitempty"`
	NodeName string     `json:"nodeName,omitempty"`
	AdvertAt *time.Time `json:"advertAt,omitempty"`
	// ClockUnset: the advert's own time is long before it was heard — the
	// node's clock was not set when it sent it, which is what a node does at
	// boot. A rapidly repeating advert with an unset clock is a reboot loop.
	ClockUnset bool `json:"clockUnset,omitempty"`
	// For direct messages: first byte of the sender's and recipient's keys.
	SourceHash string `json:"sourceHash,omitempty"`
	DestHash   string `json:"destHash,omitempty"`

	// PeriodSec: the packet keeps to a fixed schedule — every burst lands on a
	// whole multiple of this many seconds after the one before (0 when it
	// doesn't). MissedSlots counts the slots nobody heard, so an hourly sender
	// heard 10 times in 23 h reads "hourly, 13 missed" rather than "every 2.3 h".
	PeriodSec   int `json:"periodSec,omitempty"`
	MissedSlots int `json:"missedSlots,omitempty"`
	// AnswersHash (on an Ack) names the repeating message it acknowledges: the
	// ack follows that message within seconds, burst after burst. AckHash is
	// the reverse link on the message. The ack is then a symptom — the
	// recipient re-acknowledging a message it has forgotten it already saw.
	AnswersHash string `json:"answersHash,omitempty"`
	AckHash     string `json:"ackHash,omitempty"`

	Observers []RepeatObserver `json:"observers"`
	// SourceNodes / DestNodes (filled by the admin API, not the tracker) are
	// the known nodes whose key starts with SourceHash / DestHash.
	SourceNodes []KeyMatch `json:"sourceNodes,omitempty"`
	DestNodes   []KeyMatch `json:"destNodes,omitempty"`

	// bursts: transmission start times across all observers (unix ms), for
	// pairing acks with messages.
	bursts []int64
	// Claimed: the node has a verified owner on Ridgeline (filled by the API,
	// not the tracker) — so turning its map marker on or off emails them.
	Claimed bool `json:"claimed,omitempty"`
	// FixedAt: an admin marked the node fixed on the mesh health meter and it
	// has not repeated since (filled by the admin API; the panel hides these).
	FixedAt string `json:"fixedAt,omitempty"`
}

// KeyMatch is a known node whose public key starts with a packet's one-byte
// source or destination hash.
type KeyMatch struct {
	PublicKey string `json:"pubkey"`
	Name      string `json:"name,omitempty"`
	Role      string `json:"role,omitempty"`
	LastSeen  string `json:"lastSeen,omitempty"`
}

// RepeatObserver is one observer's view of a repeating packet.
type RepeatObserver struct {
	ID            string    `json:"id"`
	Name          string    `json:"name,omitempty"`
	Transmissions int       `json:"transmissions"` // clusters over 24 h
	LastSeen      time.Time `json:"lastSeen"`
}

// NewRepeatTracker returns an empty tracker.
func NewRepeatTracker() *RepeatTracker {
	return &RepeatTracker{hashes: map[string]*repeatHash{}, cand: map[string]bool{},
		obsIndex: map[string]uint32{}, flagged: map[string]string{}}
}

// Observe records one stored observation. Safe to call from several ingest
// goroutines. Order does not matter and a repeat of the same observation (same
// observer, same instant) is ignored, so the startup backfill may overlap the
// live feed and held packets may arrive late.
func (t *RepeatTracker) Observe(o store.Observation) {
	if o.Packet == nil {
		return
	}
	t.add(o.Packet, o.ObserverID, o.ObserverName, o.ReceivedAt)
}

func (t *RepeatTracker) add(p *meshcore.Packet, observerID, observerName string, at time.Time) {
	if p.MessageHash == "" || observerID == "" {
		return
	}
	ms := at.UnixMilli()
	t.mu.Lock()
	defer t.mu.Unlock()
	idx, ok := t.obsIndex[observerID]
	if !ok {
		idx = uint32(len(t.obsIDs))
		t.obsIndex[observerID] = idx
		t.obsIDs = append(t.obsIDs, observerID)
		t.obsNames = append(t.obsNames, "")
	}
	if observerName != "" {
		t.obsNames[idx] = observerName
	}
	h := t.hashes[p.MessageHash]
	if h == nil {
		h = &repeatHash{meta: metaOf(p)}
		t.hashes[p.MessageHash] = h
	}
	// Insert in time order; nearly always an append.
	i := sort.Search(len(h.s), func(i int) bool { return h.s[i].at > ms })
	for j := i - 1; j >= 0 && h.s[j].at == ms; j-- {
		if h.s[j].obs == idx {
			return // already have this one
		}
	}
	if i == len(h.s) {
		h.s = append(h.s, sighting{ms, idx})
		h.meta.hops = p.PathHopCount
	} else {
		h.s = append(h.s, sighting{})
		copy(h.s[i+1:], h.s[i:])
		h.s[i] = sighting{ms, idx}
	}
	if len(h.s) > repeatMaxPerHash {
		h.s = append(h.s[:0:0], h.s[len(h.s)-repeatMaxPerHash:]...)
	}
	if h.s[len(h.s)-1].at-h.s[0].at > repeatSpanMin.Milliseconds() {
		t.cand[p.MessageHash] = true
	}
}

func metaOf(p *meshcore.Packet) repeatMeta {
	m := repeatMeta{payloadType: p.PayloadType.String(), routeType: p.RouteType.String(), hops: p.PathHopCount,
		bytes: packetBytes(p)}
	if a := p.Advert; a != nil && a.SignatureValid {
		m.nodeKey = strings.ToUpper(a.PublicKey)
		m.nodeName = a.Name
		m.advertAt = int64(a.Timestamp)
	}
	var dm *meshcore.DirectMessage
	switch {
	case p.TextMessage != nil:
		dm = p.TextMessage
	case p.Request != nil:
		dm = p.Request
	case p.Response != nil:
		dm = p.Response
	}
	if dm != nil {
		m.src, m.dst = dm.SourceHash, dm.DestinationHash
	}
	return m
}

// packetBytes is a packet's length on air: header byte, transport codes if
// any, path-length byte, the path, and the payload.
func packetBytes(p *meshcore.Packet) int {
	n := 2 + p.PathHopCount*p.PathHashSize + len(p.PayloadRaw)/2
	if p.TransportCodes != nil {
		n += 4
	}
	return n
}

// Evaluate drops sightings older than 24 h, applies the rules and stores the
// result for Repeats/ForNode. Call it periodically.
func (t *RepeatTracker) Evaluate(now time.Time) {
	nowMs := now.UnixMilli()
	keepFrom := now.Add(-repeatKeep).UnixMilli()

	t.mu.Lock()
	var out, fresh []Repeat
	senders := map[string]*floodAcc{}
	hourAgo := now.Add(-time.Hour).UnixMilli()
	for hash, h := range t.hashes {
		// Prune.
		k := sort.Search(len(h.s), func(i int) bool { return h.s[i].at >= keepFrom })
		if k == len(h.s) {
			delete(t.hashes, hash)
			delete(t.cand, hash)
			delete(t.flagged, hash)
			continue
		}
		if k > 0 {
			h.s = append(h.s[:0:0], h.s[k:]...)
		}
		if isFloodRequest(h.meta) {
			a := senders[h.meta.src]
			if a == nil {
				a = &floodAcc{f: FloodRequester{SourceHash: h.meta.src}, dests: map[string]int{},
					obs: map[uint32]bool{}, copies: map[uint32]int{}}
				senders[h.meta.src] = a
			}
			a.add(h, hourAgo)
		}
		if !t.cand[hash] {
			continue
		}
		if h.s[len(h.s)-1].at-h.s[0].at <= repeatSpanMin.Milliseconds() && t.flagged[hash] == "" {
			delete(t.cand, hash)
			continue
		}
		r := t.judge(hash, h, nowMs)
		prev := t.flagged[hash]
		if r.Kind == "" || (prev == "rapid" && r.Kind != "rapid") {
			r.Kind = prev
		}
		if r.Kind == "" {
			continue
		}
		if r.Kind != prev {
			t.flagged[hash] = r.Kind
			fresh = append(fresh, r)
		}
		out = append(out, r)
	}
	pairAcks(out)
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Active != b.Active {
			return a.Active
		}
		if a.PerHour != b.PerHour {
			return a.PerHour > b.PerHour
		}
		if a.Transmissions != b.Transmissions {
			return a.Transmissions > b.Transmissions
		}
		return a.Hash < b.Hash
	})
	var flood []FloodRequester
	for _, a := range senders {
		if f := a.finish(now); f.Band != "" {
			flood = append(flood, f)
		}
	}
	sort.Slice(flood, func(i, j int) bool {
		a, b := flood[i], flood[j]
		if (a.Band == "red") != (b.Band == "red") {
			return a.Band == "red"
		}
		if a.PerHour != b.PerHour {
			return a.PerHour > b.PerHour
		}
		if a.Requests != b.Requests {
			return a.Requests > b.Requests
		}
		return a.SourceHash < b.SourceHash
	})
	t.last, t.floodReq, t.evaluated, t.ready = out, flood, now, true
	onFlag := t.OnFlag
	t.mu.Unlock()

	if onFlag != nil {
		for _, r := range fresh {
			onFlag(r)
		}
	}
}

// judge measures one hash and applies both rules; Kind is empty when neither
// holds. Caller holds the lock.
func (t *RepeatTracker) judge(hash string, h *repeatHash, nowMs int64) Repeat {
	gap := repeatClusterGap.Milliseconds()
	hourAgo := nowMs - time.Hour.Milliseconds()

	// Cluster starts per observer.
	starts := map[uint32][]int64{}
	lastAt := map[uint32]int64{}
	for _, s := range h.s {
		if prev, ok := lastAt[s.obs]; !ok || s.at-prev > gap {
			starts[s.obs] = append(starts[s.obs], s.at)
		}
		lastAt[s.obs] = s.at
	}

	r := Repeat{Hash: hash}
	var best []int64
	for obs, st := range starts {
		if len(st) > len(best) || (len(st) == len(best) && len(st) > 0 && st[len(st)-1] > best[len(best)-1]) {
			best = st
		}
		inHour := 0
		for i := len(st) - 1; i >= 0 && st[i] >= hourAgo; i-- {
			inHour++
		}
		r.PerHour = max(r.PerHour, inHour)
		r.MaxPerHour = max(r.MaxPerHour, maxInWindow(st, time.Hour.Milliseconds()))
		r.Observers = append(r.Observers, RepeatObserver{ID: t.obsIDs[obs], Name: t.obsNames[obs],
			Transmissions: len(st), LastSeen: time.UnixMilli(lastAt[obs]).UTC()})
	}
	r.Transmissions = len(best)
	if len(best) > 1 {
		gaps := make([]float64, 0, len(best)-1)
		for i := 1; i < len(best); i++ {
			gaps = append(gaps, float64(best[i]-best[i-1])/1000)
		}
		r.IntervalSec = median(gaps)
	}

	// Bursts across all observers (one transmission heard by several), and
	// whether they keep to a schedule.
	for i, s := range h.s {
		if i == 0 || s.at-h.s[i-1].at > gap {
			r.bursts = append(r.bursts, s.at)
		}
	}
	if p, missed, ok := schedule(r.bursts); ok {
		r.PeriodSec, r.MissedSlots = int(p/1000), missed
	}

	// Returns across all observers, 10 minutes apart.
	rg := repeatReturnGap.Milliseconds()
	var prev int64
	for i, s := range h.s {
		if i == 0 || s.at-prev > rg {
			r.Returns++
		}
		prev = s.at
	}
	r.Returns-- // the first hearing is not a return

	switch {
	case r.MaxPerHour >= repeatRapidMin:
		r.Kind = "rapid"
	case r.Returns >= repeatReturnMin:
		r.Kind = "recurring"
	}

	first, last := h.s[0].at, h.s[len(h.s)-1].at
	r.FirstSeen, r.LastSeen = time.UnixMilli(first).UTC(), time.UnixMilli(last).UTC()
	r.Active = nowMs-last <= repeatActive.Milliseconds()
	m := h.meta
	r.PayloadType, r.RouteType, r.Hops = m.payloadType, m.routeType, m.hops
	r.NodeKey, r.NodeName, r.SourceHash, r.DestHash = m.nodeKey, m.nodeName, m.src, m.dst
	r.Bytes = m.bytes
	if m.nodeKey != "" {
		at := time.Unix(m.advertAt, 0).UTC()
		r.AdvertAt = &at
		r.ClockUnset = time.UnixMilli(first).Sub(at) > clockUnsetAge
	}
	sort.Slice(r.Observers, func(i, j int) bool {
		if r.Observers[i].Transmissions != r.Observers[j].Transmissions {
			return r.Observers[i].Transmissions > r.Observers[j].Transmissions
		}
		return r.Observers[i].ID < r.Observers[j].ID
	})
	return r
}

// schedule finds a fixed period in burst times: the longest period P (at least
// repeatReturnGap) that puts at least 80% of the gaps, and 4 or more, on a whole
// multiple of P. The longest, because P/2 fits whatever P fits. Gaps shorter
// than repeatReturnGap are a retry within the same slot and are skipped.
// Returns P (ms) and the slots between bursts that nobody heard.
func schedule(bursts []int64) (period int64, missed int, ok bool) {
	minGap := repeatReturnGap.Milliseconds()
	var gaps []int64
	for i := 1; i < len(bursts); i++ {
		if g := bursts[i] - bursts[i-1]; g >= minGap {
			gaps = append(gaps, g)
		}
	}
	if len(gaps) < 4 {
		return 0, 0, false
	}
	fits := func(g, p int64) (int64, bool) {
		k := (g + p/2) / p
		if k < 1 {
			return 0, false
		}
		d := g - k*p
		if d < 0 {
			d = -d
		}
		tol := max(int64(60_000), g/50) // a minute, or 2% of a long gap
		return k, d <= tol
	}
	bestFit := 0
	for _, g := range gaps {
		for div := int64(1); div <= 6; div++ {
			p := g / div
			if p < minGap {
				break
			}
			// Refine to the average slot length over the gaps that fit.
			var sumG, sumK int64
			n := 0
			for _, x := range gaps {
				if k, f := fits(x, p); f {
					sumG, sumK, n = sumG+x, sumK+k, n+1
				}
			}
			if n == 0 {
				continue
			}
			p = sumG / sumK
			n, m := 0, 0
			for _, x := range gaps {
				if k, f := fits(x, p); f {
					n, m = n+1, m+int(k-1)
				}
			}
			if n > bestFit || (n == bestFit && p > period) {
				bestFit, period, missed = n, p, m
			}
		}
	}
	if bestFit < 4 || bestFit*5 < len(gaps)*4 {
		return 0, 0, false
	}
	return period, missed, true
}

// pairAcks links each repeating Ack to the repeating message it answers: in
// most of the ack's bursts (3 or more, and 60%), that message was heard in the
// 15 s before it. Both are re-sent together because the recipient, having
// forgotten the message, takes each copy as new and acknowledges it again.
func pairAcks(list []Repeat) {
	const before, after = int64(15_000), int64(2_000)
	for i := range list {
		ack := &list[i]
		if ack.PayloadType != "Ack" || len(ack.bursts) == 0 {
			continue
		}
		best, bestN := -1, 0
		for j := range list {
			m := &list[j]
			if j == i || m.PayloadType == "Ack" || m.PayloadType == "Advert" {
				continue
			}
			n := 0
			for _, b := range ack.bursts {
				k := sort.Search(len(m.bursts), func(x int) bool { return m.bursts[x] >= b-before })
				if k < len(m.bursts) && m.bursts[k] <= b+after {
					n++
				}
			}
			if n > bestN {
				best, bestN = j, n
			}
		}
		if best >= 0 && bestN >= 3 && bestN*5 >= len(ack.bursts)*3 {
			ack.AnswersHash = list[best].Hash
			list[best].AckHash = ack.Hash
		}
	}
}

// maxInWindow is the most entries of sorted ts inside any span of w.
func maxInWindow(ts []int64, w int64) int {
	best, j := 0, 0
	for i := range ts {
		for ts[i]-ts[j] > w {
			j++
		}
		best = max(best, i-j+1)
	}
	return best
}

// Repeats returns the latest evaluation (active first) and when it ran. ready
// is false until the startup backfill has finished, so an empty list then
// means "not known yet" rather than "none".
func (t *RepeatTracker) Repeats() (list []Repeat, at time.Time, ready bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Repeat(nil), t.last...), t.evaluated, t.ready
}

// ForNode returns the repeating adverts of one node.
func (t *RepeatTracker) ForNode(pubkey string) []Repeat {
	pubkey = strings.ToUpper(pubkey)
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []Repeat
	for _, r := range t.last {
		if r.NodeKey == pubkey {
			out = append(out, r)
		}
	}
	return out
}

// Backfill loads the last 24 h from the store, an hour per read with a pause
// between, so a restart does not forget a loop that is in progress. Rows up to
// the newest id at the start; anything newer arrives through Observe, and an
// overlap is harmless.
func (t *RepeatTracker) Backfill(ctx context.Context, st *store.Store, now time.Time) error {
	maxID, err := st.MaxObservationID()
	if err != nil {
		return err
	}
	end := now.Add(time.Minute)
	for from := now.Add(-repeatKeep).Truncate(time.Hour); from.Before(end); from = from.Add(time.Hour) {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, err := st.RawBetween(from.UTC().Format(time.RFC3339Nano), from.Add(time.Hour).UTC().Format(time.RFC3339Nano), maxID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			p, err := meshcore.DecodeHex(row.RawHex)
			if err != nil {
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, row.ReceivedAt)
			if err != nil {
				continue
			}
			t.add(p, row.ObserverID, "", at)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(activityPause):
		}
	}
	return nil
}
