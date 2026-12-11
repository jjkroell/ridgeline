package community

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "community.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestRenderIsSafe(t *testing.T) {
	cases := map[string]string{
		"raw html":       `<script>alert(1)</script><img src=x onerror=alert(1)>`,
		"js link":        `[click](javascript:alert(1))`,
		"js link upper":  `[click](JaVaScRiPt:alert(1))`,
		"data link":      `[x](data:text/html;base64,PHNjcmlwdD4=)`,
		"image js":       `![x](javascript:alert(1))`,
		"attr breakout":  `[x](https://a.example/"onmouseover="alert(1))`,
		"autolink js":    `<javascript:alert(1)>`,
		"html in table":  "| a |\n|---|\n| <b onclick=x>y</b> |",
		"wiki ref break": `[[a"><script>x</script>]]`,
	}
	for name, src := range cases {
		out := Render(src)
		low := strings.ToLower(out)
		for _, bad := range []string{"<script", `href="javascript`, `href="vbscript`, `href="data:`, "onerror=", "onclick=", "onmouseover=\"", "<img"} {
			if strings.Contains(low, bad) {
				t.Errorf("%s: rendered %q contains %q", name, out, bad)
			}
		}
	}
}

func TestRenderFeatures(t *testing.T) {
	out := Render("See [[node:0e4cc2]] and [[Getting Started|the guide]].\n\n![photo](https://x.example/a.jpg)\n\n`[[node:ABCD]]`")
	for _, want := range []string{
		`<a href="/nodes/0E4CC2">0E4CC2</a>`,
		`<a href="/wiki/getting-started">the guide</a>`,
		`target="_blank" href="https://x.example/a.jpg">photo</a>`,
		`<code>[[node:ABCD]]</code>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	if out := Render("[[ node: 0e4cc2 ]] and [[node:  ABCD]]"); !strings.Contains(out, `href="/nodes/0E4CC2"`) || !strings.Contains(out, `href="/nodes/ABCD"`) {
		t.Errorf("spaces around the key should still link: %s", out)
	}
	if n := CountExternalLinks("[a](https://a.example) www.b.example [[node:AB]] [[Home]]"); n != 2 {
		t.Errorf("external links = %d, want 2", n)
	}
}

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"Getting Started on 909!": "getting-started-on-909",
		"  --Hello__World-- ":     "hello-world",
		"日本":                      "",
	} {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWikiRevisions(t *testing.T) {
	s := open(t)
	p, err := s.SavePage("home", "Home", "v1", "", 1, false, 0)
	if err != nil || p.Rev != 1 {
		t.Fatalf("create: %v %+v", err, p)
	}
	if _, err := s.SavePage("home", "Home", "dup", "", 2, false, 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("create over existing: %v, want conflict", err)
	}
	if p, err = s.SavePage("home", "Home", "v2", "fix", 2, false, 1); err != nil || p.Rev != 2 {
		t.Fatalf("edit: %v %+v", err, p)
	}
	// A stale editor (still on rev 1) must not overwrite rev 2.
	if _, err := s.SavePage("home", "Home", "stale", "", 3, false, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale edit: %v, want conflict", err)
	}
	if p, err = s.RevertPage("home", 1, 1, false); err != nil || p.Rev != 3 || p.Body != "v1" {
		t.Fatalf("revert: %v %+v", err, p)
	}
	h, _ := s.History("home")
	if len(h) != 3 || h[0].Summary != "Reverted to revision 1" {
		t.Fatalf("history %+v", h)
	}
	// Locked: members refused, admins allowed.
	if err := s.SetPageLocked("home", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SavePage("home", "Home", "x", "", 2, false, 3); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked edit: %v", err)
	}
	if _, err := s.SavePage("home", "Home", "x", "", 1, true, 3); err != nil {
		t.Fatalf("admin locked edit: %v", err)
	}
	// Delete hides it; creating again restores with history continuing.
	if err := s.DeletePage("home"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Page("home"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted page still served: %v", err)
	}
	if p, err = s.SavePage("home", "Home", "back", "", 1, true, 0); err != nil || p.Rev != 5 {
		t.Fatalf("recreate: %v %+v", err, p)
	}
}

func TestForumFlow(t *testing.T) {
	s := open(t)
	cats, err := s.Categories(false)
	if err != nil || len(cats) != 5 {
		t.Fatalf("categories %v %d (node discussions must not be listed)", err, len(cats))
	}
	help, _ := s.Category("help")
	th, err := s.CreateThread(help.ID, "Antenna?", "Which one?", 10)
	if err != nil || th.Replies != 0 {
		t.Fatalf("thread %v %+v", err, th)
	}
	r1, _ := s.Reply(th.ID, "This one", 11, false)
	if _, err := s.Reply(th.ID, "Thanks", 10, false); err != nil {
		t.Fatal(err)
	}
	if th, _ = s.Thread(th.ID, false); th.Replies != 2 || th.LastPostUser != 10 {
		t.Fatalf("after replies %+v", th)
	}
	// Someone else can't edit or delete r1; its author can.
	if _, err := s.EditPost(r1.ID, "x", 10, false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign edit: %v", err)
	}
	if err := s.SetPostHidden(r1.ID, "author", 10, false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign delete: %v", err)
	}
	if err := s.SetPostHidden(r1.ID, "author", 11, false); err != nil {
		t.Fatal(err)
	}
	posts, _ := s.Posts(th.ID, false)
	if len(posts) != 3 || posts[1].Body != "" || posts[1].Hidden != "author" {
		t.Fatalf("removed post should keep its place without a body: %+v", posts)
	}
	if th, _ = s.Thread(th.ID, false); th.Replies != 1 {
		t.Fatalf("replies after delete = %d", th.Replies)
	}
	// Only an admin restores.
	if err := s.SetPostHidden(r1.ID, "", 11, false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member restore: %v", err)
	}
	// Locked threads refuse member replies; hidden threads vanish for members.
	lock, hide := true, true
	if err := s.ThreadMod(th.ID, nil, &lock, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reply(th.ID, "more", 11, false); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked reply: %v", err)
	}
	if _, err := s.Reply(th.ID, "closing", 1, true); err != nil {
		t.Fatalf("admin reply to locked: %v", err)
	}
	_ = s.ThreadMod(th.ID, nil, nil, &hide)
	if _, err := s.Thread(th.ID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hidden thread visible: %v", err)
	}
	if recent, _ := s.RecentThreads(false, 10); len(recent) != 0 {
		t.Fatalf("hidden thread in recent: %+v", recent)
	}
}

func TestNodeDiscussion(t *testing.T) {
	s := open(t)
	if _, err := s.NodeThread("ab12", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no thread yet: %v", err)
	}
	p1, err := s.PostToNode("ab12", "Node AB12", "First", 5, false)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s.PostToNode("AB12", "ignored", "Second", 6, false)
	if err != nil || p2.ThreadID != p1.ThreadID {
		t.Fatalf("second post should join the same thread: %v %+v %+v", err, p1, p2)
	}
	th, _ := s.NodeThread("AB12", false)
	if th.Title != "Node AB12" || th.Category != "nodes" || th.Replies != 1 {
		t.Fatalf("node thread %+v", th)
	}
	counts, _ := s.NodeThreadCounts()
	if counts["AB12"] != 2 {
		t.Fatalf("counts %v", counts)
	}
}

func TestReportsAndSearch(t *testing.T) {
	s := open(t)
	_, _ = s.SavePage("antennas", "Antennas", "A 915 MHz collinear works well", "", 1, false, 0)
	help, _ := s.Category("help")
	th, _ := s.CreateThread(help.ID, "Collinear tuning", "My collinear is off frequency", 2)
	posts, _ := s.Posts(th.ID, false)
	if err := s.ReportPost(posts[0].ID, 3, "spam"); err != nil {
		t.Fatal(err)
	}
	_ = s.ReportPost(posts[0].ID, 3, "again") // once per member
	_ = s.ReportPost(posts[0].ID, 4, "spam too")
	reps, _ := s.OpenReports()
	if len(reps) != 2 {
		t.Fatalf("reports %+v", reps)
	}
	if err := s.ResolveReport(reps[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	if reps, _ = s.OpenReports(); len(reps) != 0 {
		t.Fatalf("resolving one should close all on the post: %+v", reps)
	}
	hits, err := s.Search("COLLINEAR", false, 10)
	if err != nil || len(hits) != 2 {
		t.Fatalf("search %v %+v", err, hits)
	}
	if hits, _ = s.Search("100%_", false, 10); len(hits) != 0 {
		t.Fatalf("LIKE wildcards must be literal: %+v", hits)
	}
}
