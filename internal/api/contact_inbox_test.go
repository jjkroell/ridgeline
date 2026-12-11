package api

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jjkroell/ridgeline/internal/community"
	"github.com/jjkroell/ridgeline/internal/store"
)

func TestContactInbox(t *testing.T) {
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
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); st.Close(); cs.Close() })

	admin := newClient(t, ts.URL) // first account: admin, verified without mail
	admin.do("POST", "/api/auth/register", map[string]string{"email": "admin@example.com", "password": "hunter2hunter2", "displayName": "ADMIN"}, false)
	member := newClient(t, ts.URL)
	member.do("POST", "/api/auth/register", map[string]string{"email": "m@example.com", "password": "hunter2hunter2", "displayName": "MEMBER"}, false)
	if u, ok, _ := st.GetUserByEmail("m@example.com"); ok {
		_ = st.MarkEmailVerified(u.ID)
	}
	member.do("POST", "/api/auth/login", map[string]string{"email": "m@example.com", "password": "hunter2hunter2"}, false)
	anon := newClient(t, ts.URL)

	// The form files a thread and only notifies the mailbox (no message is
	// emailed in place of the thread).
	if resp := postContact(t, ts.URL, `{"name":"Pat","email":"pat@visitor.example","message":"My repeater VA7XX is down.\nCan you look?"}`); resp.StatusCode != 200 {
		t.Fatalf("contact = %d", resp.StatusCode)
	}
	notes := fm.ofKind("contact")
	if len(notes) != 1 || notes[0].to != "team@example.org" || !strings.Contains(notes[0].text, "/forum/t/") {
		t.Fatalf("expected one heads-up to the team with a thread link: %+v", notes)
	}

	// Admins see the inbox; members and visitors don't, by any route.
	_, idx := admin.do("GET", "/api/community/forum", nil, false)
	if idx["unansweredContacts"] != float64(1) {
		t.Fatalf("unanswered = %v", idx["unansweredContacts"])
	}
	_, cat := admin.do("GET", "/api/community/forum/c/inbox", nil, false)
	threads := cat["threads"].([]any)
	if len(threads) != 1 {
		t.Fatalf("inbox threads %v", threads)
	}
	th := threads[0].(map[string]any)
	tid := strconv.Itoa(int(th["id"].(float64)))
	if th["author"].(map[string]any)["name"] != "Pat" || !strings.HasPrefix(th["title"].(string), "Pat: My repeater VA7XX is down.") {
		t.Fatalf("thread shows the visitor: %v", th)
	}
	for _, c := range []*authTestClient{member, anon} {
		if resp, _ := c.do("GET", "/api/community/forum/t/"+tid, nil, false); resp.StatusCode != 404 {
			t.Fatalf("non-admin reads inbox thread = %d, want 404", resp.StatusCode)
		}
		if resp, _ := c.do("GET", "/api/community/forum/c/inbox", nil, false); resp.StatusCode != 404 {
			t.Fatalf("non-admin reads inbox = %d, want 404", resp.StatusCode)
		}
		_, idx := c.do("GET", "/api/community/forum", nil, false)
		for _, cc := range idx["categories"].([]any) {
			if cc.(map[string]any)["slug"] == "inbox" {
				t.Fatal("inbox listed for a non-admin")
			}
		}
		if len(idx["recent"].([]any)) != 0 || idx["unansweredContacts"] != nil {
			t.Fatalf("inbox leaks through recent/count: %v", idx)
		}
		if _, h := c.do("GET", "/api/community/search?q=repeater", nil, false); len(h["hits"].([]any)) != 0 {
			t.Fatalf("inbox leaks through search: %v", h)
		}
	}
	if resp, _ := member.do("POST", "/api/community/forum/t/"+tid+"/reply-sender", map[string]string{"body": "hi"}, true); resp.StatusCode != 403 {
		t.Fatalf("member reply-sender = %d, want 403", resp.StatusCode)
	}
	if resp, _ := admin.do("POST", "/api/community/forum/c/inbox", map[string]string{"title": "manual", "body": "x"}, true); resp.StatusCode != 403 {
		t.Fatalf("manual inbox thread = %d, want 403", resp.StatusCode)
	}

	// Internal discussion: an ordinary reply, not emailed.
	admin.do("POST", "/api/community/forum/t/"+tid, map[string]string{"body": "I'll drive up Saturday."}, true)
	if n := len(fm.ofKind("contact-reply")); n != 0 {
		t.Fatalf("internal note was emailed (%d)", n)
	}

	// Reply to sender: emailed to the visitor (Reply-To the team), kept in the thread.
	resp, rp := admin.do("POST", "/api/community/forum/t/"+tid+"/reply-sender", map[string]string{"body": "Thanks Pat — we'll check it **Saturday**."}, true)
	if resp.StatusCode != 200 || rp["kind"] != "reply" || rp["mine"] != false {
		t.Fatalf("reply-sender = %d %v", resp.StatusCode, rp)
	}
	sent := fm.ofKind("contact-reply")
	if len(sent) != 1 || sent[0].to != "pat@visitor.example" || sent[0].replyTo != "team@example.org" ||
		!strings.Contains(sent[0].text, "> My repeater VA7XX is down.") || !strings.Contains(sent[0].html, "<strong>Saturday</strong>") {
		t.Fatalf("reply email %+v", sent)
	}
	_, tv := admin.do("GET", "/api/community/forum/t/"+tid, nil, false)
	if tv["contact"].(map[string]any)["replies"] != float64(1) || tv["canReplySender"] != true {
		t.Fatalf("contact info %v", tv["contact"])
	}
	posts := tv["posts"].([]any)
	kinds := []string{}
	for _, p := range posts {
		k, _ := p.(map[string]any)["kind"].(string)
		kinds = append(kinds, k)
	}
	if strings.Join(kinds, ",") != "contact,,reply" {
		t.Fatalf("post kinds %v", kinds)
	}
	// The sent reply and the visitor's message can't be edited.
	rid := strconv.Itoa(int(rp["id"].(float64)))
	if resp, _ := admin.do("PATCH", "/api/community/forum/p/"+rid, map[string]string{"body": "rewrite history"}, true); resp.StatusCode != 403 {
		t.Fatalf("edit sent reply = %d, want 403", resp.StatusCode)
	}
	if _, idx := admin.do("GET", "/api/community/forum", nil, false); idx["unansweredContacts"] != float64(0) {
		t.Fatalf("answered message still counted: %v", idx["unansweredContacts"])
	}
}
