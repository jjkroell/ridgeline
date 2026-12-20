package analytics

import (
	"sort"
	"time"
)

// Flood requests: one sender asking nodes for something (status, telemetry, a
// login) by flood, over and over. Each request is a new encrypted packet, so
// the repeat rules never see it; but every flood is relayed by every repeater
// that hears it, so one request costs the mesh ~100 transmissions.
//
// Why it exists: on 2026-12-19 another MQTT user asked why Ridgeline missed a
// sender with key byte EE (most likely AirwaveClown, a Victoria companion):
// 989 flood requests in 24 h to six repeaters, bursts of 2–4 tries every
// 15–20 min since at least mid-November, heard 95,611 times by 32 observers.
// The next busiest sender made 158 that day (~7 an hour).
//
// Tuned on 7 days of dev data (250 senders; median busiest hour: 2): four
// senders polled all week (A5, 0E, 34, EE: 250–1,150 a day each, busiest
// hours 70–91). People using an app by hand peak at 11–18 in one hour but
// make under 40 in a day, so a day's total is needed as well as a busy hour.
//
// A request names its sender by the first byte of its key only, so a sender is
// a byte with a shortlist of known nodes, not an identification.
//
// Worked out in RepeatTracker.Evaluate from the sightings it already holds:
// no extra memory or database reads.
const (
	// Flood requests from one sender byte in one hour.
	floodReqAmberHour = 12
	floodReqRedHour   = 24
	// ...and at least this many over the 24 h (2 an hour on average).
	floodReqMinDay = 48
)

// FloodRequester is one sender byte making flood requests.
type FloodRequester struct {
	SourceHash string `json:"sourceHash"`
	// Band, given at least floodReqMinDay in the 24 h: "red" (floodReqRedHour
	// or more in the last hour), "amber" (floodReqAmberHour or more in some
	// hour of the 24), or "" (normal).
	Band string `json:"band,omitempty"`
	// Active: a request within the last 15 minutes.
	Active bool `json:"active"`
	// Requests over 24 h, and the times they were heard in all (every relay,
	// at every observer).
	Requests int `json:"requests"`
	Heard    int `json:"heard"`
	// PerHour: requests in the last hour; MaxPerHour: the most in any hour of
	// the 24 (sliding hours back from now). Hourly: those 24, oldest first.
	PerHour    int   `json:"perHour"`
	MaxPerHour int   `json:"maxPerHour"`
	Hourly     []int `json:"hourly"`
	// CopiesLastHour: the most receptions of its requests one observer had in
	// the last hour — the channel time it costs where it is heard most.
	CopiesLastHour int `json:"copiesLastHour"`
	// Observers: how many observers heard its requests; MaxHops the furthest
	// one travelled.
	Observers int `json:"observers"`
	MaxHops   int `json:"maxHops"`
	// Bytes: a typical request's length on air.
	Bytes int `json:"bytes"`
	// Dests: who it asks (first byte of each key), busiest first.
	Dests     []FloodDest `json:"dests"`
	FirstSeen time.Time   `json:"firstSeen"`
	LastSeen  time.Time   `json:"lastSeen"`

	// SourceNodes (admin API) are the known nodes whose key starts with
	// SourceHash. FixedAt (admin API): marked fixed on the mesh health meter
	// and no longer busy since.
	SourceNodes []KeyMatch `json:"sourceNodes,omitempty"`
	FixedAt     string     `json:"fixedAt,omitempty"`

	// times: each request's first sighting, unix ms, sorted.
	times []int64
}

// FloodDest is one node a sender keeps asking.
type FloodDest struct {
	Hash      string     `json:"hash"`
	Requests  int        `json:"requests"`
	DestNodes []KeyMatch `json:"destNodes,omitempty"`
}

