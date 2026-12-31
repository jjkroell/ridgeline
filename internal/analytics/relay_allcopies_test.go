package analytics

import (
	"strings"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/store"
)

// TestRelayStatsUseEveryCopy: one flood heard by two observers over different
// paths credits every relay on either path, once, and links only hops that
// were adjacent. Using one copy (the newest) credited only that observer's
// side, so the repeaters beside a slow-reporting observer looked busiest.
func TestRelayStatsUseEveryCopy(t *testing.T) {
	key := func(b string) string { return b + strings.Repeat("00", 31) }
	nodes := []store.Node{
		{PublicKey: key("AA"), Name: "west", Role: "Repeater"},
		{PublicKey: key("BB"), Name: "east", Role: "Repeater"},
		{PublicKey: key("CC"), Name: "hub", Role: "Repeater"},
	}
	body := strings.Repeat("5A", 40)
	now := time.Now().UTC()
	at := func(ago time.Duration) string { return now.Add(-ago).Format(time.RFC3339Nano) }
	raws := []store.RawObservation{ // newest first, as RawWindow returns them
		{RawHex: "0902bbcc" + body, ObserverID: "obs-east", ReceivedAt: at(1 * time.Minute)},
		{RawHex: "0902aacc" + body, ObserverID: "obs-west", ReceivedAt: at(2 * time.Minute)},
		// Unknown hop 99 between AA and CC: AA and CC were not radio neighbours here.
		{RawHex: "0903aa99cc" + body, ObserverID: "obs-far", ReceivedAt: at(3 * time.Minute)},
	}
	d := build(raws, nodes, 6, at(6*time.Hour), DefaultRadio())
	for _, n := range nodes {
		dt := d[n.PublicKey]
		if dt == nil || dt.Relay.Count24h != 1 {
			t.Fatalf("%s: relay count = %v, want 1 (credited once per transmission, from any copy)", n.Name, dt)
		}
		if dt.TrafficShare != 1 {
			t.Errorf("%s: traffic share = %.3f, want 1 (it relayed the only transmission)", n.Name, dt.TrafficShare)
		}
	}
	nb := map[string]int{}
	for _, x := range d[key("CC")].Neighbors {
		nb[x.Name] = x.Count
	}
	if nb["west"] != 1 || nb["east"] != 1 || len(nb) != 2 {
		t.Errorf("hub neighbours = %v, want west:1 east:1 (one link per transmission)", nb)
	}
	for _, x := range d[key("AA")].Neighbors {
		if x.Name == "east" {
			t.Errorf("west linked to east, which were never adjacent")
		}
	}
}

// TestBridgeIgnoresWeakLinks: a link heard on fewer than bridgeMinLink
// transmissions does not count toward the bridge score.
func TestBridgeIgnoresWeakLinks(t *testing.T) {
	key := func(b string) string { return b + strings.Repeat("00", 31) }
	nodes := []store.Node{
		{PublicKey: key("AA"), Role: "Repeater"}, {PublicKey: key("BB"), Role: "Repeater"},
		{PublicKey: key("CC"), Role: "Repeater"}, {PublicKey: key("DD"), Role: "Repeater"},
	}
	now := time.Now().UTC()
	var raws []store.RawObservation
	add := func(hex string, i int) {
		raws = append(raws, store.RawObservation{RawHex: hex, ObserverID: "o",
			ReceivedAt: now.Add(-time.Duration(i) * time.Minute).Format(time.RFC3339Nano)})
	}
	// Strong chain AA-BB-CC on 5 transmissions; a single stray CC-DD link.
	for i := 0; i < 5; i++ {
		add("0903aabbcc"+strings.Repeat("1"+string(rune('0'+i)), 20), i+1)
	}
	add("0902ccdd"+strings.Repeat("77", 20), 10)
	d := build(raws, nodes, 6, now.Add(-6*time.Hour).Format(time.RFC3339Nano), DefaultRadio())
	if d[key("BB")].Bridge != 1 {
		t.Errorf("BB bridge = %.2f, want 1 (sits between AA and CC)", d[key("BB")].Bridge)
	}
	if b := d[key("CC")].Bridge; b != 0 {
		t.Errorf("CC bridge = %.2f, want 0 (its only other link, to DD, was heard once)", b)
	}
}
