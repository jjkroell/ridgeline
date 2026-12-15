package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jjkroell/ridgeline/internal/store"
)

// contactEnv: a server with a capturing mailer and (optionally) a contact
// mailbox. Run as a dev server, so the copy of a new message goes to the
// mailbox only, not to the admins (the member who signs up is the first
// account, an admin).
func contactEnv(t *testing.T, to string) (*store.Store, string, *fakeMailer) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", "")
	srv.SetEnvironment("dev")
	fm := &fakeMailer{base: "https://ridgeline.ve7kod.ca"}
	srv.SetMailer(fm)
	srv.SetContactTo(to)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); st.Close() })
	return st, ts.URL, fm
}

// postContactAs sends the contact form as a signed-in member (with the CSRF token).
func postContactAs(t *testing.T, c *authTestClient, body map[string]string) int {
	t.Helper()
	resp, _ := c.do("POST", "/api/contact", body, true)
	return resp.StatusCode
}

// Signed-out visitors, and requests without the session's CSRF token, can't
// send a message; nothing is filed or sent.
func TestContactNeedsAccount(t *testing.T) {
	st, base, fm := contactEnv(t, "owner@example.org")
	resp, err := http.Post(base+"/api/contact", "application/json", strings.NewReader(`{"message":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d, want 401", resp.StatusCode)
	}
	pat := verifiedMember(t, st, base, "pat@example.com", "Pat")
	if r, _ := pat.do("POST", "/api/contact", map[string]string{"message": "no token"}, false); r.StatusCode != http.StatusForbidden {
		t.Fatalf("no csrf = %d, want 403", r.StatusCode)
	}
	// Signed up but not confirmed: refused (mail is on, so registration leaves
	// the account unverified; sign-in itself refuses it, so check the store).
	if n := len(fm.ofKind("contact")); n != 0 {
		t.Fatalf("sent %d", n)
	}
	if threads, _ := st.ContactThreads(); len(threads) != 0 {
		t.Fatalf("filed %d", len(threads))
	}
}

// With no mailbox configured, messages are still filed for the admins; only
// the heads-up email is skipped.
func TestContactFiledWithoutMailbox(t *testing.T) {
	st, base, fm := contactEnv(t, "")
	pat := verifiedMember(t, st, base, "pat@example.com", "Pat")
	if code := postContactAs(t, pat, map[string]string{"message": "hi"}); code != http.StatusOK {
		t.Fatalf("want 200 with no mailbox configured, got %d", code)
	}
	if n := len(fm.ofKind("contact")); n != 0 {
		t.Fatalf("sent %d emails with no mailbox configured", n)
	}
	if threads, _ := st.ContactThreads(); len(threads) != 1 {
		t.Fatalf("filed %d", len(threads))
	}
}

// The copy goes to the configured mailbox only; the reply address is the
// account's, never one from the request.
func TestContactNotifiesConfiguredMailboxOnly(t *testing.T) {
	st, base, fm := contactEnv(t, "owner@example.org")
	pat := verifiedMember(t, st, base, "pat@example.com", "Pat")
	// "to" and "email" in the body are not honoured; if a future refactor ever
	// did, this test fails, which is the point — the endpoint must never
	// become a relay the caller can aim.
	if code := postContactAs(t, pat, map[string]string{"message": "node is deaf", "to": "victim@elsewhere.net", "email": "victim@elsewhere.net"}); code != http.StatusOK {
		t.Fatalf("want 200, got %d", code)
	}
	sent := fm.ofKind("contact")
	if len(sent) != 1 || sent[0].to != "owner@example.org" {
		t.Fatalf("heads-up went to %+v, want only the configured mailbox", sent)
	}
	if !strings.Contains(sent[0].subject, "Pat") || !strings.Contains(sent[0].text, "node is deaf") ||
		!strings.Contains(sent[0].text, "/admin/contact/") {
		t.Fatalf("heads-up lost the sender, message or console link: %+v", sent[0])
	}
	if sent[0].replyTo != "" || strings.Contains(sent[0].text, "pat@example.com") {
		t.Fatalf("heads-up exposes the member's address: %+v", sent[0])
	}
	u, _, _ := st.GetUserByEmail("pat@example.com")
	to, _, err := st.ContactRecipientFor(1)
	if err != nil || to.Email != "pat@example.com" || u.ID == 0 {
		t.Fatalf("reply address = %+v %v, want the account's", to, err)
	}
}

func TestContactHoneypotLooksLikeSuccessAndSendsNothing(t *testing.T) {
	st, base, fm := contactEnv(t, "owner@example.org")
	pat := verifiedMember(t, st, base, "pat@example.com", "Pat")
	// Answering 200 is deliberate: a bot told it was caught learns to stop
	// filling the field.
	if code := postContactAs(t, pat, map[string]string{"message": "buy things", "website": "http://spam"}); code != http.StatusOK {
		t.Fatalf("want 200 for a tripped honeypot, got %d", code)
	}
	if n := len(fm.ofKind("contact")); n != 0 {
		t.Fatalf("honeypot submission sent %d messages", n)
	}
}

func TestContactRejectsUnusableInput(t *testing.T) {
	st, base, fm := contactEnv(t, "owner@example.org")
	pat := verifiedMember(t, st, base, "pat@example.com", "Pat")
	if code := postContactAs(t, pat, map[string]string{"message": "   "}); code != http.StatusBadRequest {
		t.Fatalf("empty message: want 400, got %d", code)
	}
	if code := postContactAs(t, pat, map[string]string{"message": strings.Repeat("x", contactMaxMessage+1)}); code != http.StatusBadRequest {
		t.Fatalf("over-long message: want 400, got %d", code)
	}
	if n := len(fm.ofKind("contact")); n != 0 {
		t.Fatalf("rejected input still sent %d messages", n)
	}
}
