package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jjkroell/ridgeline/internal/github"
	"github.com/jjkroell/ridgeline/internal/store"
)

// fakeGitHub stands in for api.github.com: it keeps the issues it's sent, and
// lets a test close one.
type fakeGitHub struct {
	mu     sync.Mutex
	issues []map[string]any
	auth   string
	closed map[int]string // number → state_reason
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = r.Header.Get("Authorization")
	switch {
	case r.Method == "POST" && r.URL.Path == "/repos/o/r/issues":
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.issues = append(f.issues, in)
		n := len(f.issues)
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]any{"number": n, "html_url": "https://github.com/o/r/issues/" + strconv.Itoa(n), "state": "open"})
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/repos/o/r/issues/"):
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/repos/o/r/issues/"))
		if n < 1 || n > len(f.issues) {
			w.WriteHeader(404)
			w.Write([]byte(`{"message":"Not Found"}`))
			return
		}
		state, reason := "open", ""
		if rs, ok := f.closed[n]; ok {
			state, reason = "closed", rs
		}
		json.NewEncoder(w).Encode(map[string]any{"number": n, "html_url": "https://github.com/o/r/issues/" + strconv.Itoa(n), "state": state, "state_reason": reason})
	default:
		w.WriteHeader(404)
	}
}

func suggestEnv(t *testing.T, connected bool) (*Server, *store.Store, string, *fakeMailer, *fakeGitHub) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", "")
	fm := &fakeMailer{base: "https://ridgeline.example"}
	srv.SetMailer(fm)
	srv.SetContactTo("team@example.org")
	fg := &fakeGitHub{closed: map[int]string{}}
	gs := httptest.NewServer(fg)
	if connected {
		srv.SetGitHub(github.New("tok123", "o/r", gs.URL), "")
	} else {
		srv.SetGitHub(nil, "")
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); gs.Close(); st.Close() })
	return srv, st, ts.URL, fm, fg
}

func TestSuggestionNeedsMember(t *testing.T) {
	_, _, base, _, _ := suggestEnv(t, true)
	anon := newClient(t, base)
	if resp, _ := anon.do("POST", "/api/suggestions", map[string]any{"title": "Dark map", "body": "please"}, false); resp.StatusCode != 401 {
		t.Fatalf("anonymous suggestion = %d, want 401", resp.StatusCode)
	}
}

func TestSuggestionToGitHub(t *testing.T) {
	srv, st, base, fm, fg := suggestEnv(t, true)
	admin := firstAdmin(t, base)
	member := verifiedMember(t, st, base, "m@example.com", "VA7MEM")

	// Validation.
	if resp, _ := member.do("POST", "/api/suggestions", map[string]any{"title": "x", "body": "b"}, true); resp.StatusCode != 400 {
		t.Fatalf("1-char title = %d, want 400", resp.StatusCode)
	}
	if resp, _ := member.do("POST", "/api/suggestions", map[string]any{"title": "Dark map", "body": ""}, true); resp.StatusCode != 400 {
		t.Fatalf("empty body = %d, want 400", resp.StatusCode)
	}
	// Without the CSRF token: refused.
	if resp, _ := member.do("POST", "/api/suggestions", map[string]any{"title": "Dark map", "body": "b"}, false); resp.StatusCode != 403 {
		t.Fatalf("no csrf = %d, want 403", resp.StatusCode)
	}

	resp, _ := member.do("POST", "/api/suggestions", map[string]any{
		"title": "A dark   map\nstyle", "body": "Hard to read at night. cc @someone", "page": "/live-map", "credit": true,
	}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("suggest = %d", resp.StatusCode)
	}
	if got := fm.ofKind("suggestion"); len(got) != 1 || !strings.Contains(got[0].subject, "A dark map style") {
		t.Fatalf("admin copy = %+v", got)
	}

	threads, list := contactThreads(t, admin)
	if list["github"] != "o/r" {
		t.Fatalf("github repo flag = %v", list["github"])
	}
	tv := threads["Hard to read at night. cc @someone"]
	th := tv["thread"].(map[string]any)
	if th["kind"] != "suggestion" || th["subject"] != "A dark map style" || th["page"] != "/live-map" || th["credit"] != true {
		t.Fatalf("thread = %v", th)
	}
	if _, has := th["email"]; has {
		t.Fatal("thread carries the email address")
	}
	id := strconv.Itoa(int(th["id"].(float64)))

	// A member (not admin) can't send it.
	if resp, _ := member.do("POST", "/api/admin/contact/"+id+"/github", map[string]string{"title": "t", "body": "b"}, true); resp.StatusCode != 403 {
		t.Fatalf("member send = %d, want 403", resp.StatusCode)
	}
	// The admin tidies it and sends it.
	resp, out := admin.do("POST", "/api/admin/contact/"+id+"/github", map[string]string{"title": "Dark map style", "body": "Hard to read at night. cc @someone"}, true)
	if resp.StatusCode != 200 || out["issue"] != float64(1) {
		t.Fatalf("send = %d %v", resp.StatusCode, out)
	}
	if fg.auth != "Bearer tok123" {
		t.Fatalf("auth header = %q", fg.auth)
	}
	is := fg.issues[0]
	body := is["body"].(string)
	if is["title"] != "Dark map style" || !strings.Contains(body, "**Page:** /live-map") || !strings.Contains(body, "**VA7MEM**") {
		t.Fatalf("issue = %v", is)
	}
	if strings.Contains(body, "@someone") || !strings.Contains(body, "@​someone") {
		t.Fatalf("mention not defused: %q", body)
	}
	if strings.Contains(body, "m@example.com") {
		t.Fatal("issue carries the member's email")
	}
	if labels := is["labels"].([]any); len(labels) != 1 || labels[0] != "suggestion" {
		t.Fatalf("labels = %v", labels)
	}
	if got := fm.ofKind("suggestion-sent"); len(got) != 1 || got[0].to != "m@example.com" || !strings.Contains(got[0].text, "https://github.com/o/r/issues/1") {
		t.Fatalf("member told = %+v", got)
	}
	// Twice: refused, no second issue.
	if resp, _ := admin.do("POST", "/api/admin/contact/"+id+"/github", map[string]string{"title": "again", "body": "again"}, true); resp.StatusCode != 409 || len(fg.issues) != 1 {
		t.Fatalf("second send = %d, issues %d", resp.StatusCode, len(fg.issues))
	}

	// Still open: nothing happens.
	srv.checkSuggestions(context.Background())
	if len(fm.ofKind("suggestion-done")) != 0 {
		t.Fatal("emailed while open")
	}
	// Closed as done: recorded, member emailed, once.
	fg.mu.Lock()
	fg.closed[1] = "completed"
	fg.mu.Unlock()
	srv.checkSuggestions(context.Background())
	srv.checkSuggestions(context.Background())
	if got := fm.ofKind("suggestion-done"); len(got) != 1 || got[0].to != "m@example.com" {
		t.Fatalf("done email = %+v", got)
	}
	_, tv = admin.do("GET", "/api/admin/contact/"+id, nil, false)
	th = tv["thread"].(map[string]any)
	if th["ghState"] != "closed" || th["ghReason"] != "completed" {
		t.Fatalf("after close = %v", th)
	}
	posts := tv["posts"].([]any)
	if last := posts[len(posts)-1].(map[string]any); last["kind"] != "github" || !strings.Contains(last["body"].(string), "done") {
		t.Fatalf("last post = %v", last)
	}
}

