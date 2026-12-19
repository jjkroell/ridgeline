package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/analytics"
	"github.com/jjkroell/ridgeline/internal/meshcore"
	"github.com/jjkroell/ridgeline/internal/store"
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

// A signed-in user hides a marker on their own maps; it comes back when an
// admin takes the marker off (and would show again if re-marked).
func TestNoticeHidePerUser(t *testing.T) {
	_, base, node, member, admin, cleanup := seedClaimedNode(t)
	defer cleanup()
	anon := newClient(t, base)

	if resp, _ := member.do("POST", "/api/account/notice-hides", map[string]any{"pubkey": node, "hidden": true}, true); resp.StatusCode != 404 {
		t.Fatalf("hide unmarked node: %d, want 404", resp.StatusCode)
	}
	admin.do("POST", "/api/admin/notices", map[string]any{"pubkey": node, "on": true}, true)

	if resp, _ := anon.do("POST", "/api/account/notice-hides", map[string]any{"pubkey": node, "hidden": true}, false); resp.StatusCode != 401 {
		t.Fatalf("anon hide: %d, want 401", resp.StatusCode)
	}
	if resp, _ := member.do("POST", "/api/account/notice-hides", map[string]any{"pubkey": node, "hidden": true}, false); resp.StatusCode != 403 {
		t.Fatalf("hide without CSRF: %d, want 403", resp.StatusCode)
	}
	if resp, _ := member.do("POST", "/api/account/notice-hides", map[string]any{"pubkey": node, "hidden": true}, true); resp.StatusCode != 200 {
		t.Fatalf("hide: %d", resp.StatusCode)
	}
	hidden := func(c *authTestClient) []any {
		_, b := c.do("GET", "/api/account/notice-hides", nil, false)
		h, _ := b["hidden"].([]any)
		return h
	}
	if h := hidden(member); len(h) != 1 || h[0] != node {
		t.Fatalf("member hides: %v", h)
	}
	if h := hidden(admin); len(h) != 0 {
		t.Fatalf("hide leaked to another account: %v", h)
	}
	// Still on the public list: hiding is per user, filtered in the browser.
	if got := getNotices(t, base); len(got) != 1 {
		t.Fatalf("public notices: %v", got)
	}
	// Show again.
	member.do("POST", "/api/account/notice-hides", map[string]any{"pubkey": node, "hidden": false}, true)
	if h := hidden(member); len(h) != 0 {
		t.Fatalf("after unhide: %v", h)
	}
	// Hide, then the admin takes the marker off: the hide goes too.
	member.do("POST", "/api/account/notice-hides", map[string]any{"pubkey": node, "hidden": true}, true)
	admin.do("POST", "/api/admin/notices", map[string]any{"pubkey": node, "on": false}, true)
	if h := hidden(member); len(h) != 0 {
		t.Fatalf("hide survived the marker being taken off: %v", h)
	}
}

// The verified owner of a marked node is emailed when the marker goes on and
// again when it comes off; re-saving an existing marker sends nothing, and an
// unclaimed node emails nobody.
func TestNodeNoticeEmailsOwner(t *testing.T) {
	st, base, fm, cleanup := mailEnv(t)
	defer cleanup()

	pkt, err := meshcore.DecodeHex(claimAdvertHex)
	if err != nil || pkt.Advert == nil {
		t.Fatalf("decode advert: %v", err)
	}
	node := pkt.Advert.PublicKey
	if err := st.Record(store.Observation{Packet: pkt, RawHex: claimAdvertHex, ReceivedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	admin := newClient(t, base)
	admin.do("POST", "/api/auth/register", map[string]string{"email": "admin@example.com", "password": "hunter2hunter2"}, false)
	adminUser, _, _ := st.GetUserByEmail("admin@example.com")
	st.MarkEmailVerified(adminUser.ID)
	admin.do("POST", "/api/auth/login", map[string]string{"email": "admin@example.com", "password": "hunter2hunter2"}, false)

	set := func(on bool) {
		t.Helper()
		if resp, b := admin.do("POST", "/api/admin/notices", map[string]any{"pubkey": node, "on": on}, true); resp.StatusCode != 200 {
			t.Fatalf("set %v: %d %v", on, resp.StatusCode, b)
		}
	}
	wait := func(n int) []sentMail {
		t.Helper()
		for i := 0; i < 50 && len(fm.ofKind("node-notice")) < n; i++ {
			time.Sleep(10 * time.Millisecond)
		}
		return fm.ofKind("node-notice")
	}

	// Unclaimed: nobody to tell.
	set(true)
	set(false)
	if got := wait(1); len(got) != 0 {
		t.Fatalf("unclaimed node emailed: %+v", got)
	}

	owner, err := st.CreateUser("owner@example.com", "x", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	st.MarkEmailVerified(owner.ID)
	if _, err := st.CreateVerifiedClaim(node, owner.ID); err != nil {
		t.Fatal(err)
	}

	set(true)
	set(true) // re-saved: no second email
	got := wait(1)
	if len(got) != 1 || got[0].to != "owner@example.com" || !strings.Contains(got[0].subject, "keeps sending the same advert") ||
		!strings.Contains(got[0].text, "/nodes/"+node) {
		t.Fatalf("on email: %+v", got)
	}
	set(false)
	got = wait(2)
	if len(got) != 2 || !strings.Contains(got[1].subject, "marker is off") || !strings.Contains(got[1].text, "looks fixed") {
		t.Fatalf("off email: %+v", got)
	}
}

// A direct message's one-byte hashes name the known nodes they could be.
func TestMatchRepeatKeys(t *testing.T) {
	st, _, _, cleanup := mailEnv(t)
	defer cleanup()
	pkt, _ := meshcore.DecodeHex(claimAdvertHex)
	if err := st.Record(store.Observation{Packet: pkt, RawHex: claimAdvertHex, ReceivedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	srv := &Server{store: st}
	key := strings.ToUpper(pkt.Advert.PublicKey)
	got := srv.matchRepeatKeys([]analytics.Repeat{{SourceHash: key[:2], DestHash: "00"}})
	if len(got[0].SourceNodes) != 1 || got[0].SourceNodes[0].PublicKey != key || got[0].SourceNodes[0].Name == "" {
		t.Fatalf("source matches: %+v", got[0].SourceNodes)
	}
	if len(got[0].DestNodes) != 0 {
		t.Fatalf("dest matches: %+v", got[0].DestNodes)
	}
}
