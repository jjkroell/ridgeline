package analytics

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/store"
)

func healthNodes() []store.Node {
	return []store.Node{
		{PublicKey: strings.Repeat("AA", 32), Name: "Loop RPT", Role: "Repeater"},
		{PublicKey: strings.Repeat("BB", 32), Name: "Chatty", Role: "ChatNode"},
		{PublicKey: strings.Repeat("CC", 32), Name: "Normal", Role: "Repeater"},
	}
}

func TestHealthQuietMeshIsGreen(t *testing.T) {
	now := time.Now()
	h := EvaluateHealth(HealthInputs{Now: now, RepeatsReady: true, Nodes: healthNodes(), UtilPct: 3,
		Details: map[string]*NodeDetail{strings.Repeat("CC", 32): {HeardActivity: []int{1, 0, 1, 0, 1, 1}}},
		Radio:   DefaultRadio()})
	if !h.Ready || h.Band != "green" || h.Score != 100 || len(h.Devices) != 0 {
		t.Fatalf("got ready=%v band=%s score=%d devices=%d", h.Ready, h.Band, h.Score, len(h.Devices))
	}
}

func TestHealthCurrentLoopIsRed(t *testing.T) {
	now := time.Now()
	loop := Repeat{Hash: "F8532586", PayloadType: "Advert", Kind: "rapid", PerHour: 70, MaxPerHour: 96,
		LastSeen: now.Add(-2 * time.Minute), NodeKey: strings.Repeat("AA", 32), NodeName: "Loop RPT",
		ClockUnset: true, Bytes: 110}
	// The same loop shows in the analytics snapshot as a flood of adverts: it
	// must be listed once, under the loop.
	h := EvaluateHealth(HealthInputs{Now: now, RepeatsReady: true, Nodes: healthNodes(), UtilPct: 3,
		Repeats: []Repeat{loop},
		Details: map[string]*NodeDetail{strings.Repeat("AA", 32): {HeardActivity: []int{60, 70, 80, 70, 65, 70}}},
		Radio:   DefaultRadio()})
	if h.Red != 1 || len(h.Devices) != 1 {
		t.Fatalf("red=%d devices=%+v", h.Red, h.Devices)
	}
	d := h.Devices[0]
	if d.Band != "red" || len(d.Causes) != 1 || d.Causes[0].Code != "loop" || d.PerHour != 70 {
		t.Fatalf("device %+v", d)
	}
	if !strings.Contains(d.Causes[0].Text, "restarting in a loop") {
		t.Fatalf("text %q", d.Causes[0].Text)
	}
	if d.ChannelPct <= 0 || h.WastePct != d.ChannelPct {
		t.Fatalf("channel %v waste %v", d.ChannelPct, h.WastePct)
	}
	if h.Score >= 100 {
		t.Fatalf("score %d", h.Score)
	}
}

func TestHealthFinishedLoopIsAmber(t *testing.T) {
	now := time.Now()
	loop := Repeat{Kind: "rapid", PerHour: 0, MaxPerHour: 96, LastSeen: now.Add(-5 * time.Hour),
		NodeKey: strings.Repeat("AA", 32), PayloadType: "Advert"}
	h := EvaluateHealth(HealthInputs{Now: now, RepeatsReady: true, Nodes: healthNodes(), UtilPct: 3,
		Repeats: []Repeat{loop}, Details: map[string]*NodeDetail{}, Radio: DefaultRadio()})
	if h.Amber != 1 || h.Red != 0 || h.Devices[0].ChannelPct != 0 {
		t.Fatalf("%+v", h)
	}
	if !strings.Contains(h.Devices[0].Causes[0].Text, "quiet since") {
		t.Fatalf("text %q", h.Devices[0].Causes[0].Text)
	}
}

func TestHealthAdvertThresholds(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name     string
		activity []int
		band     string
	}{
		{"busiest normal node", []int{1, 2, 1, 1, 3, 1}, ""},
		{"companion tapping advert", []int{0, 0, 5, 0, 0, 0}, ""},
		{"twice normal", []int{2, 2, 2, 2, 2, 2}, "amber"},
		{"burst of 6 in an hour", []int{0, 6, 0, 0, 0, 0}, "amber"},
		{"sustained", []int{4, 4, 4, 4, 4, 4}, "red"},
		{"burst of 10 still going", []int{0, 0, 0, 0, 0, 10}, "red"},
		{"burst of 10 that stopped", []int{0, 0, 10, 0, 0, 0}, "amber"},
	}
	for _, c := range cases {
		h := EvaluateHealth(HealthInputs{Now: now, RepeatsReady: true, Nodes: healthNodes(), UtilPct: 3,
			Details: map[string]*NodeDetail{strings.Repeat("BB", 32): {HeardActivity: c.activity}}, Radio: DefaultRadio()})
		got := ""
		if len(h.Devices) == 1 {
			got = h.Devices[0].Band
			if h.Devices[0].Name != "Chatty" || h.Devices[0].Causes[0].Code != "adverts" {
				t.Errorf("%s: %+v", c.name, h.Devices[0])
			}
		}
		if got != c.band {
			t.Errorf("%s: band %q, want %q", c.name, got, c.band)
		}
	}
}

