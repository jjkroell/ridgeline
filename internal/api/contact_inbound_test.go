package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"io"
	"log/slog"
)

const testInboundSecret = "s3cret-s3cret-s3cret-s3cret-s3cret-1"

func postInbound(t *testing.T, base, secret string, items ...map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"items": items})
	resp, err := http.Post(base+"/api/contact/inbound/"+secret, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestContactInboundReply(t *testing.T) {
	_, base, fm := inboxEnv(t, true)
	admin := firstAdmin(t, base)
	newClient(t, base).do("POST", "/api/contact", map[string]string{"name": "Pat", "email": "pat@visitor.example", "message": "Is VA7XX down?"}, false)
	_, list := admin.do("GET", "/api/admin/contact", nil, false)
	id := strconv.Itoa(int(list["threads"].([]any)[0].(map[string]any)["id"].(float64)))

	// Our reply carries a per-conversation reply address.
	admin.do("POST", "/api/admin/contact/"+id+"/reply", map[string]string{"body": "Checking Saturday."}, true)
	sent := fm.ofKind("contact-reply")
	if len(sent) != 1 || !strings.HasSuffix(sent[0].replyTo, "@reply.example.org") || !strings.HasPrefix(sent[0].replyTo, "c-") {
		t.Fatalf("reply-to = %+v", sent)
	}
	addr := sent[0].replyTo
	// A second reply reuses the address.
	admin.do("POST", "/api/admin/contact/"+id+"/reply", map[string]string{"body": "Also: bring a ladder."}, true)
	if got := fm.ofKind("contact-reply")[1].replyTo; got != addr {
		t.Fatalf("second reply-to %q, want %q", got, addr)
	}

	item := map[string]any{
		"MessageId":                "<abc@visitor.example>",
		"From":                     map[string]any{"Address": "Pat@Visitor.example", "Name": "Pat"},
		"To":                       []any{map[string]any{"Address": addr}},
		"Recipients":               []any{strings.ToUpper(addr)}, // plain string form, odd case
		"Subject":                  "Re: your message",
		"ExtractedMarkdownMessage": "Thanks! It came back at 3pm.",
		"RawTextBody":              "Thanks!\n\nOn Thu, Ridgeline wrote:\n> Checking Saturday.",
		"SpamScore":                1.2,
	}
	// Wrong secret: 404, nothing filed.
	if code, _ := postInbound(t, base, "nope-"+testInboundSecret, item); code != 404 {
		t.Fatalf("wrong secret = %d", code)
	}
	code, out := postInbound(t, base, testInboundSecret, item)
	if code != 200 || out["filed"] != float64(1) {
		t.Fatalf("inbound = %d %v", code, out)
	}
	// Retry of the same email: not filed twice.
	if _, out := postInbound(t, base, testInboundSecret, item); out["filed"] != float64(0) {
		t.Fatalf("duplicate filed: %v", out)
	}

	_, tv := admin.do("GET", "/api/admin/contact/"+id, nil, false)
	posts := tv["posts"].([]any)
	last := posts[len(posts)-1].(map[string]any)
	if last["kind"] != "inbound" || last["body"] != "Thanks! It came back at 3pm." {
		t.Fatalf("inbound post = %v", last)
	}
	if th := tv["thread"].(map[string]any); th["lastInboundAt"] == nil || th["waiting"] != true {
		t.Fatalf("not marked waiting: %v", th)
	}
	if h := fm.ofKind("contact-inbound"); len(h) != 1 || h[0].to != "team@example.org" || !strings.Contains(h[0].text, "/admin/contact/"+id) {
		t.Fatalf("heads-up = %+v", h)
	}

	// From someone else, Brevo extraction empty: quoted text stripped, flagged.
	other := map[string]any{
		"MessageId": "<def@elsewhere>", "From": map[string]any{"Address": "someone@else.example"},
		"Recipients":  []any{map[string]any{"Address": addr}},
		"RawTextBody": "Forwarded note.\n\nOn Thu, Pat wrote:\n> old", "ExtractedMarkdownMessage": "",
		"Attachments": []any{map[string]any{"Name": "photo.jpg"}},
	}
	postInbound(t, base, testInboundSecret, other)
	_, tv = admin.do("GET", "/api/admin/contact/"+id, nil, false)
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
		if _, out := postInbound(t, base, testInboundSecret, bad); out["filed"] != float64(0) {
			t.Fatalf("filed %v", bad)
		}
	}

	// Answering again clears "waiting on us".
	admin.do("POST", "/api/admin/contact/"+id+"/reply", map[string]string{"body": "Fixed."}, true)
	if _, l := admin.do("GET", "/api/admin/contact", nil, false); l["waiting"] != float64(0) {
		t.Fatalf("after answering, waiting = %v", l["waiting"])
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