func TestSuggestionNotPlannedAndNoCredit(t *testing.T) {
	srv, st, base, fm, fg := suggestEnv(t, true)
	admin := firstAdmin(t, base)
	member := verifiedMember(t, st, base, "m@example.com", "VA7MEM")
	member.do("POST", "/api/suggestions", map[string]any{"title": "Purple theme", "body": "more purple", "credit": false}, true)
	threads, _ := contactThreads(t, admin)
	id := strconv.Itoa(int(threads["more purple"]["thread"].(map[string]any)["id"].(float64)))
	admin.do("POST", "/api/admin/contact/"+id+"/github", map[string]string{"title": "Purple theme", "body": "more purple"}, true)
	if body := fg.issues[0]["body"].(string); strings.Contains(body, "VA7MEM") || !strings.Contains(body, "a Ridgeline member") {
		t.Fatalf("named without consent: %q", body)
	}
	fg.mu.Lock()
	fg.closed[1] = "not_planned"
	fg.mu.Unlock()
	srv.checkSuggestions(context.Background())
	if len(fm.ofKind("suggestion-done")) != 0 {
		t.Fatal("emailed 'done' for not planned")
	}
	_, tv := admin.do("GET", "/api/admin/contact/"+id, nil, false)
	if th := tv["thread"].(map[string]any); th["ghReason"] != "not_planned" {
		t.Fatalf("reason = %v", th["ghReason"])
	}
}

func TestSuggestionDailyLimitAndContactNotSendable(t *testing.T) {
	_, st, base, _, _ := suggestEnv(t, true)
	admin := firstAdmin(t, base)
	member := verifiedMember(t, st, base, "m@example.com", "VA7MEM")
	for i := 0; i < suggestPerDay; i++ {
		if resp, _ := member.do("POST", "/api/suggestions", map[string]any{"title": "Idea " + strconv.Itoa(i), "body": "b" + strconv.Itoa(i)}, true); resp.StatusCode != 200 {
			t.Fatalf("suggestion %d = %d", i, resp.StatusCode)
		}
	}
	if resp, _ := member.do("POST", "/api/suggestions", map[string]any{"title": "One more", "body": "b"}, true); resp.StatusCode != 429 {
		t.Fatalf("over the limit = %d, want 429", resp.StatusCode)
	}
	// An ordinary contact message can't be sent to GitHub.
	member.do("POST", "/api/contact", map[string]string{"email": "m@example.com", "message": "plain contact"}, true)
	threads, _ := contactThreads(t, admin)
	id := strconv.Itoa(int(threads["plain contact"]["thread"].(map[string]any)["id"].(float64)))
	if resp, _ := admin.do("POST", "/api/admin/contact/"+id+"/github", map[string]string{"title": "t", "body": "b"}, true); resp.StatusCode != 400 {
		t.Fatalf("contact → github = %d, want 400", resp.StatusCode)
	}
}

func TestSuggestionGitHubNotConnected(t *testing.T) {
	_, st, base, _, _ := suggestEnv(t, false)
	admin := firstAdmin(t, base)
	member := verifiedMember(t, st, base, "m@example.com", "VA7MEM")
	member.do("POST", "/api/suggestions", map[string]any{"title": "Dark map", "body": "night"}, true)
	threads, list := contactThreads(t, admin)
	if list["github"] != "" {
		t.Fatalf("github flag = %v", list["github"])
	}
	id := strconv.Itoa(int(threads["night"]["thread"].(map[string]any)["id"].(float64)))
	if resp, _ := admin.do("POST", "/api/admin/contact/"+id+"/github", map[string]string{"title": "t", "body": "b"}, true); resp.StatusCode != 503 {
		t.Fatalf("not connected = %d, want 503", resp.StatusCode)
	}
}
