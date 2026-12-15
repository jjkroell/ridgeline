package api

import (
	"strings"
	"testing"
)

func adminLog(t *testing.T, c *authTestClient) []map[string]any {
	t.Helper()
	resp, out := c.do("GET", "/api/admin/log", nil, false)
	if resp.StatusCode != 200 {
		t.Fatalf("log = %d", resp.StatusCode)
	}
	var es []map[string]any
	for _, e := range out["entries"].([]any) {
		es = append(es, e.(map[string]any))
	}
	return es
}

// Every successful admin change is logged with who and when, in plain words;
// refused or failed ones are not; message text never reaches the log; and a
// member deleted by an admin is still named in it.
func TestAdminLog(t *testing.T) {
	st, base, _ := inboxEnv(t, false)
	admin := firstAdmin(t, base)
	pat := verifiedMember(t, st, base, "pat@visitor.example", "Pat")

	for _, on := range []bool{false, true} {
		if resp, _ := admin.do("POST", "/api/admin/emergency", map[string]any{"enabled": on}, true); resp.StatusCode != 200 {
			t.Fatalf("emergency = %d", resp.StatusCode)
		}
	}
	// Refused (no CSRF token) and failed (bad body): not logged.
	admin.do("POST", "/api/admin/emergency", map[string]any{"enabled": false}, false)
	admin.do("POST", "/api/admin/users/delete", map[string]any{"id": 0}, true)

	postContactAs(t, pat, map[string]string{"message": "hello"})
	if resp, _ := admin.do("POST", "/api/admin/contact/1/notes", map[string]any{"body": "SECRET NOTE TEXT"}, true); resp.StatusCode != 200 {
		t.Fatalf("note = %d", resp.StatusCode)
	}
	u, _, _ := st.GetUserByEmail("pat@visitor.example")
	if resp, _ := admin.do("POST", "/api/admin/users/delete", map[string]any{"id": u.ID}, true); resp.StatusCode != 200 {
		t.Fatalf("delete user = %d", resp.StatusCode)
	}

	es := adminLog(t, admin)
	got := []string{}
	for _, e := range es {
		got = append(got, e["summary"].(string))
		if e["actor"] == "" || e["at"] == "" || e["userId"] == nil {
			t.Fatalf("entry without who/when: %v", e)
		}
		if strings.Contains(e["detail"].(string)+e["summary"].(string), "SECRET NOTE TEXT") {
			t.Fatalf("note text reached the log: %v", e)
		}
	}
	want := []string{
		"Deleted the account of Pat (#2)",
		"Added a note to conversation #1 “hello”",
		"Turned the #sos emergency switch ON",
		"Turned the #sos emergency switch OFF",
	}
	if strings.Join(got, " | ") != strings.Join(want, " | ") {
		t.Fatalf("log:\n %s\nwant:\n %s", strings.Join(got, "\n "), strings.Join(want, "\n "))
	}
	if d := es[1]["detail"].(string); !strings.Contains(d, "body: (16 characters, not logged)") {
		t.Fatalf("note detail = %q", d)
	}

	// Members and visitors can't read it.
	member := verifiedMember(t, st, base, "m@example.com", "M")
	for _, c := range []*authTestClient{member, newClient(t, base)} {
		if resp, _ := c.do("GET", "/api/admin/log", nil, false); resp.StatusCode != 401 && resp.StatusCode != 403 {
			t.Fatalf("non-admin read the log: %d", resp.StatusCode)
		}
	}
	// The seasonal theme: "" is automatic, "none" is off.
	for season, want := range map[string]string{"": "Set the seasonal theme to automatic (by the calendar)", "none": "Turned the seasonal theme off"} {
		admin.do("POST", "/api/admin/season", map[string]any{"season": season}, true)
		if got := adminLog(t, admin)[0]["summary"]; got != want {
			t.Fatalf("season %q logged as %q", season, got)
		}
	}
	// Search by summary.
	if resp, out := admin.do("GET", "/api/admin/log?q=sos", nil, false); resp.StatusCode != 200 || len(out["entries"].([]any)) != 2 {
		t.Fatalf("search = %d %v", resp.StatusCode, out)
	}
}
