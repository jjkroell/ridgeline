package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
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
	// Files on the default branch, and what was committed to other branches.
	files   map[string]string
	commits map[string]map[string]string // branch → path → text
	pulls   []map[string]any
	merged  map[int]bool // pull number → merged (closed)
	labeled map[int][]any
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = r.Header.Get("Authorization")
	path := r.URL.Path
	switch {
	case r.Method == "GET" && path == "/repos/o/r":
		json.NewEncoder(w).Encode(map[string]any{"default_branch": "main"})
	case r.Method == "GET" && strings.HasPrefix(path, "/repos/o/r/contents/"):
		name := strings.TrimPrefix(path, "/repos/o/r/contents/")
		text, ok := f.files[name]
		if !ok || r.URL.Query().Get("ref") != "main" {
			w.WriteHeader(404)
			w.Write([]byte(`{"message":"Not Found"}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"encoding": "base64", "sha": "blob1", "content": base64.StdEncoding.EncodeToString([]byte(text))})
	case r.Method == "PUT" && strings.HasPrefix(path, "/repos/o/r/contents/"):
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		b, _ := base64.StdEncoding.DecodeString(in["content"])
		if in["sha"] != "blob1" || f.commits[in["branch"]] == nil {
			w.WriteHeader(409)
			w.Write([]byte(`{"message":"conflict"}`))
			return
		}
		f.commits[in["branch"]][strings.TrimPrefix(path, "/repos/o/r/contents/")] = string(b)
		w.WriteHeader(200)
		w.Write([]byte(`{}`))
	case r.Method == "GET" && path == "/repos/o/r/git/ref/heads/main":
		json.NewEncoder(w).Encode(map[string]any{"object": map[string]string{"sha": "c0ffee"}})
	case r.Method == "POST" && path == "/repos/o/r/git/refs":
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		br := strings.TrimPrefix(in["ref"], "refs/heads/")
		if _, dup := f.commits[br]; dup {
			w.WriteHeader(422)
			w.Write([]byte(`{"message":"Reference already exists"}`))
			return
		}
		f.commits[br] = map[string]string{}
		w.WriteHeader(201)
		w.Write([]byte(`{}`))
	case r.Method == "POST" && path == "/repos/o/r/pulls":
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.pulls = append(f.pulls, in)
		n := 100 + len(f.pulls)
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]any{"number": n, "html_url": "https://github.com/o/r/pull/" + strconv.Itoa(n), "state": "open"})
	case r.Method == "GET" && strings.HasPrefix(path, "/repos/o/r/pulls/"):
		n, _ := strconv.Atoi(strings.TrimPrefix(path, "/repos/o/r/pulls/"))
		m, closed := f.merged[n]
		state := "open"
		if closed {
			state = "closed"
		}
		json.NewEncoder(w).Encode(map[string]any{"number": n, "html_url": "https://github.com/o/r/pull/" + strconv.Itoa(n), "state": state, "merged": m})
	case r.Method == "POST" && strings.HasSuffix(path, "/labels") && strings.HasPrefix(path, "/repos/o/r/issues/"):
		n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(path, "/repos/o/r/issues/"), "/labels"))
		var in map[string][]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.labeled[n] = in["labels"]
		w.Write([]byte(`[]`))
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
	fg := &fakeGitHub{closed: map[int]string{}, files: map[string]string{}, commits: map[string]map[string]string{}, merged: map[int]bool{}, labeled: map[int][]any{}}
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

func TestSuggestedEditToPullRequest(t *testing.T) {
	srv, st, base, fm, fg := suggestEnv(t, true)
	faq, err := os.ReadFile("../../web/src/routes/faq/+page.svelte")
	if err != nil {
		t.Fatal(err)
	}
	fg.files["web/src/routes/faq/+page.svelte"] = string(faq)
	admin := firstAdmin(t, base)
	member := verifiedMember(t, st, base, "m@example.com", "VA7MEM")

	// The member clicks a paragraph: they get it as markup.
	clicked := "This is infrastructure built and run by volunteers. It is intended to complement the official emergency services, not to replace them, and it is not a substitute for calling 911."
	resp, src := member.do("POST", "/api/edits/source", map[string]string{"page": "/faq", "text": clicked}, true)
	if resp.StatusCode != 200 || src["section"] != "emcomm" || src["markup"] != clicked {
		t.Fatalf("source = %d %v", resp.StatusCode, src)
	}
	// Text that isn't an editable paragraph.
	if resp, _ := member.do("POST", "/api/edits/source", map[string]string{"page": "/faq", "text": "nothing like this"}, true); resp.StatusCode != 422 {
		t.Fatalf("unknown paragraph = %d, want 422", resp.StatusCode)
	}
	// Pages that aren't editable.
	if resp, _ := member.do("POST", "/api/edits/source", map[string]string{"page": "/privacy", "text": clicked}, true); resp.StatusCode != 400 {
		t.Fatalf("privacy page = %d, want 400", resp.StatusCode)
	}
	// Bad markup and no change are refused.
	if resp, _ := member.do("POST", "/api/edits", map[string]any{"page": "/faq", "old": clicked, "new": "**unclosed"}, true); resp.StatusCode != 400 {
		t.Fatalf("bad markup = %d", resp.StatusCode)
	}
	if resp, _ := member.do("POST", "/api/edits", map[string]any{"page": "/faq", "old": clicked, "new": clicked}, true); resp.StatusCode != 400 {
		t.Fatalf("no change = %d", resp.StatusCode)
	}
	// A paragraph that isn't on the page (stale page): conflict.
	if resp, _ := member.do("POST", "/api/edits", map[string]any{"page": "/faq", "old": "gone", "new": "x"}, true); resp.StatusCode != 409 {
		t.Fatalf("stale = %d, want 409", resp.StatusCode)
	}
	edited := "This is infrastructure built and run by **volunteers**. It complements the official emergency services, never replaces them, and is not a substitute for calling 911. See [the FAQ](/faq#why-leave). cc @someone"
	resp, _ = member.do("POST", "/api/edits", map[string]any{"page": "/faq", "old": clicked, "new": edited, "why": "Shorter.", "credit": true}, true)
	if resp.StatusCode != 200 {
		t.Fatalf("edit = %d", resp.StatusCode)
	}
	if got := fm.ofKind("suggestion"); len(got) != 1 || !strings.Contains(got[0].subject, "Suggested edit: Edit: FAQ — Where does emergency communications fit in?") {
		t.Fatalf("admin copy = %+v", got)
	}
	threads, _ := contactThreads(t, admin)
	th := threads["Shorter."]["thread"].(map[string]any)
	if th["kind"] != "edit" || th["page"] != "/faq#emcomm" || th["editOld"] != clicked || th["editNew"] != edited {
		t.Fatalf("thread = %v", th)
	}
	id := strconv.Itoa(int(th["id"].(float64)))

	// The admin opens the pull request (tidying the wording a little).
	final := strings.Replace(edited, " cc @someone", "", 1)
	resp, out := admin.do("POST", "/api/admin/contact/"+id+"/github", map[string]string{"title": "FAQ: tighten the emcomm volunteers paragraph", "body": final}, true)
	if resp.StatusCode != 200 || out["issue"] != float64(101) {
		t.Fatalf("open PR = %d %v", resp.StatusCode, out)
	}
	branch := "suggestion/edit-" + id
	changed := fg.commits[branch]["web/src/routes/faq/+page.svelte"]
	if changed == "" {
		t.Fatalf("nothing committed on %s: %v", branch, fg.commits)
	}
	if !strings.Contains(changed, "<strong>volunteers</strong>") || !strings.Contains(changed, `class="text-signal hover:underline">the FAQ</a>`) {
		t.Fatal("edit not applied as expected")
	}
	// Only that paragraph changed.
	before, after := strings.Split(string(faq), "\n"), strings.Split(changed, "\n")
	head, tail := 0, 0
	for head < len(before) && head < len(after) && before[head] == after[head] {
		head++
	}
	for tail < len(before)-head && tail < len(after)-head && before[len(before)-1-tail] == after[len(after)-1-tail] {
		tail++
	}
	if gone, added := len(before)-head-tail, len(after)-head-tail; gone > 5 || added > 5 {
		t.Fatalf("too much changed: %d lines replaced by %d", gone, added)
	}
	pr := fg.pulls[0]
	if pr["head"] != branch || pr["base"] != "main" || !strings.Contains(pr["body"].(string), "**Before**") || !strings.Contains(pr["body"].(string), "Shorter.") {
		t.Fatalf("pull = %v", pr)
	}
	if strings.Contains(pr["body"].(string), "m@example.com") {
		t.Fatal("PR carries the email")
	}
	if l := fg.labeled[101]; len(l) != 1 || l[0] != "suggestion" {
		t.Fatalf("labels = %v", l)
	}
	if got := fm.ofKind("suggestion-sent"); len(got) != 1 || !strings.Contains(got[0].text, "https://github.com/o/r/pull/101") {
		t.Fatalf("member told = %+v", got)
	}

	// Merged: recorded, member emailed.
	fg.mu.Lock()
	fg.merged[101] = true
	fg.mu.Unlock()
	srv.checkSuggestions(context.Background())
	if got := fm.ofKind("suggestion-done"); len(got) != 1 || !strings.Contains(got[0].subject, "edit") {
		t.Fatalf("done email = %+v", got)
	}
	_, tv := admin.do("GET", "/api/admin/contact/"+id, nil, false)
	posts := tv["posts"].([]any)
	if last := posts[len(posts)-1].(map[string]any); !strings.Contains(last["body"].(string), "Merged on GitHub (pull request #101)") {
		t.Fatalf("last post = %v", last)
	}
}

func TestSuggestedEditPageChangedBeforePR(t *testing.T) {
	_, st, base, _, fg := suggestEnv(t, true)
	fg.files["web/src/routes/settings/+page.svelte"] = "<section id=\"a\">\n\t<h2>A</h2>\n\t<p>\n\t\tOld words here.\n\t</p>\n</section>\n"
	admin := firstAdmin(t, base)
	member := verifiedMember(t, st, base, "m@example.com", "VA7MEM")
	if resp, _ := member.do("POST", "/api/edits", map[string]any{"page": "/settings", "old": "Old words here.", "new": "New words here.", "why": "w"}, true); resp.StatusCode != 200 {
		t.Fatalf("edit = %d", resp.StatusCode)
	}
	// Someone rewrote the paragraph on GitHub meanwhile.
	fg.mu.Lock()
	fg.files["web/src/routes/settings/+page.svelte"] = strings.Replace(fg.files["web/src/routes/settings/+page.svelte"], "Old words", "Other words", 1)
	fg.mu.Unlock()
	threads, _ := contactThreads(t, admin)
	id := strconv.Itoa(int(threads["w"]["thread"].(map[string]any)["id"].(float64)))
	resp, out := admin.do("POST", "/api/admin/contact/"+id+"/github", map[string]string{"title": "t", "body": "New words here."}, true)
	if resp.StatusCode != 409 || !strings.Contains(fmt.Sprint(out["error"]), "isn't on the page") {
		t.Fatalf("stale PR = %d %v", resp.StatusCode, out)
	}
	if len(fg.pulls) != 0 {
		t.Fatal("a pull request was opened")
	}
}
