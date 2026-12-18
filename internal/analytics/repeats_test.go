package analytics

import (
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
	"github.com/jjkroell/ridgeline/internal/store"
)

var repeatT0 = time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC)

func advertPacket(hash string, ts time.Time) *meshcore.Packet {
	return &meshcore.Packet{MessageHash: hash, PayloadType: meshcore.PayloadAdvert,
		Advert: &meshcore.Advert{PublicKey: "473a38d1", Name: "NO Badges",
			Timestamp: uint32(ts.Unix()), SignatureValid: true}}
}

func see(t *RepeatTracker, p *meshcore.Packet, observer string, at time.Time) {
	t.Observe(store.Observation{Packet: p, ObserverID: observer, ObserverName: observer + " name", ReceivedAt: at})
}

// The NO Badges case: a byte-identical boot advert every ~35 s, heard by two
// observers, stamped with the firmware's default clock.
func TestRepeatTrackerFlagsRebootLoop(t *testing.T) {
	tr := NewRepeatTracker()
	var flagged []Repeat
	tr.OnFlag = func(r Repeat) { flagged = append(flagged, r) }
	p := advertPacket("F8532586", time.Date(2024, 5, 15, 10, 52, 31, 0, time.UTC))
	at := repeatT0
	for i := 0; i < 60; i++ { // 35 min
		see(tr, p, "hawk", at)
		see(tr, p, "lostlake", at.Add(400*time.Millisecond))
		at = at.Add(35 * time.Second)
	}
	tr.Evaluate(at)
	list, _, ready := tr.Repeats()
	if !ready || len(list) != 1 {
		t.Fatalf("want 1 repeat, got %d (ready %v)", len(list), ready)
	}
	r := list[0]
	if r.Kind != "rapid" || !r.Active || !r.ClockUnset {
		t.Fatalf("kind %q active %v clockUnset %v", r.Kind, r.Active, r.ClockUnset)
	}
	if r.Transmissions != 60 || r.PerHour != 60 || r.IntervalSec != 35 {
		t.Fatalf("transmissions %d perHour %d interval %v", r.Transmissions, r.PerHour, r.IntervalSec)
	}
	if r.NodeKey != "473A38D1" || r.NodeName != "NO Badges" || len(r.Observers) != 2 {
		t.Fatalf("node %q %q observers %d", r.NodeKey, r.NodeName, len(r.Observers))
	}
	if len(flagged) != 1 {
		t.Fatalf("OnFlag fired %d times, want 1", len(flagged))
	}
	tr.Evaluate(at.Add(30 * time.Second))
	if len(flagged) != 1 {
		t.Fatalf("OnFlag re-fired on a later evaluation")
	}
	if got := tr.ForNode("473a38d1"); len(got) != 1 {
		t.Fatalf("ForNode found %d", len(got))
	}

	// A finished burst stays on the 24 h record but is no longer active.
	tr.Evaluate(at.Add(2 * time.Hour))
	list, _, _ = tr.Repeats()
	if len(list) != 1 || list[0].Active || list[0].PerHour != 0 || list[0].MaxPerHour != 60 {
		t.Fatalf("after the burst: %+v", list)
	}
	// And is forgotten after 24 h.
	tr.Evaluate(at.Add(25 * time.Hour))
	if list, _, _ = tr.Repeats(); len(list) != 0 {
		t.Fatalf("still listed after 24 h: %d", len(list))
	}
}

// A normal multi-hop flood: copies straggle in for ~40 s, batched observers
// deliver late. Must not be flagged however many copies arrive.
func TestRepeatTrackerIgnoresOneFlood(t *testing.T) {
	tr := NewRepeatTracker()
	p := &meshcore.Packet{MessageHash: "AAAA0001", PayloadType: meshcore.PayloadGroupText}
	for i := 0; i < 40; i++ {
		see(tr, p, "obs"+string(rune('a'+i%5)), repeatT0.Add(time.Duration(i)*time.Second))
	}
	see(tr, p, "batched", repeatT0.Add(60*time.Second)) // 20 s late batch
	tr.Evaluate(repeatT0.Add(5 * time.Minute))
	if list, _, _ := tr.Repeats(); len(list) != 0 {
		t.Fatalf("one flood flagged: %+v", list[0])
	}
}

// A direct message re-sent every 90 minutes all day.
func TestRepeatTrackerFlagsRecurring(t *testing.T) {
	tr := NewRepeatTracker()
	p := &meshcore.Packet{MessageHash: "4E8312B4", PayloadType: meshcore.PayloadTextMessage,
		TextMessage: &meshcore.DirectMessage{SourceHash: "AB", DestinationHash: "CD"}}
	at := repeatT0
	for i := 0; i < 8; i++ {
		see(tr, p, "g3", at)
		see(tr, p, "g3", at.Add(3*time.Second))
		at = at.Add(90 * time.Minute)
	}
	tr.Evaluate(at)
	list, _, _ := tr.Repeats()
	if len(list) != 1 || list[0].Kind != "recurring" || list[0].Returns != 7 || list[0].SourceHash != "AB" {
		t.Fatalf("got %+v", list)
	}
}

// The startup backfill overlaps the live feed, and held packets arrive late:
// neither may inflate the count.
func TestRepeatTrackerIdempotentAndOrderFree(t *testing.T) {
	a, b := NewRepeatTracker(), NewRepeatTracker()
	p := advertPacket("F8532586", repeatT0)
	var times []time.Time
	for i := 0; i < 20; i++ {
		times = append(times, repeatT0.Add(time.Duration(i)*30*time.Second))
	}
	for _, at := range times {
		see(a, p, "hawk", at)
	}
	for i := len(times) - 1; i >= 0; i-- { // reversed, and twice
		see(b, p, "hawk", times[i])
		see(b, p, "hawk", times[i])
	}
	end := times[len(times)-1].Add(time.Second)
	a.Evaluate(end)
	b.Evaluate(end)
	la, _, _ := a.Repeats()
	lb, _, _ := b.Repeats()
	if len(la) != 1 || len(lb) != 1 || la[0].Transmissions != 20 || lb[0].Transmissions != 20 {
		t.Fatalf("a %+v\nb %+v", la, lb)
	}
}

// An advert with a correct clock repeating is still flagged, but not called a
// reboot.
func TestRepeatTrackerClockSet(t *testing.T) {
	tr := NewRepeatTracker()
	p := advertPacket("BEEF0001", repeatT0)
	for i := 0; i < 10; i++ {
		see(tr, p, "hawk", repeatT0.Add(time.Duration(i)*time.Minute))
	}
	tr.Evaluate(repeatT0.Add(10 * time.Minute))
	list, _, _ := tr.Repeats()
	if len(list) != 1 || list[0].ClockUnset {
		t.Fatalf("got %+v", list)
	}
}
