package api

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jjkroell/ridgeline/internal/store"
)

// inboxEnv: a capturing mailer and a contact mailbox.
func inboxEnv(t *testing.T, inbound bool) (*store.Store, string, *fakeMailer) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", "")
	fm := &fakeMailer{base: "https://ridgeline.example"}
	srv.SetMailer(fm)
	srv.SetContactTo("team@example.org")
	if inbound {
		if err := srv.SetInbound("Reply.Example.org", testInboundSecret); err != nil {
			t.Fatal(err)
		}
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); st.Close() })
	return st, ts.URL, fm
}

// verifiedMember registers an account and confirms it (mail is on, so
// registration alone leaves it unverified and signed out).
func verifiedMember(t *testing.T, st *store.Store, base, email, name string) *authTestClient {
	t.Helper()
	c := newClient(t, base)
	c.do("POST", "/api/auth/register", map[string]string{"email": email, "password": "hunter2hunter2", "displayName": name}, false)
	if u, ok, _ := st.GetUserByEmail(email); ok {
		_ = st.MarkEmailVerified(u.ID)
	}
	c.do("POST", "/api/auth/login", map[string]string{"email": email, "password": "hunter2hunter2"}, false)
	return c
}

func firstAdmin(t *testing.T, base string) *authTestClient {
	t.Helper()
	admin := newClient(t, base) // first account: admin, verified without mail
	admin.do("POST", "/api/auth/register", map[string]string{"email": "admin@example.com", "password": "hunter2hunter2", "displayName": "ADMIN"}, false)
	return admin
}

// contactThreads lists the inbox as an admin, keyed by the first message.
func contactThreads(t *testing.T, admin *authTestClient) (map[string]map[string]any, map[string]any) {
	t.Helper()
	resp, list := admin.do("GET", "/api/admin/contact", nil, false)
	if resp.StatusCode != 200 {
		t.Fatalf("list = %d", resp.StatusCode)
	}
	out := map[string]map[string]any{}
	for _, th := range list["threads"].([]any) {
		id := strconv.Itoa(int(th.(map[string]any)["id"].(float64)))
		_, tv := admin.do("GET", "/api/admin/contact/"+id, nil, false)
		first := tv["posts"].([]any)[0].(map[string]any)
		out[first["body"].(string)] = tv
	}
	return out, list
}

func TestContactLinksSignedInMember(t *testing.T) {
	st, base, _ := inboxEnv(t, false)
	admin := firstAdmin(t, base)
	member := verifiedMember(t, st, base, "m@example.com", "VA7MEM")

	// With the session's CSRF token: linked to the account, name filled in.
	if resp, _ := member.do("POST", "/api/contact", map[string]string{"message": "signed in"}, true); resp.StatusCode != 200 {
		t.Fatalf("contact = %d", resp.StatusCode)
	}
	// Cookie but no token (what a cross-site form would send): refused.
	if resp, _ := member.do("POST", "/api/contact", map[string]string{"name": "Someone", "message": "no token"}, false); resp.StatusCode != 403 {
		t.Fatalf("no token = %d, want 403", resp.StatusCode)
	}
	byBody, _ := contactThreads(t, admin)
	if th := byBody["signed in"]["thread"].(map[string]any); th["userId"] == nil || th["name"] != "VA7MEM" || th["userName"] != "VA7MEM" {
		t.Fatalf("signed-in message not linked: %v", th)
	}
	if _, filed := byBody["no token"]; filed {
		t.Fatal("message without a CSRF token was filed")
	}
}

