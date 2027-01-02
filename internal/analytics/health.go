package analytics

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jjkroell/ridgeline/internal/store"
)

// Mesh health meter: one 0–100 score with traffic-light bands, and the devices
// that are actively hurting the mesh, each with a plain-words cause.
//
// What counts as "hurting", and why only these. Tuned 2026-12-18 on a copy of
// the dev database (7 days, 4.1M receptions):
//   - Re-sending one packet with identical bytes (RepeatTracker, "rapid"): a
//     node stuck in a loop, usually rebooting. NO Badges did ~70 an hour.
//   - Advertising far too often. Over that week no node sent more than 8 flood
//     adverts a day or 3 in an hour; MeshCore's own minimum flood interval is
//     3 h. The bar is set at several times the busiest normal node.
//   - Flood requests far too often (added 2026-12-19, see flood_requests.go):
//     a sender polling nodes by flood, each request relayed mesh-wide. Only a
//     key byte names the sender, so it is listed by that byte.
//
// Looked at and left out, because they are not one device's fault:
//   - A repeater showing up twice in one packet's path (a flood that came back
//     round a loop of repeaters after the first one forgot it). Real, but at
//     most ~0.2% of what any repeater relays: the mesh's shape, not a fault.
//   - Unscoped flood relaying: nearly every repeater does it; this mesh does
//     not use region scoping.
//   - Hash-ID collisions and clocks that are off: they confuse analysis, not
//     the radio channel.
//
// Everything is read from memory (the repeat tracker, the analytics snapshot,
// one short channel-use scan every few minutes), never per request.

// Band thresholds on the score.
const (
	healthGreenMin = 75
	healthAmberMin = 45
)

// Device rules. See the type comment for where the numbers come from.
const (
	// Adverts (all kinds) in the 6 h analytics window. The busiest normal node
	// sent ~24 a day (8 flood + zero-hop), so ~6 in 6 h.
	advertsAmber6h = 12
	advertsRed6h   = 24
	// Adverts in any single hour of that window. Normal peaks at 3 (5 for a
	// companion whose owner tapped Advert a few times).
	advertsAmberHour = 6
	advertsRedHour   = 10
	// A loop counts as current if heard in the last hour.
	loopCurrent = time.Hour
	// advertWindow: the span Details' advert activity covers.
	advertWindow = 6 * time.Hour
	// advertBytes: a typical advert with a name and position, for the channel
	// time an extra advert costs.
	advertBytes = 110
)

// HealthCause is one reason a device is listed.
type HealthCause struct {
	// Code: "loop" (re-sending the same packet), "adverts" (advertising far
	// too often) or "requests" (flood requests far too often).
	Code string `json:"code"`
	// Text is a short plain-words explanation, safe to show anyone.
	Text string `json:"text"`
}

// HealthDevice is a node that is hurting the mesh.
type HealthDevice struct {
	// PublicKey and Name are blanked on the public endpoint unless an admin
	// has confirmed the device may be named (Named).
	PublicKey string `json:"publicKey,omitempty"`
	Name      string `json:"name,omitempty"`
	Role      string `json:"role,omitempty"`
	// Band: "red" (hurting the mesh now) or "amber" (worth a look: it was, or
	// it is borderline).
	Band   string        `json:"band"`
	Causes []HealthCause `json:"causes"`
	// PerHour is the transmissions it put out in the last hour that it should
	// not have (repeats, or adverts beyond normal).
	PerHour int `json:"perHour"`
	// ChannelPct is the share of an hour of channel time those cost, where
	// they are heard.
	ChannelPct float64   `json:"channelPct"`
	LastSeen   time.Time `json:"lastSeen"`
	// Named: an admin confirmed it can be named publicly.
	Named bool `json:"named"`
	// Claimed: it has a verified owner (admin view only).
	Claimed bool `json:"claimed,omitempty"`
	// SourceHash: for a flood-request sender, the one key byte that is all a
	// request says about who sent it (PublicKey is then empty). Candidates
	// (admin view only) are the known nodes with that byte.
	SourceHash string     `json:"sourceHash,omitempty"`
	Candidates []KeyMatch `json:"candidates,omitempty"`
}

// HealthFactor is one line of "why this score".
type HealthFactor struct {
	Label string `json:"label"`
	// Points taken off the score (0 = no effect).
	Points int    `json:"points"`
	Detail string `json:"detail"`
}

