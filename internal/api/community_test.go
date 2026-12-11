package api

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/community"
	"github.com/jjkroell/ridgeline/internal/meshcore"
	"github.com/jjkroell/ridgeline/internal/store"
)

func newCommunityEnv(t *testing.T, enabled bool) (*store.Store, string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", "")
	if enabled {
		cs, err := community.Open(filepath.Join(t.TempDir(), "community.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })
		srv.SetCommunity(cs)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); st.Close() })
	return st, ts.URL
}

func TestCommunityOffByDefault(t *testing.T) {
	_, base := newCommunityEnv(t, false)
	c := newClient(t, base)
	if resp, _ := c.do("GET", "/api/community/wiki", nil, false); resp.StatusCode != 404 {
		t.Fatalf("disabled wiki = %d, want 404", resp.StatusCode)
	}
	if _, h := c.do("GET", "/api/health", nil, false); h["community"] != nil {
		t.Fatalf("health advertises community while off: %v", h)
	}
}

func TestCommunityFlow(t *testing.T) {
	st, base := newCommunityEnv(t, true)

	pkt, _ := meshcore.DecodeHex(claimAdvertHex)
	node := pkt.Advert.PublicKey
	if err := st.Record(store.Observation{Packet: pkt, RawHex: claimAdvertHex, ReceivedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	admin := newClient(t, base) // first account = admin
	admin.do("POST", "/api/auth/register", map[string]string{"email": "admin@example.com", "password": "hunter2hunter2", "displayName": "ADMIN"}, false)
	alice := newClient(t, base)
	_, ab := alice.do("POST", "/api/auth/register", map[string]string{"email": "alice@example.com", "password": "hunter2hunter2", "displayName": "ALICE"}, false)
	aliceID := int64(alice.user(ab)["id"].(float64))
	bob := newClient(t, base)
	bob.do("POST", "/api/auth/register", map[string]string{"email": "bob@example.com", "password": "hunter2hunter2", "displayName": "BOB"}, false)
	anon := newClient(t, base)

	if _, h := anon.do("GET", "/api/health", nil, false); h["community"] != "on" {
		t.Fatalf("health should advertise community: %v", h)
	}

	// ---- wiki ----
	page := map[string]any{"title": "Getting started", "body": "Hello [[node:" + node[:8] + "]]", "baseRev": 0}
	if resp, _ := anon.do("PUT", "/api/community/wiki/getting-started", page, true); resp.StatusCode != 401 {
		t.Fatalf("anonymous save = %d, want 401", resp.StatusCode)
	}
	if resp, _ := alice.do("PUT", "/api/community/wiki/getting-started", page, false); resp.StatusCode != 403 {
		t.Fatalf("save without CSRF = %d, want 403", resp.StatusCode)
	}
	if resp, _ := alice.do("PUT", "/api/community/wiki/Bad Slug", page, true); resp.StatusCode != 400 {
		t.Fatalf("bad slug = %d, want 400", resp.StatusCode)
	}
	resp, p := alice.do("PUT", "/api/community/wiki/getting-started", page, true)
	if resp.StatusCode != 200 || !strings.Contains(p["html"].(string), `href="/nodes/`+node[:8]+`"`) {
		t.Fatalf("save = %d %v", resp.StatusCode, p)
	}
	// Bob edits from rev 1; Alice, still on rev 1, is refused rather than overwriting.
	if resp, _ := bob.do("PUT", "/api/community/wiki/getting-started", map[string]any{"title": "Getting started", "body": "v2", "baseRev": 1}, true); resp.StatusCode != 200 {
		t.Fatalf("bob edit = %d", resp.StatusCode)
	}
	if resp, _ := alice.do("PUT", "/api/community/wiki/getting-started", map[string]any{"title": "x", "body": "v2b", "baseRev": 1}, true); resp.StatusCode != 409 {
		t.Fatalf("stale edit = %d, want 409", resp.StatusCode)
	}
	// Lock: admin only; then members can't edit, page says so.
	if resp, _ := bob.do("POST", "/api/community/wiki/getting-started/lock", map[string]bool{"locked": true}, true); resp.StatusCode != 403 {
		t.Fatalf("member lock = %d, want 403", resp.StatusCode)
	}
	admin.do("POST", "/api/community/wiki/getting-started/lock", map[string]bool{"locked": true}, true)
	if _, g := bob.do("GET", "/api/community/wiki/getting-started", nil, false); g["canEdit"] != false {
		t.Fatalf("locked page editable by member: %v", g["canEdit"])
	}
	if resp, _ := bob.do("PUT", "/api/community/wiki/getting-started", map[string]any{"title": "x", "body": "v3", "baseRev": 2}, true); resp.StatusCode != 403 {
		t.Fatalf("locked edit = %d, want 403", resp.StatusCode)
	}
	if _, h := anon.do("GET", "/api/community/wiki/getting-started/history", nil, false); len(h["revisions"].([]any)) != 2 {
		t.Fatalf("history %v", h)
	}

	// ---- forum ----
	if resp, _ := alice.do("POST", "/api/community/forum/c/announcements", map[string]string{"title": "Hi all", "body": "x"}, true); resp.StatusCode != 403 {
		t.Fatalf("member announcement = %d, want 403", resp.StatusCode)
	}
	if resp, _ := alice.do("POST", "/api/community/forum/c/nodes", map[string]string{"title": "Hi all", "body": "x"}, true); resp.StatusCode != 404 {
		t.Fatalf("thread in unlisted category = %d, want 404", resp.StatusCode)
	}
	// New accounts can't post off-site links on day one; admins can.
	if resp, _ := alice.do("POST", "/api/community/forum/c/help", map[string]string{"title": "Antenna", "body": "see https://spam.example"}, true); resp.StatusCode != 403 {
		t.Fatalf("new-account link = %d, want 403", resp.StatusCode)
	}
	if resp, _ := admin.do("POST", "/api/community/forum/c/help", map[string]string{"title": "Links", "body": "https://ok.example"}, true); resp.StatusCode != 200 {
		t.Fatalf("admin link = %d", resp.StatusCode)
	}
	resp, th := alice.do("POST", "/api/community/forum/c/help", map[string]string{"title": "Which antenna?", "body": "For a **repeater**"}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("new thread = %d %v", resp.StatusCode, th)
	}
	tid := strconv.Itoa(int(th["id"].(float64)))
	_, reply := bob.do("POST", "/api/community/forum/t/"+tid, map[string]string{"body": "<script>alert(1)</script> a collinear"}, true)
	if h := reply["html"].(string); strings.Contains(h, "<script") {
		t.Fatalf("reply rendered raw html: %s", h)
	}
	rid := strconv.Itoa(int(reply["id"].(float64)))
	if resp, _ := alice.do("PATCH", "/api/community/forum/p/"+rid, map[string]string{"body": "edited"}, true); resp.StatusCode != 403 {
		t.Fatalf("edit someone else's post = %d, want 403", resp.StatusCode)
	}
	if resp, _ := alice.do("DELETE", "/api/community/forum/p/"+rid, nil, true); resp.StatusCode != 403 {
		t.Fatalf("delete someone else's post = %d, want 403", resp.StatusCode)
	}
	if resp, _ := alice.do("POST", "/api/community/forum/p/"+rid+"/report", map[string]string{"reason": "rude"}, true); resp.StatusCode != 200 {
		t.Fatalf("report = %d", resp.StatusCode)
	}
	if resp, _ := bob.do("GET", "/api/community/reports", nil, false); resp.StatusCode != 403 {
		t.Fatalf("member reads reports = %d, want 403", resp.StatusCode)
	}
	if _, reps := admin.do("GET", "/api/community/reports", nil, false); len(reps["reports"].([]any)) != 1 {
		t.Fatalf("reports %v", reps)
	}
	admin.do("DELETE", "/api/community/forum/p/"+rid, nil, true)
	_, tv := anon.do("GET", "/api/community/forum/t/"+tid, nil, false)
	posts := tv["posts"].([]any)
	if len(posts) != 2 || posts[1].(map[string]any)["hidden"] != "moderator" || posts[1].(map[string]any)["body"] != "" {
		t.Fatalf("removed post should show as removed with no body: %v", posts)
	}
	// Hidden threads disappear for everyone but admins.
	admin.do("POST", "/api/community/forum/t/"+tid+"/mod", map[string]bool{"hidden": true}, true)
	if resp, _ := anon.do("GET", "/api/community/forum/t/"+tid, nil, false); resp.StatusCode != 404 {
		t.Fatalf("hidden thread = %d, want 404", resp.StatusCode)
	}
	if resp, _ := admin.do("GET", "/api/community/forum/t/"+tid, nil, false); resp.StatusCode != 200 {
		t.Fatalf("admin hidden thread = %d", resp.StatusCode)
	}

	// ---- node discussion ----
	if _, d := anon.do("GET", "/api/community/nodes/"+node, nil, false); d["thread"] != nil {
		t.Fatalf("empty discussion %v", d)
	}
	if resp, _ := bob.do("POST", "/api/community/nodes/"+strings.Repeat("A", 64), map[string]string{"body": "hi"}, true); resp.StatusCode != 404 {
		t.Fatalf("unknown node = %d, want 404", resp.StatusCode)
	}
	_, np := bob.do("POST", "/api/community/nodes/"+node, map[string]string{"body": "Down since Tuesday?"}, true)
	npid := strconv.Itoa(int(np["id"].(float64)))
	// Before Alice owns the node she can't remove Bob's post…
	if resp, _ := alice.do("DELETE", "/api/community/forum/p/"+npid, nil, true); resp.StatusCode != 403 {
		t.Fatalf("non-owner removal = %d, want 403", resp.StatusCode)
	}
	// …once she is its verified owner, she can.
	admin.do("POST", "/api/admin/users/flags", map[string]any{"id": aliceID, "isAdmin": false, "canClaim": true}, true)
	alice.do("GET", "/api/auth/me", nil, false)
	_, cb := alice.do("POST", "/api/claims", map[string]string{"pubkey": node}, true)
	if v, err := st.VerifyPendingClaims(node, "Repeater "+cb["code"].(string)); err != nil || len(v) != 1 {
		t.Fatalf("verify claim: %v", err)
	}
	if resp, _ := alice.do("DELETE", "/api/community/forum/p/"+npid, nil, true); resp.StatusCode != 200 {
		t.Fatalf("owner removal = %d, want 200", resp.StatusCode)
	}
	if _, cts := anon.do("GET", "/api/community/node-counts", nil, false); len(cts["counts"].(map[string]any)) != 0 {
		t.Fatalf("a discussion with no visible posts shouldn't be counted: %v", cts)
	}

	// ---- search ----
	if _, hits := anon.do("GET", "/api/community/search?q=getting", nil, false); len(hits["hits"].([]any)) != 1 {
		t.Fatalf("search %v", hits)
	}
}