// BandSince is the band counting only requests after since (an admin's
// "fixed" mark): what the sender has done since it was dealt with.
func (f FloodRequester) BandSince(now, since time.Time) string {
	from := since.UnixMilli()
	i := sort.Search(len(f.times), func(i int) bool { return f.times[i] > from })
	last, peak := floodHours(f.times[i:], now)
	return floodBand(last, peak, len(f.times)-i)
}

// floodHours counts requests per sliding hour back from now: the last hour,
// and the busiest of the 24.
func floodHours(times []int64, now time.Time) (last, peak int) {
	h := floodHourly(times, now)
	for _, n := range h {
		peak = max(peak, n)
	}
	return h[len(h)-1], peak
}

func floodHourly(times []int64, now time.Time) []int {
	out := make([]int, 24)
	nowMs := now.UnixMilli()
	for _, t := range times {
		ago := int((nowMs - t) / time.Hour.Milliseconds())
		if ago >= 0 && ago < 24 {
			out[23-ago]++
		}
	}
	return out
}

func floodBand(last, peak, total int) string {
	switch {
	case total < floodReqMinDay:
		return ""
	case last >= floodReqRedHour:
		return "red"
	case peak >= floodReqAmberHour:
		return "amber"
	}
	return ""
}

// isFloodRequest: a Request (the encrypted kind, sender = one key byte) sent
// by flood.
func isFloodRequest(m repeatMeta) bool {
	return m.payloadType == "Request" && m.src != "" && (m.routeType == "Flood" || m.routeType == "TransportFlood")
}

// floodAcc gathers one sender's requests during Evaluate.
type floodAcc struct {
	f        FloodRequester
	dests    map[string]int
	obs      map[uint32]bool
	copies   map[uint32]int // last hour, per observer
	bytesSum int
}

func (a *floodAcc) add(h *repeatHash, hourAgo int64) {
	a.f.times = append(a.f.times, h.s[0].at)
	a.f.Requests++
	a.f.Heard += len(h.s)
	a.dests[h.meta.dst]++
	a.bytesSum += h.meta.bytes
	a.f.MaxHops = max(a.f.MaxHops, h.meta.hops)
	for _, s := range h.s {
		a.obs[s.obs] = true
		if s.at > hourAgo { // same edge as floodHourly
			a.copies[s.obs]++
		}
	}
}

func (a *floodAcc) finish(now time.Time) FloodRequester {
	f := a.f
	sort.Slice(f.times, func(i, j int) bool { return f.times[i] < f.times[j] })
	f.Hourly = floodHourly(f.times, now)
	f.PerHour, f.MaxPerHour = floodHours(f.times, now)
	f.Band = floodBand(f.PerHour, f.MaxPerHour, f.Requests)
	f.FirstSeen = time.UnixMilli(f.times[0]).UTC()
	f.LastSeen = time.UnixMilli(f.times[len(f.times)-1]).UTC()
	f.Active = now.Sub(f.LastSeen) <= repeatActive
	f.Observers = len(a.obs)
	for _, n := range a.copies {
		f.CopiesLastHour = max(f.CopiesLastHour, n)
	}
	f.Bytes = a.bytesSum / max(1, f.Requests)
	for d, n := range a.dests {
		f.Dests = append(f.Dests, FloodDest{Hash: d, Requests: n})
	}
	sort.Slice(f.Dests, func(i, j int) bool {
		if f.Dests[i].Requests != f.Dests[j].Requests {
			return f.Dests[i].Requests > f.Dests[j].Requests
		}
		return f.Dests[i].Hash < f.Dests[j].Hash
	})
	return f
}

// FloodRequesters returns the senders that met a flood-request rule in the
// last 24 h (red first, then busiest), from the latest evaluation.
func (t *RepeatTracker) FloodRequesters() []FloodRequester {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]FloodRequester, len(t.floodReq))
	for i, f := range t.floodReq {
		f.Dests = append([]FloodDest(nil), f.Dests...)
		out[i] = f
	}
	return out
}
