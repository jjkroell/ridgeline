package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jjkroell/ridgeline/internal/community"
	"github.com/jjkroell/ridgeline/internal/store"
)

const testInboundSecret = "s3cret-s3cret-s3cret-s3cret-s3cret-1"

func postInbound(t *testing.T, base, secret string, items ...map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"items": items})
	resp, err := http.Post(base+"/api/community/inbound/"+secret, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestContactInboundReply(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	cs, err := community.Open(filepath.Join(t.TempDir(), "community.db"))
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", "")
	fm := &fakeMailer{base: "https://ridgeline.example"}
	srv.SetMailer(fm)
	srv.SetContactTo("team@example.org")
	srv.SetCommunity(cs)
	if err := srv.SetInbound("Reply.Example.org", testInboundSecret); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); st.Close(); cs.Close() })

	admin := newClient(t, ts.URL)
	admin.do("POST", "/api/auth/register", map[string]string{"email": "admin@example.com", "password": "hunter2hunter2", "displayName": "ADMIN"}, false)
	newClient(t, ts.URL).do("POST", "/api/contact", map[string]string{"name": "Pat", "email": "pat@visitor.example", "message": "Is VA7XX down?"}, false)
	_, cat := admin.do("GET", "/api/community/forum/c/inbox", nil, false)
	tid := strconv.Itoa(int(cat["threads"].([]any)[0].(map[string]any)["id"].(float64)))

	// Our reply carries a per-thread reply address.
	admin.do("POST", "/api/community/forum/t/"+tid+"/reply-sender", map[string]string{"body": "Checking Saturday."}, true)
	sent := fm.ofKind("contact-reply")
	if len(sent) != 1 || !strings.HasSuffix(sent[0].replyTo, "@reply.example.org") || !strings.HasPrefix(sent[0].replyTo, "c-") {
		t.Fatalf("reply-to = %+v", sent)
	}
	addr := sent[0].replyTo
	// A second reply on the same thread reuses the address.
	admin.do("POST", "/api/community/forum/t/"+tid+"/reply-sender", map[string]string{"body": "Also: bring a ladder."}, true)
	if got := fm.ofKind("contact-reply")[1].replyTo; got != addr {
		t.Fatalf("second reply-to %q, want %q", got, addr)
	}

	item := map[string]any{
		"MessageId":                "<abc@visitor.example>",
		"From":                     map[string]any{"Address": "Pat@Visitor.example", "Name": "Pat"},
		"To":                       []any{map[string]any{"Address": addr}},
		"Recipients":               []any{strings.ToUpper(addr)}, // plain string form, odd case
		"Subject":                  "Re: your message",
		"ExtractedMarkdownMessage": "Thanks! <script>alert(1)</script> It came back at 3pm.",
		"RawTextBody":              "Thanks!\n\nOn Thu, Ridgeline wrote:\n> Checking Saturday.",
		"SpamScore":                1.2,
	}
	// Wrong secret: 404, nothing filed.
	if code, _ := postInbound(t, ts.URL, "nope-"+testInboundSecret, item); code != 404 {
		t.Fatalf("wrong secret = %d", code)
	}
	code, out := postInbound(t, ts.URL, testInboundSecret, item)
	if code != 200 || out["filed"] != float64(1) {
		t.Fatalf("inbound = %d %v", code, out)
	}
	// Retry of the same email: not filed twice.
	if _, out := postInbound(t, ts.URL, testInboundSecret, item); out["filed"] != float64(0) {
		t.Fatalf("duplicate filed: %v", out)
	}

	_, tv := admin.do("GET", "/api/community/forum/t/"+tid, nil, false)
	posts := tv["posts"].([]any)
	last := posts[len(posts)-1].(map[string]any)
	if last["kind"] != "inbound" || last["author"].(map[string]any)["name"] != "Pat" {
		t.Fatalf("inbound post = %v", last)
	}
	if h := last["html"].(string); strings.Contains(h, "<script") {
		t.Fatalf("raw HTML from email rendered: %s", h)
	}
	if c := tv["contact"].(map[string]any); c["lastInboundAt"] == nil || c["waiting"] != true {
		t.Fatalf("contact not marked waiting: %v", c)
	}
	_, idx := admin.do("GET", "/api/community/forum", nil, false)
	if idx["unansweredContacts"] != float64(1) {
		t.Fatalf("waiting-on-us count = %v, want 1", idx["unansweredContacts"])
	}
	if h := fm.ofKind("contact-inbound"); len(h) != 1 || h[0].to != "team@example.org" || !strings.Contains(h[0].text, "/forum/t/"+tid) {
		t.Fatalf("heads-up = %+v", h)
	}
	// An admin can't edit the sender's words.
	pid := strconv.Itoa(int(last["id"].(float64)))
	if resp, _ := admin.do("PATCH", "/api/community/forum/p/"+pid, map[string]string{"body": "x"}, true); resp.StatusCode != 403 {
		t.Fatalf("edit inbound post = %d, want 403", resp.StatusCode)
	}

	// From someone else, Brevo extraction empty: quoted text stripped, flagged.
	other := map[string]any{
		"MessageId": "<def@elsewhere>", "From": map[string]any{"Address": "someone@else.example"},
		"Recipients":  []any{map[string]any{"Address": addr}},
		"RawTextBody": "Forwarded note.\n\nOn Thu, Pat wrote:\n> old", "ExtractedMarkdownMessage": "",
		"Attachments": []any{map[string]any{"Name": "photo.jpg"}},
	}
	postInbound(t, ts.URL, testInboundSecret, other)
	_, tv = admin.do("GET", "/api/community/forum/t/"+tid, nil, false)
	posts = tv["posts"].([]any)
	body := posts[len(posts)-1].(map[string]any)["body"].(string)
	if !strings.HasPrefix(body, "Forwarded note.") || strings.Contains(body, "> old") ||
		!strings.Contains(body, "someone@else.example") || !strings.Contains(body, "1 attachment not kept") {
		t.Fatalf("other-sender body = %q", body)
	}

	// Unknown code, wrong domain, spam: dropped.
	for _, bad := range []map[string]any{
		{"MessageId": "<1>", "Recipients": []any{"c-aaaaaaaaaaaaaaaa@reply.example.org"}, "ExtractedMarkdownMessage": "x"},
		{"MessageId": "<2>", "Recipients": []any{strings.Replace(addr, "reply.example.org", "evil.example", 1)}, "ExtractedMarkdownMessage": "x"},
		{"MessageId": "<3>", "Recipients": []any{addr}, "ExtractedMarkdownMessage": "buy now", "SpamScore": 9.5},
	} {
		if _, out := postInbound(t, ts.URL, testInboundSecret, bad); out["filed"] != float64(0) {
			t.Fatalf("filed %v", bad)
		}
	}

	// Answering again clears "waiting on us".
	admin.do("POST", "/api/community/forum/t/"+tid+"/reply-sender", map[string]string{"body": "Fixed."}, true)
	if _, idx := admin.do("GET", "/api/community/forum", nil, false); idx["unansweredContacts"] != float64(0) {
		t.Fatalf("after answering, count = %v", idx["unansweredContacts"])
	}
}

