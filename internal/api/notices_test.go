package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

func getNotices(t *testing.T, base string) []map[string]any {
	t.Helper()
	resp, err := http.Get(base + "/api/notices")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode notices: %v", err)
	}
	return out
}

// An admin puts a "repeating" marker on a node; everyone sees it on
// /api/notices until an admin takes it off. Members can't set one.
func TestNodeNoticeSwitch(t *testing.T) {
	st, base, node, member, admin, cleanup := seedClaimedNode(t)
	defer cleanup()

	if got := getNotices(t, base); len(got) != 0 {
		t.Fatalf("want no notices, got %v", got)
	}
	if resp, _ := member.do("POST", "/api/admin/notices", map[string]any{"pubkey": node, "on": true}, true); resp.StatusCode != 403 {
		t.Fatalf("member set: %d, want 403", resp.StatusCode)
	}
	if resp, _ := admin.do("POST", "/api/admin/notices", map[string]any{"pubkey": "ABCDEF", "on": true}, true); resp.StatusCode != 404 {
		t.Fatalf("unknown node: %d, want 404", resp.StatusCode)
	}
	if resp, _ := admin.do("POST", "/api/admin/notices", map[string]any{"pubkey": "not hex!", "on": true}, true); resp.StatusCode != 400 {
		t.Fatalf("bad key: %d, want 400", resp.StatusCode)
	}
	if resp, b := admin.do("POST", "/api/admin/notices", map[string]any{"pubkey": node, "on": true, "hash": "F8532586", "name": "MyRepeater"}, true); resp.StatusCode != 200 {
		t.Fatalf("admin set: %d %v", resp.StatusCode, b)
	}
	got := getNotices(t, base)
	if len(got) != 1 || got[0]["publicKey"] != node || got[0]["kind"] != "repeating" || got[0]["hash"] != "F8532586" {
		t.Fatalf("notices after set: %v", got)
	}
	// Survives a cache reload (it's in the DB, not just memory).
	if n, ok := st.NodeNoticeFor(node); !ok || n.Kind != "repeating" {
		t.Fatalf("store: %+v %v", n, ok)
	}
	if resp, _ := admin.do("POST", "/api/admin/notices", map[string]any{"pubkey": node, "on": false}, true); resp.StatusCode != 200 {
		t.Fatalf("admin clear: %d", resp.StatusCode)
	}
	if got := getNotices(t, base); len(got) != 0 {
		t.Fatalf("notices after clear: %v", got)
	}
	// The admin log words it.
	entries, _, err := st.AdminLog("", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, e := range entries {
		if e.Summary == "Put a “repeating advert” marker on MyRepeater on the maps" || e.Summary == "Took the “repeating advert” marker off node "+node[:12]+"…" {
			found++
		}
	}
	if found != 2 {
		t.Fatalf("admin log entries: %+v", entries)
	}
}
