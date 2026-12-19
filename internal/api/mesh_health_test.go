package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/analytics"
	"github.com/jjkroell/ridgeline/internal/meshcore"
	"github.com/jjkroell/ridgeline/internal/store"
)

// The public meter names a device only once an admin has confirmed it.
func TestMeshHealthPublicNamesOnlyConfirmed(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pkt, err := meshcore.DecodeHex(claimAdvertHex)
	if err != nil || pkt.Advert == nil {
		t.Fatalf("decode advert: %v", err)
	}
	if err := st.Record(store.Observation{Packet: pkt, RawHex: claimAdvertHex, ReceivedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	node := strings.ToUpper(pkt.Advert.PublicKey)
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", "")
	mon := analytics.NewHealthMonitor()
	srv.SetHealthMonitor(mon)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	get := func() analytics.MeshHealth {
		t.Helper()
		resp, err := http.Get(ts.URL + "/api/mesh-health")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var h analytics.MeshHealth
		if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
			t.Fatal(err)
		}
		return h
	}
	if h := get(); h.Ready || len(h.Devices) != 0 {
		t.Fatalf("before first evaluation: %+v", h)
	}
	mon.Set(analytics.MeshHealth{Ready: true, Score: 80, Band: "green", Red: 1,
		Devices: []analytics.HealthDevice{{PublicKey: node, Name: "MyRepeater", Role: "Repeater", Band: "red", Claimed: true,
			Causes: []analytics.HealthCause{{Code: "loop", Text: "Sending the same packet over and over"}}}}})

	d := get().Devices[0]
	if d.PublicKey != "" || d.Name != "" || d.Named || d.Claimed || d.Role != "Repeater" || len(d.Causes) != 1 {
		t.Fatalf("unconfirmed device leaked: %+v", d)
	}
	if err := st.SetHealthNamed(node, true, 1, time.Now()); err != nil {
		t.Fatal(err)
	}
	d = get().Devices[0]
	if d.PublicKey != node || d.Name != "MyRepeater" || !d.Named || d.Claimed {
		t.Fatalf("confirmed device: %+v", d)
	}
	if err := st.SetHealthNamed(node, false, 1, time.Now()); err != nil {
		t.Fatal(err)
	}
	if d = get().Devices[0]; d.Name != "" {
		t.Fatalf("withdrawn still named: %+v", d)
	}
}

// Only an admin can name a device; the admin log words it.
func TestMeshHealthNameSwitch(t *testing.T) {
	st, _, node, member, admin, cleanup := seedClaimedNode(t)
	defer cleanup()
	if resp, _ := member.do("POST", "/api/admin/mesh-health/name", map[string]any{"pubkey": node, "on": true}, true); resp.StatusCode != 403 {
		t.Fatalf("member: %d, want 403", resp.StatusCode)
	}
	if resp, _ := admin.do("POST", "/api/admin/mesh-health/name", map[string]any{"pubkey": strings.Repeat("AB", 32), "on": true}, true); resp.StatusCode != 404 {
		t.Fatalf("unknown node: %d, want 404", resp.StatusCode)
	}
	if resp, _ := admin.do("POST", "/api/admin/mesh-health/name", map[string]any{"pubkey": "ABCD", "on": true}, true); resp.StatusCode != 400 {
		t.Fatalf("short key: %d, want 400", resp.StatusCode)
	}
	if resp, b := admin.do("POST", "/api/admin/mesh-health/name", map[string]any{"pubkey": node, "on": true, "name": "MyRepeater"}, true); resp.StatusCode != 200 {
		t.Fatalf("admin name: %d %v", resp.StatusCode, b)
	}
	if !st.HealthNamed(node) {
		t.Fatal("not stored")
	}
	if resp, _ := admin.do("POST", "/api/admin/mesh-health/name", map[string]any{"pubkey": node, "on": false}, true); resp.StatusCode != 200 || st.HealthNamed(node) {
		t.Fatalf("withdraw: %d", resp.StatusCode)
	}
	entries, _, err := st.AdminLog("", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, e := range entries {
		if e.Summary == "Named MyRepeater on the public mesh health meter" || strings.HasPrefix(e.Summary, "Stopped naming node ") {
			found++
		}
	}
	if found != 2 {
		t.Fatalf("admin log: %+v", entries)
	}
}

// Only an admin can mark a device fixed; it re-scores at once and is logged.
func TestMeshHealthFixedSwitch(t *testing.T) {
	st, _, node, member, admin, cleanup := seedClaimedNode(t)
	defer cleanup()
	body := map[string]any{"pubkey": node, "on": true, "name": "MyRepeater"}
	if resp, _ := member.do("POST", "/api/admin/mesh-health/fixed", body, true); resp.StatusCode != 403 {
		t.Fatalf("member: %d, want 403", resp.StatusCode)
	}
	if resp, _ := admin.do("POST", "/api/admin/mesh-health/fixed", map[string]any{"pubkey": "ABCD", "on": true}, true); resp.StatusCode != 400 {
		t.Fatalf("short key: %d, want 400", resp.StatusCode)
	}
	if resp, b := admin.do("POST", "/api/admin/mesh-health/fixed", body, true); resp.StatusCode != 200 {
		t.Fatalf("admin fixed: %d %v", resp.StatusCode, b)
	}
	if _, ok := st.HealthFixed(time.Now())[node]; !ok {
		t.Fatal("not stored")
	}
	resp, b := admin.do("GET", "/api/admin/mesh-health", nil, false)
	fixed, _ := b["fixed"].([]any)
	if resp.StatusCode != 200 || len(fixed) != 1 || fixed[0].(map[string]any)["publicKey"] != node {
		t.Fatalf("admin view: %d %v", resp.StatusCode, b["fixed"])
	}
	if resp, _ := admin.do("POST", "/api/admin/mesh-health/fixed", map[string]any{"pubkey": node, "on": false, "name": "MyRepeater"}, true); resp.StatusCode != 200 || len(st.HealthFixed(time.Now())) != 0 {
		t.Fatalf("undo: %d", resp.StatusCode)
	}
	entries, _, err := st.AdminLog("", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, e := range entries {
		if e.Summary == "Marked MyRepeater fixed on the mesh health meter" || e.Summary == "Undid the fixed mark on MyRepeater on the mesh health meter" {
			found++
		}
	}
	if found != 2 {
		t.Fatalf("admin log: %+v", entries)
	}
}
