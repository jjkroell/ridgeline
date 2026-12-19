package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/jjkroell/ridgeline/internal/store"
)

// The admin activity log. requireAdminUser runs every admin change through
// logAdminAction: the request body is kept, the handler runs, and if it
// succeeded (status below 400) a row goes in admin_log with who, when, a
// plain-words summary and the request's details. Any new admin route is
// logged without extra code; describeAdmin just words it better.

// adminLogWriter remembers the status the handler answered with.
type adminLogWriter struct {
	http.ResponseWriter
	code int
}

func (w *adminLogWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *adminLogWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *adminLogWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Fields never copied into the log: message text and anything secret.
var adminLogHidden = map[string]bool{
	"body": true, "message": true, "text": true, "password": true, "token": true, "secret": true,
}

// logAdminAction runs h and, if it succeeded, logs it.
func (s *Server) logAdminAction(w http.ResponseWriter, r *http.Request, u store.User, h userHandler) {
	// Keep up to 64 KB of the body for the log; the handler still reads all of it.
	head, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(head), r.Body))
	var body map[string]any
	_ = json.Unmarshal(head, &body)
	// Names are looked up before the action runs: a deleted account or
	// conversation is gone afterwards.
	target := s.adminLogTarget(r, body)

	lw := &adminLogWriter{ResponseWriter: w}
	h(lw, r, u)
	if lw.code >= 400 {
		return
	}
	e := store.AdminLogEntry{
		UserID:  u.ID,
		Actor:   u.DisplayName,
		Action:  r.Pattern,
		Summary: describeAdmin(r, body, target),
		Detail:  adminLogDetail(r, body),
	}
	if e.Actor == "" {
		e.Actor = "admin #" + strconv.FormatInt(u.ID, 10)
	}
	if err := s.store.WriteAdminLog(e); err != nil {
		s.log.Error("admin log write failed", "action", e.Action, "err", err)
	}
}

// adminLogTarget names the member or conversation an action is about.
func (s *Server) adminLogTarget(r *http.Request, body map[string]any) string {
	if strings.HasPrefix(r.Pattern, "POST /api/admin/users/") {
		if id := int64(bNum(body, "id")); id > 0 {
			if t, ok, err := s.store.GetUserByID(id); err == nil && ok {
				name := t.DisplayName
				if name == "" {
					name = "member"
				}
				return fmt.Sprintf("%s (#%d)", name, id)
			}
			return fmt.Sprintf("member #%d", id)
		}
	}
	if id, err := strconv.ParseInt(r.PathValue("id"), 10, 64); err == nil && strings.Contains(r.Pattern, "/api/admin/contact/") {
		if t, _, err := s.store.ContactThread(id); err == nil {
			return fmt.Sprintf("conversation #%d “%s”", id, clip(t.Subject, 60))
		}
		return fmt.Sprintf("conversation #%d", id)
	}
	return ""
}

func bStr(b map[string]any, k string) string {
	v, _ := b[k].(string)
	return v
}

func bNum(b map[string]any, k string) float64 {
	v, _ := b[k].(float64)
	return v
}

func bFlag(b map[string]any, k string) (bool, bool) {
	v, ok := b[k].(bool)
	return v, ok
}