func TestContactInbox(t *testing.T) {
	st, base, fm := inboxEnv(t, false)
	admin := firstAdmin(t, base)
	member := verifiedMember(t, st, base, "m@example.com", "MEMBER")
	anon := newClient(t, base)

	pat := verifiedMember(t, st, base, "pat@visitor.example", "Pat")
	if code := postContactAs(t, pat, map[string]string{"message": "My repeater VA7XX is down.\nCan you look?"}); code != 200 {
		t.Fatalf("contact = %d", code)
	}
	byBody, list := contactThreads(t, admin)
	if list["waiting"] != float64(1) || len(byBody) != 1 {
		t.Fatalf("list %v", list)
	}
	tv := byBody["My repeater VA7XX is down.\nCan you look?"]
	th := tv["thread"].(map[string]any)
	id := strconv.Itoa(int(th["id"].(float64)))
	if th["name"] != "Pat" || th["subject"] != "My repeater VA7XX is down." || th["waiting"] != true {
		t.Fatalf("thread %v", th)
	}
	// The sender's address never reaches the browser.
	for _, path := range []string{"/api/admin/contact", "/api/admin/contact/" + id} {
		_, raw := admin.do("GET", path, nil, false)
		if b := mapString(raw); strings.Contains(b, "pat@visitor.example") {
			t.Fatalf("%s exposes the sender's address: %s", path, b)
		}
	}

	// Members and visitors can't see or touch it.
	for _, c := range []*authTestClient{member, anon} {
		for _, req := range []struct{ method, path string }{
			{"GET", "/api/admin/contact"}, {"GET", "/api/admin/contact/" + id},
			{"POST", "/api/admin/contact/" + id + "/notes"}, {"POST", "/api/admin/contact/" + id + "/reply"},
			{"POST", "/api/admin/contact/" + id + "/status"}, {"POST", "/api/admin/contact/" + id + "/close"},
			{"DELETE", "/api/admin/contact/" + id},
		} {
			if resp, _ := c.do(req.method, req.path, map[string]any{"body": "x", "waiting": false}, true); resp.StatusCode != 401 && resp.StatusCode != 403 {
				t.Fatalf("non-admin %s %s = %d", req.method, req.path, resp.StatusCode)
			}
		}
	}

	// A note for the other admins: kept, never emailed.
	if resp, n := admin.do("POST", "/api/admin/contact/"+id+"/notes", map[string]string{"body": "I'll drive up Saturday."}, true); resp.StatusCode != 200 || n["kind"] != "note" || n["author"] != "ADMIN" {
		t.Fatalf("note = %d %v", resp.StatusCode, n)
	}
	if n := len(fm.ofKind("contact-reply")); n != 0 {
		t.Fatalf("note was emailed (%d)", n)
	}

	// Reply via email: to the visitor (Reply-To the team), kept, waiting cleared.
	resp, rp := admin.do("POST", "/api/admin/contact/"+id+"/reply", map[string]string{"body": "Thanks Pat — we'll check it <b>Saturday</b>."}, true)
	if resp.StatusCode != 200 || rp["kind"] != "reply" {
		t.Fatalf("reply = %d %v", resp.StatusCode, rp)
	}
	sent := fm.ofKind("contact-reply")
	if len(sent) != 1 || sent[0].to != "pat@visitor.example" || sent[0].replyTo != "team@example.org" ||
		!strings.Contains(sent[0].text, "> My repeater VA7XX is down.") || !strings.Contains(sent[0].html, "&lt;b&gt;Saturday") {
		t.Fatalf("reply email %+v", sent)
	}
	_, tv = admin.do("GET", "/api/admin/contact/"+id, nil, false)
	if th := tv["thread"].(map[string]any); th["replies"] != float64(1) || th["waiting"] != false {
		t.Fatalf("after reply %v", th)
	}
	kinds := []string{}
	for _, p := range tv["posts"].([]any) {
		kinds = append(kinds, p.(map[string]any)["kind"].(string))
	}
	if strings.Join(kinds, ",") != "message,note,reply" {
		t.Fatalf("kinds %v", kinds)
	}

	// Mark waiting again, then handled; then delete.
	admin.do("POST", "/api/admin/contact/"+id+"/status", map[string]bool{"waiting": true}, true)
	if _, l := admin.do("GET", "/api/admin/contact", nil, false); l["waiting"] != float64(1) {
		t.Fatalf("waiting after reopen = %v", l["waiting"])
	}
	if resp, _ := admin.do("DELETE", "/api/admin/contact/"+id, nil, true); resp.StatusCode != 200 {
		t.Fatalf("delete = %d", resp.StatusCode)
	}
	if resp, _ := admin.do("GET", "/api/admin/contact/"+id, nil, false); resp.StatusCode != 404 {
		t.Fatalf("deleted conversation = %d, want 404", resp.StatusCode)
	}
	if resp, _ := admin.do("POST", "/api/admin/contact/"+id+"/notes", map[string]string{"body": "x"}, true); resp.StatusCode != 404 {
		t.Fatalf("note on deleted = %d, want 404", resp.StatusCode)
	}
}

func mapString(m map[string]any) string {
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, vv := range x {
				b.WriteString(k + "=")
				walk(vv)
			}
		case []any:
			for _, vv := range x {
				walk(vv)
			}
		case string:
			b.WriteString(x + ";")
		}
	}
	walk(m)
	return b.String()
}