func TestSetInboundValidates(t *testing.T) {
	srv := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", "")
	for _, c := range []struct{ d, s string }{{"reply.x", ""}, {"", testInboundSecret}, {"reply.x", "short"}, {"reply.x", testInboundSecret + "/x"}} {
		if srv.SetInbound(c.d, c.s) == nil {
			t.Errorf("SetInbound(%q, %q) accepted", c.d, c.s)
		}
	}
	if srv.SetInbound("", "") != nil || srv.SetInbound("reply.x", testInboundSecret) != nil {
		t.Error("valid settings refused")
	}
}

// An admins-only wiki page is invisible to everyone else: page, history,
// revisions, index, search, edits, revert — and can't be revived by them.
func TestWikiAdminOnly(t *testing.T) {
	st, base, _ := inboxEnv(t)
	admin := newClient(t, base)
	admin.do("POST", "/api/auth/register", map[string]string{"email": "admin@example.com", "password": "hunter2hunter2", "displayName": "ADMIN"}, false)
	member := verifiedMember(t, st, base, "m@example.com", "VA7MEM")
	anon := newClient(t, base)

	if resp, _ := admin.do("PUT", "/api/community/wiki/inbox-howto", map[string]any{"title": "Inbox howto", "body": "secretword workflow", "baseRev": 0}, true); resp.StatusCode != 200 {
		t.Fatalf("save = %d", resp.StatusCode)
	}
	if resp, _ := member.do("POST", "/api/community/wiki/inbox-howto/visibility", map[string]bool{"adminOnly": true}, true); resp.StatusCode != 403 {
		t.Fatalf("member visibility = %d, want 403", resp.StatusCode)
	}
	if resp, _ := admin.do("POST", "/api/community/wiki/inbox-howto/visibility", map[string]bool{"adminOnly": true}, true); resp.StatusCode != 200 {
		t.Fatalf("admin visibility = %d", resp.StatusCode)
	}
	for _, c := range []*authTestClient{member, anon} {
		for _, path := range []string{"/api/community/wiki/inbox-howto", "/api/community/wiki/inbox-howto/history", "/api/community/wiki/inbox-howto/rev/1"} {
			if resp, _ := c.do("GET", path, nil, false); resp.StatusCode != 404 {
				t.Fatalf("GET %s = %d, want 404", path, resp.StatusCode)
			}
		}
		_, list := c.do("GET", "/api/community/wiki", nil, false)
		if n := len(list["pages"].([]any)); n != 0 {
			t.Fatalf("index shows %d pages", n)
		}
		_, sr := c.do("GET", "/api/community/search?q=secretword", nil, false)
		if n := len(sr["hits"].([]any)); n != 0 {
			t.Fatalf("search found the page")
		}
	}
	if resp, _ := member.do("PUT", "/api/community/wiki/inbox-howto", map[string]any{"title": "x", "body": "y", "baseRev": 1}, true); resp.StatusCode != 404 {
		t.Fatalf("member edit = %d, want 404", resp.StatusCode)
	}
	if resp, _ := member.do("PUT", "/api/community/wiki/inbox-howto", map[string]any{"title": "x", "body": "y", "baseRev": 0}, true); resp.StatusCode != 404 {
		t.Fatalf("member create-over = %d, want 404", resp.StatusCode)
	}
	if resp, _ := member.do("POST", "/api/community/wiki/inbox-howto/revert", map[string]int{"rev": 1}, true); resp.StatusCode != 404 {
		t.Fatalf("member revert = %d, want 404", resp.StatusCode)
	}
	// Admin sees it, flagged; deleted, a member still can't bring it back.
	_, pg := admin.do("GET", "/api/community/wiki/inbox-howto", nil, false)
	if pg["adminOnly"] != true {
		t.Fatalf("admin view %v", pg["adminOnly"])
	}
	_, sr := admin.do("GET", "/api/community/search?q=secretword", nil, false)
	if len(sr["hits"].([]any)) != 1 {
		t.Fatal("admin search misses the page")
	}
	admin.do("DELETE", "/api/community/wiki/inbox-howto", nil, true)
	if resp, _ := member.do("PUT", "/api/community/wiki/inbox-howto", map[string]any{"title": "x", "body": "y", "baseRev": 0}, true); resp.StatusCode != 404 {
		t.Fatalf("member revive deleted admin page = %d, want 404", resp.StatusCode)
	}
}