// MeshHealth is the meter.
type MeshHealth struct {
	GeneratedAt time.Time `json:"generatedAt"`
	// Ready is false until the repeat tracker and analytics have loaded after
	// a restart.
	Ready bool `json:"ready"`
	Score int  `json:"score"`
	// Band: "green", "amber" or "red"; Label words it.
	Band  string `json:"band"`
	Label string `json:"label"`
	// UtilPct is the median observer's busy channel time, averaged over the
	// last UtilAvgHours (what the score uses: one busy hour must not swing it
	// by 30 points); UtilHourPct is the same for the last hour alone. UtilKnown
	// false when it could not be measured.
	UtilPct      float64 `json:"utilPct"`
	UtilHourPct  float64 `json:"utilHourPct"`
	UtilAvgHours float64 `json:"utilAvgHours"`
	UtilKnown    bool    `json:"utilKnown"`
	// WastePct is channel time the listed devices cost in the last hour,
	// summed (each where it is heard most).
	WastePct float64        `json:"wastePct"`
	Factors  []HealthFactor `json:"factors"`
	Devices  []HealthDevice `json:"devices"`
	Red      int            `json:"red"`
	Amber    int            `json:"amber"`
}

// HealthInputs is what one evaluation reads, all from memory.
type HealthInputs struct {
	Now     time.Time
	Repeats []Repeat
	// RepeatsReady: the repeat tracker has finished its startup backfill.
	RepeatsReady bool
	// Details is the analytics snapshot (6 h advert window), by public key.
	Details map[string]*NodeDetail
	Nodes   []store.Node
	// UtilPct: median observer channel use, averaged over UtilAvgHours (-1 =
	// unknown); UtilHourPct: the last hour alone, shown beside it.
	UtilPct      float64
	UtilHourPct  float64
	UtilAvgHours float64
	Radio        RadioParams
	// Fixed: devices an admin marked fixed, and when. Trouble heard up to then
	// no longer counts; anything after it lists the device again. A
	// flood-request sender is keyed by its byte (two hex digits).
	Fixed map[string]time.Time
	// FloodRequests: senders over a flood-request rule (RepeatTracker).
	FloodRequests []FloodRequester
}