// The first message is emailed to every admin who can get mail (verified, not
// blocked), one email each; members, blocked admins and the fallback mailbox
// get nothing. Notes and replies send no copy. A dev server mails only the
// fallback mailbox.
func TestContactCopiesEveryAdmin(t *testing.T) {
	st, base, fm := inboxEnv(t, false)
	admin := firstAdmin(t, base)
	verifiedMember(t, st, base, "second@example.com", "SECOND")
	verifiedMember(t, st, base, "gone@example.com", "GONE")
	sender := verifiedMember(t, st, base, "member@example.com", "MEMBER")
	for email, blocked := range map[string]bool{"second@example.com": false, "gone@example.com": true} {
		u, _, _ := st.GetUserByEmail(email)
		st.SetUserAdmin(u.ID, true)
		if blocked {
			st.SetUserBlocked(u.ID, true)
		}
	}
	postContactAs(t, sender, map[string]string{"message": "Is VA7XX down?"})
	got := []string{}
	for _, m := range fm.ofKind("contact") {
		got = append(got, m.to)
		if m.replyTo != "" || strings.Contains(m.text, "member@example.com") || !strings.Contains(m.text, "Is VA7XX down?") {
			t.Fatalf("copy = %+v", m)
		}
	}
	if strings.Join(got, ",") != "admin@example.com,second@example.com" {
		t.Fatalf("copies went to %v", got)
	}
	_, list := admin.do("GET", "/api/admin/contact", nil, false)
	id := strconv.Itoa(int(list["threads"].([]any)[0].(map[string]any)["id"].(float64)))
	admin.do("POST", "/api/admin/contact/"+id+"/notes", map[string]string{"body": "mine"}, true)
	admin.do("POST", "/api/admin/contact/"+id+"/reply", map[string]string{"body": "On it."}, true)
	if n := len(fm.ofKind("contact")); n != 2 {
		t.Fatalf("notes/replies sent more copies: %d", n)
	}
}

func TestContactCopyOnDevGoesToMailboxOnly(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", "")
	srv.SetEnvironment("dev")
	fm := &fakeMailer{base: "https://ridgeline.example"}
	srv.SetMailer(fm)
	srv.SetContactTo("team@example.org")
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); st.Close() })
	firstAdmin(t, ts.URL)
	postContactAs(t, verifiedMember(t, st, ts.URL, "pat@visitor.example", "Pat"), map[string]string{"message": "hi"})
	if c := fm.ofKind("contact"); len(c) != 1 || c[0].to != "team@example.org" {
		t.Fatalf("dev copy = %+v", c)
	}
}

// An admin closes a conversation: logged in it, not waiting, listed after the
// open ones. Closing twice is refused; reopening works; and an email back
// from the sender reopens a closed one, so it's never missed.
func TestContactClose(t *testing.T) {
	st, base, _ := inboxEnv(t, false)
	admin := firstAdmin(t, base)
	pat := verifiedMember(t, st, base, "pat@visitor.example", "Pat")
	if postContactAs(t, pat, map[string]string{"message": "first"}) != 200 ||
		postContactAs(t, verifiedMember(t, st, base, "sam@visitor.example", "Sam"), map[string]string{"message": "second"}) != 200 {
		t.Fatal("contact failed")
	}
	byBody, _ := contactThreads(t, admin)
	firstID := int64(byBody["first"]["thread"].(map[string]any)["id"].(float64))
	id := strconv.FormatInt(firstID, 10)

	close := func(closed bool) int {
		resp, _ := admin.do("POST", "/api/admin/contact/"+id+"/close", map[string]any{"closed": closed}, true)
		return resp.StatusCode
	}
	if c := close(true); c != 200 {
		t.Fatalf("close = %d", c)
	}
	if c := close(true); c != 409 {
		t.Fatalf("close again = %d, want 409", c)
	}
	byBody, list := contactThreads(t, admin)
	th := byBody["first"]["thread"].(map[string]any)
	if th["closedAt"] == nil || th["waiting"] != false || list["waiting"] != float64(1) {
		t.Fatalf("closed thread %v, list waiting %v", th, list["waiting"])
	}
	threads := list["threads"].([]any)
	if last := threads[len(threads)-1].(map[string]any); last["id"].(float64) != float64(firstID) {
		t.Fatalf("closed conversation not listed last: %v", threads)
	}
	posts := byBody["first"]["posts"].([]any)
	if p := posts[len(posts)-1].(map[string]any); p["kind"] != "closed" || p["author"] == "" {
		t.Fatalf("close not logged: %v", p)
	}

	if c := close(false); c != 200 {
		t.Fatalf("reopen = %d", c)
	}
	if c := close(false); c != 409 {
		t.Fatalf("reopen again = %d, want 409", c)
	}
	byBody, _ = contactThreads(t, admin)
	if th := byBody["first"]["thread"].(map[string]any); th["closedAt"] != nil {
		t.Fatalf("still closed after reopening: %v", th)
	}

	// Closed, then the sender emails back: open and waiting again.
	close(true)
	if _, err := st.RecordContactInbound(firstID, "<m1@example>", "one more thing"); err != nil {
		t.Fatal(err)
	}
	byBody, _ = contactThreads(t, admin)
	if th := byBody["first"]["thread"].(map[string]any); th["closedAt"] != nil || th["waiting"] != true {
		t.Fatalf("email back didn't reopen: %v", th)
	}
	if resp, _ := admin.do("POST", "/api/admin/contact/99999/close", map[string]any{"closed": true}, true); resp.StatusCode != 404 {
		t.Fatalf("missing = %d, want 404", resp.StatusCode)
	}
}