func bCount(b map[string]any, k string) int {
	v, _ := b[k].([]any)
	return len(v)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func onOff(on bool, yes, no string) string {
	if on {
		return yes
	}
	return no
}

// describeAdmin words an admin action for people. Unknown routes fall back
// to the method and path, so nothing is ever left out.
func describeAdmin(r *http.Request, b map[string]any, target string) string {
	q := r.URL.Query()
	switch r.Pattern {
	case "POST /api/admin/emergency":
		if on, ok := bFlag(b, "enabled"); ok {
			return "Turned the #sos emergency switch " + onOff(on, "ON", "OFF")
		}
	case "POST /api/admin/season":
		switch v := bStr(b, "season"); v {
		case store.SeasonAuto:
			return "Set the seasonal theme to automatic (by the calendar)"
		case store.SeasonOff:
			return "Turned the seasonal theme off"
		default:
			return "Turned on the seasonal theme “" + v + "”"
		}
	case "POST /api/admin/users/flags":
		if on, ok := bFlag(b, "isAdmin"); ok {
			return onOff(on, "Made "+target+" an admin", "Removed admin rights from "+target)
		}
	case "POST /api/admin/users/block":
		if on, ok := bFlag(b, "blocked"); ok {
			return onOff(on, "Blocked the account of ", "Unblocked the account of ") + target
		}
	case "POST /api/admin/users/verify":
		return "Confirmed the email address of " + target
	case "POST /api/admin/users/delete":
		return "Deleted the account of " + target
	case "POST /api/admin/claims":
		return "Claimed node " + clip(bStr(b, "pubkey"), 12) + " as verified"
	case "POST /api/admin/mesh-health/name":
		who := bStr(b, "name")
		if who == "" {
			who = "node " + clip(bStr(b, "pubkey"), 12)
		}
		if on, ok := bFlag(b, "on"); ok {
			return onOff(on, "Named "+who+" on the public mesh health meter",
				"Stopped naming "+who+" on the public mesh health meter")
		}
		return "Changed mesh health naming for " + who
	case "POST /api/admin/mesh-health/fixed":
		who := bStr(b, "name")
		if who == "" {
			who = "node " + clip(bStr(b, "pubkey"), 12)
		}
		if on, ok := bFlag(b, "on"); ok {
			return onOff(on, "Marked "+who+" fixed on the mesh health meter",
				"Undid the fixed mark on "+who+" on the mesh health meter")
		}
		return "Changed the mesh health fixed mark on " + who
	case "POST /api/admin/notices":
		who := bStr(b, "name")
		if who == "" {
			who = "node " + clip(bStr(b, "pubkey"), 12)
		}
		if on, ok := bFlag(b, "on"); ok {
			return onOff(on, "Put a “repeating advert” marker on "+who+" on the maps",
				"Took the “repeating advert” marker off "+who)
		}
	case "POST /api/admin/sos/resolve":
		return "Cleared the #sos alerts from " + bStr(b, "sender")
	case "POST /api/admin/channels/remove":
		return "Removed the channel " + bStr(b, "name")
	case "POST /api/admin/channels/restore":
		return "Restored the channel " + bStr(b, "name")
	case "POST /api/admin/contact/{id}/notes":
		return "Added a note to " + target
	case "POST /api/admin/contact/{id}/reply":
		return "Emailed a reply on " + target
	case "POST /api/admin/contact/{id}/status":
		if on, ok := bFlag(b, "waiting"); ok {
			return "Marked " + target + onOff(on, " as waiting on us", " as handled")
		}
	case "POST /api/admin/contact/{id}/close":
		if on, ok := bFlag(b, "closed"); ok {
			return onOff(on, "Closed ", "Reopened ") + target
		}
	case "DELETE /api/admin/contact/{id}":
		return "Deleted " + target
	case "POST /api/admin/contact/{id}/github":
		return "Sent " + target + " to GitHub"
	case "POST /api/admin/block":
		s := "Blocked " + bStr(b, "kind") + " " + clip(bStr(b, "key"), 16)
		if n := bStr(b, "name"); n != "" {
			s += " (" + clip(n, 40) + ")"
		}
		if n := bCount(b, "nodes"); n > 0 {
			s += " and " + plural(n, "node", "nodes")
		}
		return s
	case "DELETE /api/admin/block":
		return "Unblocked " + q.Get("kind") + " " + clip(q.Get("key"), 16)
	case "POST /api/admin/purge":
		return fmt.Sprintf("Purged the data of %s, %s and %s",
			plural(bCount(b, "observers"), "observer", "observers"), plural(bCount(b, "bridges"), "bridge", "bridges"), plural(bCount(b, "nodes"), "node", "nodes"))
	case "POST /api/admin/delete":
		return fmt.Sprintf("Deleted %s and %s", plural(bCount(b, "nodes"), "node", "nodes"), plural(bCount(b, "observers"), "observer", "observers"))
	case "POST /api/admin/observers/standby":
		return "Put observer " + bStr(b, "observer") + " on standby"
	case "POST /api/admin/observers/resume":
		return "Took observer " + bStr(b, "observer") + " off standby"
	}
	s := r.Method + " " + r.URL.Path
	if target != "" {
		s += " (" + target + ")"
	}
	return s
}

// adminLogDetail is the request in brief: its fields (text and secrets left
// out, long values clipped) and any query string.
func adminLogDetail(r *http.Request, b map[string]any) string {
	var parts []string
	keys := make([]string, 0, len(b))
	for k := range b {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := b[k]
		if adminLogHidden[strings.ToLower(k)] {
			if s, ok := v.(string); ok {
				parts = append(parts, fmt.Sprintf("%s: (%d characters, not logged)", k, len([]rune(s))))
			}
			continue
		}
		switch x := v.(type) {
		case string:
			if x == "" {
				x = `""`
			}
			parts = append(parts, k+": "+clip(x, 200))
		case []any:
			items := make([]string, 0, len(x))
			for i, it := range x {
				if i == 20 {
					items = append(items, fmt.Sprintf("… %d more", len(x)-20))
					break
				}
				items = append(items, clip(fmt.Sprint(it), 70))
			}
			parts = append(parts, k+": "+strings.Join(items, ", "))
		case nil:
		default:
			j, _ := json.Marshal(x)
			parts = append(parts, k+": "+clip(string(j), 200))
		}
	}
	if r.URL.RawQuery != "" {
		parts = append(parts, "query: "+clip(r.URL.RawQuery, 200))
	}
	return clip(strings.Join(parts, " · "), 2000)
}

// GET /api/admin/log?q=&before= : newest first, 100 at a time.
func (s *Server) adminLogList(w http.ResponseWriter, r *http.Request, _ store.User) {
	qs := r.URL.Query()
	before, _ := strconv.ParseInt(qs.Get("before"), 10, 64)
	entries, more, err := s.store.AdminLog(strings.TrimSpace(qs.Get("q")), before, 100)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"entries": entries, "more": more})
}