// A node first heard inside the 6 h window is described by its age; "320 in the
// last 6 hours and up to 320 in a single hour" read as a contradiction.
func TestHealthAdvertWordingForNewNode(t *testing.T) {
	now := time.Now()
	key := strings.Repeat("BB", 32)
	for _, c := range []struct {
		name      string
		firstSeen string
		activity  []int
		want      string
	}{
		{"45 minutes old", now.Add(-45 * time.Minute).UTC().Format(time.RFC3339Nano), []int{0, 0, 0, 0, 0, 320},
			"320 adverts since it was first heard 45 minutes ago, where most"},
		{"an hour old", now.Add(-61 * time.Minute).UTC().Format(time.RFC3339Nano), []int{0, 0, 0, 0, 5, 320},
			"325 adverts since it was first heard 1 hour ago, up to 320 of them in a single hour, where most"},
		{"three hours old", now.Add(-3 * time.Hour).UTC().Format(time.RFC3339Nano), []int{0, 0, 0, 10, 20, 15},
			"45 adverts since it was first heard 3 hours ago, up to 20 of them in a single hour, where most"},
		{"old node", now.Add(-48 * time.Hour).UTC().Format(time.RFC3339Nano), []int{0, 0, 0, 0, 0, 320},
			"320 adverts in the last 6 hours and up to 320 in a single hour, where most"},
		{"first heard unknown", "", []int{0, 0, 0, 0, 0, 320},
			"320 adverts in the last 6 hours and up to 320 in a single hour, where most"},
	} {
		h := EvaluateHealth(HealthInputs{Now: now, RepeatsReady: true, UtilPct: 3, Radio: DefaultRadio(),
			Nodes:   []store.Node{{PublicKey: key, Name: "Chatty", FirstSeen: c.firstSeen}},
			Details: map[string]*NodeDetail{key: {HeardActivity: c.activity}}})
		if len(h.Devices) != 1 || h.Devices[0].Band != "red" {
			t.Fatalf("%s: %+v", c.name, h.Devices)
		}
		if got := h.Devices[0].Causes[0].Text; !strings.Contains(got, ": "+c.want) {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}

func TestHealthBands(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		util float64
		band string
	}{{3, "green"}, {9, "green"}, {12, "amber"}, {20, "amber"}} {
		h := EvaluateHealth(HealthInputs{Now: now, RepeatsReady: true, UtilPct: c.util, Details: map[string]*NodeDetail{}, Radio: DefaultRadio()})
		if h.Band != c.band {
			t.Errorf("util %v: band %s (score %d), want %s", c.util, h.Band, h.Score, c.band)
		}
	}
	// Congested and several devices looping: red.
	var reps []Repeat
	for i := range 4 {
		reps = append(reps, Repeat{Kind: "rapid", PerHour: 60, LastSeen: now, Bytes: 110,
			NodeKey: strings.Repeat(string(rune('A'+i)), 64)})
	}
	h := EvaluateHealth(HealthInputs{Now: now, RepeatsReady: true, UtilPct: 14, Repeats: reps,
		Details: map[string]*NodeDetail{}, Radio: DefaultRadio()})
	if h.Band != "red" || h.Red != 4 {
		t.Fatalf("band %s score %d red %d", h.Band, h.Score, h.Red)
	}
	// Unknown channel use: not penalised, and said so.
	h = EvaluateHealth(HealthInputs{Now: now, RepeatsReady: true, UtilPct: -1, Details: map[string]*NodeDetail{}})
	if h.UtilKnown || h.Score != 100 {
		t.Fatalf("unknown util: %+v", h)
	}
}

func TestHealthNotReadyBeforeBackfill(t *testing.T) {
	h := EvaluateHealth(HealthInputs{Now: time.Now(), RepeatsReady: false, Details: map[string]*NodeDetail{}})
	if h.Ready {
		t.Fatal("ready before the repeat tracker loaded")
	}
}

func TestHealthFixedClearsUntilTroubleReturns(t *testing.T) {
	now := time.Now()
	key := strings.Repeat("AA", 32)
	loop := Repeat{Kind: "rapid", PerHour: 0, MaxPerHour: 129, LastSeen: now.Add(-3 * time.Hour),
		NodeKey: key, NodeName: "Loop RPT"}
	// Its loop copies are also adverts in the 6 h snapshot.
	details := map[string]*NodeDetail{key: {HeardActivity: []int{0, 0, 129, 40, 0, 0}}}
	in := HealthInputs{Now: now, RepeatsReady: true, Nodes: healthNodes(), UtilPct: 3,
		Repeats: []Repeat{loop}, Details: details, Radio: DefaultRadio()}
	if h := EvaluateHealth(in); h.Amber != 1 {
		t.Fatalf("before the fix: amber=%d devices=%+v", h.Amber, h.Devices)
	}

	in.Fixed = map[string]time.Time{key: now.Add(-10 * time.Minute)}
	if h := EvaluateHealth(in); len(h.Devices) != 0 || h.Score != 100 {
		t.Fatalf("marked fixed: score=%d devices=%+v", h.Score, h.Devices)
	}

	// Looping again after the fix lists it again, as red.
	in.Repeats[0].LastSeen, in.Repeats[0].PerHour = now.Add(-time.Minute), 50
	if h := EvaluateHealth(in); h.Red != 1 {
		t.Fatalf("looping after the fix: red=%d devices=%+v", h.Red, h.Devices)
	}
}

func TestHealthFixedAdvertFlood(t *testing.T) {
	now := time.Now()
	key := strings.Repeat("BB", 32)
	in := HealthInputs{Now: now, RepeatsReady: true, Nodes: healthNodes(), UtilPct: 3, Radio: DefaultRadio(),
		Details: map[string]*NodeDetail{key: {HeardActivity: []int{12, 12, 12, 0, 0, 0}}},
		Fixed:   map[string]time.Time{key: now.Add(-2 * time.Hour)}}
	if h := EvaluateHealth(in); len(h.Devices) != 0 {
		t.Fatalf("quiet since the fix, old adverts still in the window: %+v", h.Devices)
	}
	// A full hour after the fix that is itself too busy: listed again.
	in.Details[key].HeardActivity = []int{12, 12, 12, 0, 0, 7}
	if h := EvaluateHealth(in); len(h.Devices) != 1 {
		t.Fatalf("busy again an hour after the fix: %+v", h.Devices)
	}
	// Within the first hour the last-hour count still holds pre-fix adverts.
	in.Fixed[key] = now.Add(-20 * time.Minute)
	if h := EvaluateHealth(in); len(h.Devices) != 0 {
		t.Fatalf("first hour after the fix: %+v", h.Devices)
	}
	// Once the window has passed, the fix no longer shields anything.
	in.Fixed[key] = now.Add(-7 * time.Hour)
	if h := EvaluateHealth(in); len(h.Devices) != 1 {
		t.Fatalf("window passed: %+v", h.Devices)
	}
}

// An empty device list must reach the browser as [], not null: the meter's
// pages read .length on it (v0.28.0: the first "fixed" emptied the list and
// broke the Overview's "How the score is worked out" and the admin panel).
func TestHealthMonitorEmptyListsAreNotNull(t *testing.T) {
	m := NewHealthMonitor()
	m.Set(EvaluateHealth(HealthInputs{Now: time.Now(), RepeatsReady: true, Nodes: healthNodes(), UtilPct: 3,
		Details: map[string]*NodeDetail{}, Radio: DefaultRadio()}))
	h, _ := m.Get()
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"devices":[]`) {
		t.Fatalf("devices not an empty list: %s", b)
	}
}

// An observer that transmits reports its own sends, even failed ones, with no
// signal strength. Those adverts cost the mesh nothing and must not list a node.
func TestHealthIgnoresAdvertsNobodyHeard(t *testing.T) {
	now := time.Now()
	ptr := func(v float64) *float64 { return &v }
	eval := func(rssi *float64, heardToo bool) MeshHealth {
		var advs []advObs
		for i := 0; i < 60; i++ {
			at := now.Add(-time.Duration(i) * time.Minute)
			hash := "H" + itoa(i)
			advs = append(advs, advObs{hash: hash, t: at, observerID: "SELF", rssi: rssi})
			if heardToo {
				advs = append(advs, advObs{hash: hash, t: at.Add(time.Second), observerID: "OTHER", rssi: ptr(-90)})
			}
		}
		_, _, _, all := summarizeAdverts(advs, "")
		_, _, _, heard := summarizeAdverts(heardOnAir(advs), "")
		return EvaluateHealth(HealthInputs{Now: now, RepeatsReady: true, Nodes: healthNodes(), UtilPct: 3,
			Details: map[string]*NodeDetail{strings.Repeat("BB", 32): {
				Activity: activityBuckets(all, now, 6), HeardActivity: activityBuckets(heard, now, 6)}},
			Radio: DefaultRadio()})
	}
	for name, rssi := range map[string]*float64{"zero": ptr(0), "missing": nil} {
		if h := eval(rssi, false); len(h.Devices) != 0 || h.Score != 100 {
			t.Errorf("%s rssi, unheard: score=%d devices=%+v", name, h.Score, h.Devices)
		}
		if h := eval(rssi, true); h.Red != 1 {
			t.Errorf("%s rssi, heard by another observer: red=%d, want 1", name, h.Red)
		}
	}
	if h := eval(ptr(-80), false); h.Red != 1 {
		t.Errorf("heard by a single observer: red=%d, want 1", h.Red)
	}
}