// EvaluateHealth scores the mesh and lists the devices hurting it. Pure.
func EvaluateHealth(in HealthInputs) MeshHealth {
	h := MeshHealth{GeneratedAt: in.Now.UTC(), Ready: in.RepeatsReady && in.Details != nil,
		Factors: []HealthFactor{}, Devices: []HealthDevice{}}
	byKey := make(map[string]store.Node, len(in.Nodes))
	for _, n := range in.Nodes {
		byKey[strings.ToUpper(n.PublicKey)] = n
	}
	devs := map[string]*HealthDevice{}
	dev := func(pk string) *HealthDevice {
		pk = strings.ToUpper(pk)
		d := devs[pk]
		if d == nil {
			n := byKey[pk]
			d = &HealthDevice{PublicKey: pk, Name: n.Name, Role: n.Role}
			devs[pk] = d
		}
		return d
	}
	advertAir := Airtime(advertBytes, in.Radio)

	// Loops: a node's own advert re-sent with identical bytes. Only adverts
	// name their sender; a repeating direct message carries one byte of each
	// key, which is a shortlist, not a device.
	for _, r := range in.Repeats {
		if r.NodeKey == "" || r.Kind != "rapid" {
			continue
		}
		if at, ok := in.Fixed[strings.ToUpper(r.NodeKey)]; ok && !r.LastSeen.After(at) {
			continue // marked fixed, and not heard looping since
		}
		current := in.Now.Sub(r.LastSeen) <= loopCurrent && r.PerHour > 0
		d := dev(r.NodeKey)
		if d.Name == "" {
			d.Name = r.NodeName
		}
		band := "amber"
		if current {
			band = "red"
			d.PerHour += r.PerHour
			bytes := r.Bytes
			if bytes <= 0 {
				bytes = advertBytes
			}
			d.ChannelPct += float64(r.PerHour) * Airtime(bytes, in.Radio) / 3.6e6 * 100
		}
		raise(d, band)
		d.LastSeen = later(d.LastSeen, r.LastSeen)
		var text string
		if current {
			text = "Sending the same packet over and over: " + itoa(r.PerHour) + " copies in the last hour."
		} else {
			text = "Sent the same packet over and over in the last day, up to " + itoa(r.MaxPerHour) + " copies an hour, but has been quiet since."
		}
		if r.ClockUnset {
			text += " Each copy carries the clock time a node has just after it starts up, so it is most likely restarting in a loop. That is often a failing battery, solar panel or power supply."
		} else {
			text += " This usually means a node stuck restarting, or a fault in its firmware."
		}
		addCause(d, HealthCause{Code: "loop", Text: text})
	}

	// Adverts far too often, counting only those heard over the air: one that
	// only its own sender reported cost the mesh nothing.
	for pk, nd := range in.Details {
		if nd == nil || len(nd.HeardActivity) == 0 {
			continue
		}
		total, peak := 0, 0
		for _, c := range nd.HeardActivity {
			total += c
			peak = max(peak, c)
		}
		lastHour := nd.HeardActivity[len(nd.HeardActivity)-1]
		band := ""
		switch {
		case total >= advertsRed6h || peak >= advertsRedHour:
			band = "red"
		case total >= advertsAmber6h || peak >= advertsAmberHour:
			band = "amber"
		}
		if band == "" {
			continue
		}
		// Marked fixed: the 6 h window still holds the adverts from before, so
		// only a full hour after the fix that is itself too busy lists it again.
		if at, ok := in.Fixed[strings.ToUpper(pk)]; ok && in.Now.Sub(at) < advertWindow {
			if in.Now.Sub(at) < time.Hour || lastHour < advertsAmberHour {
				continue
			}
		}
		d := dev(pk)
		if d.hasCause("loop") {
			continue // the same transmissions, already explained
		}
		if band == "red" && lastHour == 0 && total < advertsRed6h {
			band = "amber" // a burst that has stopped
		}
		raise(d, band)
		if extra := lastHour - 1; extra > 0 {
			d.PerHour += extra
			d.ChannelPct += float64(extra) * advertAir / 3.6e6 * 100
		}
		if t := parseTime(nd.LastHeard); !t.IsZero() {
			d.LastSeen = later(d.LastSeen, t)
		}
		addCause(d, HealthCause{Code: "adverts", Text: "Advertising far more often than normal: " +
			advertCounts(total, peak, in.Now.Sub(parseTime(byKey[strings.ToUpper(pk)].FirstSeen))) +
			", where most nodes send a few a day. " +
			"Usually the advert interval is set too short, or an app or script is sending them."})
	}

	// Flood requests far too often. Keyed apart from nodes: a byte, not a key.
	for _, f := range in.FloodRequests {
		band := f.Band
		if at, ok := in.Fixed[strings.ToUpper(f.SourceHash)]; ok {
			band = f.BandSince(in.Now, at)
		}
		if band == "" {
			continue
		}
		d := &HealthDevice{SourceHash: strings.ToUpper(f.SourceHash), Band: band, LastSeen: f.LastSeen}
		devs["req:"+d.SourceHash] = d
		if band == "red" {
			d.PerHour = f.PerHour
			bytes := f.Bytes
			if bytes <= 0 {
				bytes = 40
			}
			d.ChannelPct = float64(f.CopiesLastHour) * Airtime(bytes, in.Radio) / 3.6e6 * 100
		}
		var text string
		if band == "red" {
			text = "Sending far more flood requests than normal: " + itoa(f.PerHour) + " in the last hour, " + itoa(f.Requests) + " in the last day"
		} else {
			text = "Sent far more flood requests than normal in the last day, up to " + itoa(f.MaxPerHour) + " in one hour (" + itoa(f.Requests) + " in all)"
		}
		text += ", where most devices send a few. Every repeater relays each one, so one request becomes dozens of transmissions across the mesh. " +
			"Usually an app or script asking repeaters for their status or telemetry on a timer."
		addCause(d, HealthCause{Code: "requests", Text: text})
	}

	for _, d := range devs {
		if d.Band == "" {
			continue
		}
		h.Devices = append(h.Devices, *d)
		h.WastePct += d.ChannelPct
		if d.Band == "red" {
			h.Red++
		} else {
			h.Amber++
		}
	}
	sort.Slice(h.Devices, func(i, j int) bool {
		a, b := h.Devices[i], h.Devices[j]
		if a.Band != b.Band {
			return a.Band == "red"
		}
		if a.PerHour != b.PerHour {
			return a.PerHour > b.PerHour
		}
		if a.PublicKey != b.PublicKey {
			return a.PublicKey < b.PublicKey
		}
		return a.SourceHash < b.SourceHash
	})

	// The score.
	score := 100.0
	if in.UtilPct >= 0 {
		h.UtilPct, h.UtilHourPct, h.UtilAvgHours, h.UtilKnown = in.UtilPct, in.UtilHourPct, in.UtilAvgHours, true
		p := 0.0
		switch {
		case in.UtilPct >= 12:
			p = min(50, 30+(in.UtilPct-12)*2.5)
		case in.UtilPct >= 6:
			p = (in.UtilPct - 6) / 6 * 25
		}
		score -= p
		h.Factors = append(h.Factors, HealthFactor{Label: "Airtime", Points: int(p + 0.5),
			Detail: airtimeDetail(in.UtilPct, in.UtilHourPct, in.UtilAvgHours)})
	} else {
		h.Factors = append(h.Factors, HealthFactor{Label: "Airtime", Detail: "Not measured yet."})
	}
	wp := min(30, h.WastePct*10)
	score -= wp
	h.Factors = append(h.Factors, HealthFactor{Label: "Wasted airtime", Points: int(wp + 0.5),
		Detail: "The listed devices' extra transmissions used " + fmt1(h.WastePct) + "% of the last hour's channel time."})
	dp := min(40, float64(h.Red)*8) + min(12, float64(h.Amber)*3)
	score -= dp
	h.Factors = append(h.Factors, HealthFactor{Label: "Devices", Points: int(dp + 0.5),
		Detail: itoa(h.Red) + " causing problems now, " + itoa(h.Amber) + " worth checking."})

	h.Score = int(max(0, min(100, score)) + 0.5)
	switch {
	case h.Score >= healthGreenMin:
		h.Band, h.Label = "green", "Healthy"
	case h.Score >= healthAmberMin:
		h.Band, h.Label = "amber", "Strained"
	default:
		h.Band, h.Label = "red", "Unhealthy"
	}
	return h
}

