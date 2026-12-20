package analytics

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
)

func floodReq(n int, src, dst string, route meshcore.RouteType) *meshcore.Packet {
	return &meshcore.Packet{MessageHash: fmt.Sprintf("%s%s%06d", src, dst, n), PayloadType: meshcore.PayloadRequest,
		RouteType: route, PathHopCount: 4, PathHashSize: 2,
		Request: &meshcore.DirectMessage{SourceHash: src, DestinationHash: dst}}
}

// The EE case: ~40 flood requests an hour to a handful of repeaters, each
// relayed and heard several times. A normal sender (a few a day) and a busy
// sender using direct routes stay off the list.
func TestFloodRequestersFlagsPoller(t *testing.T) {
	tr := NewRepeatTracker()
	now := repeatT0.Add(24 * time.Hour)
	n := 0
	for m := 0; m < 24*60; m += 3 { // every 3 min for a day: 20 an hour
		at := now.Add(-time.Duration(24*60-m) * time.Minute)
		for _, dst := range []string{"77", "2A"} {
			n++
			p := floodReq(n, "EE", dst, meshcore.RouteFlood)
			see(tr, p, "g3", at)
			see(tr, p, "g3", at.Add(2*time.Second)) // a second relay
			see(tr, p, "hawk", at.Add(time.Second))
		}
	}
	for i := 0; i < 5; i++ { // normal: a login now and then
		see(tr, floodReq(1000+i, "0E", "3A", meshcore.RouteFlood), "g3", now.Add(-time.Duration(i)*time.Hour))
	}
	for i := 0; i < 100; i++ { // direct: costs one path, not the mesh
		see(tr, floodReq(2000+i, "D9", "96", meshcore.RouteDirect), "g3", now.Add(-time.Duration(i)*30*time.Second))
	}
	tr.Evaluate(now)
	list := tr.FloodRequesters()
	if len(list) != 1 || list[0].SourceHash != "EE" {
		t.Fatalf("want only EE, got %+v", list)
	}
	f := list[0]
	if f.Band != "red" || f.PerHour != 38 || f.Requests != n || f.Heard != 3*n || f.Observers != 2 {
		t.Fatalf("EE: band %s perHour %d requests %d/%d heard %d observers %d", f.Band, f.PerHour, f.Requests, n, f.Heard, f.Observers)
	}
	if f.CopiesLastHour != 78 || len(f.Dests) != 2 || f.MaxHops != 4 || !f.Active {
		t.Fatalf("EE: copies %d dests %+v hops %d active %v", f.CopiesLastHour, f.Dests, f.MaxHops, f.Active)
	}

	// Stopped five hours ago: still listed for the day, amber.
	tr.Evaluate(now.Add(5 * time.Hour))
	if l := tr.FloodRequesters(); len(l) != 1 || l[0].Band != "amber" || l[0].PerHour != 0 || l[0].Active {
		t.Fatalf("after stopping: %+v", l)
	}
	// Fixed then, and quiet since: nothing left against it.
	if b := f.BandSince(now.Add(5*time.Hour), now.Add(time.Hour)); b != "" {
		t.Fatalf("band since the fix = %q", b)
	}
	// A day later it is gone.
	tr.Evaluate(now.Add(25 * time.Hour))
	if l := tr.FloodRequesters(); len(l) != 0 {
		t.Fatalf("after a day: %+v", l)
	}
}

func TestHealthFloodRequester(t *testing.T) {
	now := repeatT0.Add(24 * time.Hour)
	tr := NewRepeatTracker()
	for i := 0; i < 30; i++ {
		p := floodReq(i, "EE", "77", meshcore.RouteFlood)
		see(tr, p, "g3", now.Add(-time.Duration(i)*time.Minute))
	}
	for i := 0; i < 30; i++ { // earlier in the day, to pass the daily total
		see(tr, floodReq(100+i, "EE", "77", meshcore.RouteFlood), "g3", now.Add(-5*time.Hour-time.Duration(i)*time.Minute))
	}
	tr.Evaluate(now)
	in := HealthInputs{Now: now, RepeatsReady: true, Nodes: healthNodes(), UtilPct: 3,
		Details: map[string]*NodeDetail{}, Radio: DefaultRadio(), FloodRequests: tr.FloodRequesters()}
	h := EvaluateHealth(in)
	if h.Red != 1 || len(h.Devices) != 1 {
		t.Fatalf("want one red device, got %+v", h.Devices)
	}
	d := h.Devices[0]
	if d.SourceHash != "EE" || d.PublicKey != "" || d.PerHour != 30 || d.ChannelPct <= 0 || d.Causes[0].Code != "requests" ||
		!strings.Contains(d.Causes[0].Text, "30 in the last hour") {
		t.Fatalf("device %+v", d)
	}
	// Marked fixed now: it is quiet since, so it drops off.
	in.Fixed = map[string]time.Time{"EE": now}
	if h := EvaluateHealth(in); len(h.Devices) != 0 {
		t.Fatalf("still listed after the fix: %+v", h.Devices)
	}
	// Fixed 20 minutes ago but still at it: 20 since is under the day's
	// minimum, so it stays off until it has kept going for a while.
	in.Fixed = map[string]time.Time{"EE": now.Add(-20*time.Minute - time.Second)}
	if h := EvaluateHealth(in); len(h.Devices) != 0 {
		t.Fatalf("20 since the fix should not list: %+v", h.Devices)
	}
}

// One busy hour by hand (A1, Dec 2026: 18 requests, then nothing) is not a
// poller.
func TestFloodRequestersIgnoreOneBusyHour(t *testing.T) {
	tr := NewRepeatTracker()
	now := repeatT0.Add(24 * time.Hour)
	for i := 0; i < 40; i++ {
		see(tr, floodReq(i, "A1", "0A", meshcore.RouteFlood), "g3", now.Add(-time.Duration(i)*time.Minute))
	}
	tr.Evaluate(now)
	if l := tr.FloodRequesters(); len(l) != 0 {
		t.Fatalf("one busy hour listed: %+v", l)
	}
}
