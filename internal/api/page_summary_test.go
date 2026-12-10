package api

import (
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

var summaryRe = regexp.MustCompile(`<script type="application/json" id="ridgeline-page-summary">(.*?)</script>`)

// The shell of every data page carries that page's summary, the live line and
// About text quote the node heard in the test, and the noscript copy has it too.
func TestPageSummaryInShell(t *testing.T) {
	_, _, h := seoTestEnv(t, "Summit Repeater")
	for _, path := range []string{"/", "/nodes", "/map", "/live", "/live-map", "/analytics", "/topology", "/channels", "/observers"} {
		body := previewRequest(h, "GET", path).Body.String()
		m := summaryRe.FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("%s: no summary in the shell", path)
		}
		var sum pageSummary
		if err := json.Unmarshal([]byte(m[1]), &sum); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if sum.Path != path || !strings.HasPrefix(sum.Live, "As of ") || len(sum.About) == 0 {
			t.Fatalf("%s: incomplete summary %+v", path, sum)
		}
		if !strings.Contains(html.UnescapeString(body), sum.Live) {
			t.Errorf("%s: live line missing from the noscript summary", path)
		}
	}
	body := previewRequest(h, "GET", "/nodes").Body.String()
	sum := summaryRe.FindStringSubmatch(body)[1]
	if !strings.Contains(sum, "1 node heard in the last 24 hours") || !strings.Contains(sum, "Summit Repeater") {
		t.Errorf("/nodes summary doesn't quote the mesh: %s", sum)
	}
	// Pages with their own text get none.
	for _, path := range []string{"/contact", "/login"} {
		if summaryRe.MatchString(previewRequest(h, "GET", path).Body.String()) {
			t.Errorf("%s: unexpected summary", path)
		}
	}
}

func TestPageSummaryAPI(t *testing.T) {
	_, _, h := seoTestEnv(t, "")
	rec := previewRequest(h, "GET", "/api/page-summary?path=/observers")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"path":"/observers"`) {
		t.Fatalf("observers: %d %s", rec.Code, rec.Body.String())
	}
	if rec := previewRequest(h, "GET", "/api/page-summary?path=/admin"); rec.Code != http.StatusNotFound {
		t.Fatalf("admin: %d", rec.Code)
	}
}

func TestSummaryText(t *testing.T) {
	if got := commas(14410344); got != "14,410,344" {
		t.Error(got)
	}
	if got := plural(1, "node", "nodes") + "/" + plural(1200, "node", "nodes"); got != "1 node/1,200 nodes" {
		t.Error(got)
	}
	if got := joinAnd([]string{"a", "b", "c"}); got != "a, b and c" {
		t.Error(got)
	}
	if got := roleBreakdown(map[string]int{"companion radio": 5, "repeater": 9, "room server": 1, "sensor": 0}); got != "9 repeaters, 5 companion radios and 1 room server" {
		t.Error(got)
	}
}