// advertCounts words how many adverts a listed node sent. A node first heard
// inside the 6 h window gets its age instead of "the last 6 hours": for one an
// hour old, the window's total and its busiest hour are the same adverts, which
// read as a contradiction. An unknown first-heard time gives a huge age, so the
// usual wording.
func advertCounts(total, peak int, age time.Duration) string {
	if age < 0 || age >= advertWindow {
		return itoa(total) + " adverts in the last 6 hours and up to " + itoa(peak) + " in a single hour"
	}
	out := itoa(total) + " adverts since it was first heard " + agoText(age)
	if peak < total {
		out += ", up to " + itoa(peak) + " of them in a single hour"
	}
	return out
}

// agoText words a time under a day: "45 minutes ago", "3 hours ago".
func agoText(d time.Duration) string {
	n, unit := int(d.Minutes()), "minute"
	if n < 1 {
		return "less than a minute ago"
	}
	if n >= 60 {
		n, unit = int(d.Hours()+0.5), "hour"
	}
	if n != 1 {
		unit += "s"
	}
	return itoa(n) + " " + unit + " ago"
}

func raise(d *HealthDevice, band string) {
	if band == "red" || d.Band == "" {
		d.Band = band
	}
}

func addCause(d *HealthDevice, c HealthCause) {
	if !d.hasCause(c.Code) {
		d.Causes = append(d.Causes, c)
	}
}

func (d *HealthDevice) hasCause(code string) bool {
	for _, c := range d.Causes {
		if c.Code == code {
			return true
		}
	}
	return false
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func itoa(n int) string { return ftoa(float64(n)) }

func fmt1(f float64) string { return ftoa(float64(int(f*10+0.5)) / 10) }

// HealthMonitor holds the latest evaluation for the API.
type HealthMonitor struct {
	mu   sync.RWMutex
	last MeshHealth
	set  bool
}

// NewHealthMonitor returns an empty monitor (Get reports not ready).
func NewHealthMonitor() *HealthMonitor { return &HealthMonitor{} }

// Set stores an evaluation.
func (m *HealthMonitor) Set(h MeshHealth) {
	m.mu.Lock()
	m.last, m.set = h, true
	m.mu.Unlock()
}

// Get returns a copy of the latest evaluation; ok is false before the first.
func (m *HealthMonitor) Get() (MeshHealth, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	h := m.last
	// Copies that are never nil: an empty list must reach the browser as [],
	// not null (the meter's pages read .length on it).
	h.Devices = append([]HealthDevice{}, m.last.Devices...)
	h.Factors = append([]HealthFactor{}, m.last.Factors...)
	return h, m.set
}

// Details returns the current per-node snapshot (shared pointers: read only)
// and whether one has been computed yet.
func (e *Engine) Details() (map[string]*NodeDetail, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[string]*NodeDetail, len(e.details))
	for k, v := range e.details {
		out[k] = v
	}
	return out, !e.generatedAt.IsZero()
}

// airtimeDetail words the airtime factor: the averaged figure the score uses,
// plus the last hour alone once the average spans more than that hour.
func airtimeDetail(avg, hour, hours float64) string {
	tail := ", as heard by the median observer. Above about 10%, packets start colliding and getting lost."
	if hours <= 1.05 {
		return "The mesh was on the air " + fmt1(avg) + "% of the last hour" + tail
	}
	return "The mesh was on the air " + fmt1(avg) + "% of the time over the last " + fmt1(hours) + " hours (" +
		fmt1(hour) + "% in the last hour)" + tail
}
