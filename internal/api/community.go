package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jjkroell/ridgeline/internal/community"
	"github.com/jjkroell/ridgeline/internal/store"
)

// Wiki + discussion forum. Off unless the daemon is given a community database
// (config communityDbPath); while off every /api/community/ route answers 404
// and /api/health doesn't advertise it, so the UI hides the pages.
//
// Who may do what:
//   - anyone reads;
//   - a signed-in account with a VERIFIED email posts, replies and edits the
//     wiki (unlocked pages); accounts under a day old can't post off-site links;
//   - authors edit/delete their own posts; a node's verified owner can remove
//     posts in that node's discussion;
//   - admins lock/delete pages, pin/lock/hide threads, remove/restore any post
//     and work the report queue.

const (
	maxWikiBody    = 48 << 10 // inside the 64 KB request cap, with JSON overhead
	maxPostBody    = 8000
	maxTitleLen    = 120
	maxSummaryLen  = 200
	maxReportLen   = 500
	newAccountAge  = 24 * time.Hour
	authorCacheTTL = 5 * time.Minute
)

// SetCommunity enables the wiki and forum on this server.
func (s *Server) SetCommunity(c *community.Store) {
	s.community = c
	s.authors = &authorCache{m: map[int64]authorEntry{}}
	s.postLimiter = newRateLimiter(1.0/20, 6)  // ~6 posts then 1 per 20 s
	s.wikiLimiter = newRateLimiter(1.0/30, 10) // ~10 saves then 1 per 30 s
	s.reportLimiter = newRateLimiter(1.0/60, 5)
}

// Author is the public face of a user id: display name and admin badge.
type Author struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Admin bool   `json:"admin,omitempty"`
}

type authorEntry struct {
	a  Author
	at time.Time
}

// authorCache resolves user ids to names. The names live in the main
// database, which is on one shared connection, so they are cached rather than
// looked up per post.
type authorCache struct {
	mu sync.Mutex
	m  map[int64]authorEntry
}

func (s *Server) authorsFor(ids ...int64) map[int64]Author {
	out := make(map[int64]Author, len(ids))
	s.authors.mu.Lock()
	defer s.authors.mu.Unlock()
	for _, id := range ids {
		if _, done := out[id]; done || id == 0 {
			continue
		}
		if e, ok := s.authors.m[id]; ok && time.Since(e.at) < authorCacheTTL {
			out[id] = e.a
			continue
		}
		a := Author{ID: id, Name: "Former member"}
		if u, ok, err := s.store.GetUserByID(id); err == nil && ok {
			a.Name = u.DisplayName
			if a.Name == "" {
				a.Name = "User #" + strconv.FormatInt(id, 10)
			}
			a.Admin = u.IsAdmin
		}
		s.authors.m[id] = authorEntry{a: a, at: time.Now()}
		out[id] = a
	}
	return out
}

// forgetAuthor drops a cached name (after a rename, so it shows at once).
func (s *Server) forgetAuthor(id int64) {
	if s.authors == nil {
		return
	}
	s.authors.mu.Lock()
	delete(s.authors.m, id)
	s.authors.mu.Unlock()
}

func (s *Server) registerCommunity(mux *http.ServeMux) {
	if s.community == nil {
		mux.HandleFunc("/api/community/", func(w http.ResponseWriter, _ *http.Request) {
			writeErr(w, http.StatusNotFound, "the wiki and forum are not enabled on this server")
		})
		return
	}
	mux.HandleFunc("GET /api/community/wiki", s.wikiList)
	mux.HandleFunc("GET /api/community/wiki/{slug}", s.wikiGet)
	mux.HandleFunc("PUT /api/community/wiki/{slug}", s.requireUser(s.wikiSave))
	mux.HandleFunc("DELETE /api/community/wiki/{slug}", s.requireAdminUser(s.wikiDelete))
	mux.HandleFunc("GET /api/community/wiki/{slug}/history", s.wikiHistory)
	mux.HandleFunc("GET /api/community/wiki/{slug}/rev/{rev}", s.wikiRevision)
	mux.HandleFunc("POST /api/community/wiki/{slug}/revert", s.requireUser(s.wikiRevert))
	mux.HandleFunc("POST /api/community/wiki/{slug}/lock", s.requireAdminUser(s.wikiLock))
	mux.HandleFunc("POST /api/community/wiki/{slug}/visibility", s.requireAdminUser(s.wikiVisibility))
	mux.HandleFunc("POST /api/community/preview", s.requireUser(s.communityPreview))

	mux.HandleFunc("GET /api/community/forum", s.forumIndex)
	mux.HandleFunc("GET /api/community/forum/c/{slug}", s.forumCategory)
	mux.HandleFunc("POST /api/community/forum/c/{slug}", s.requireUser(s.forumNewThread))
	mux.HandleFunc("GET /api/community/forum/t/{id}", s.forumThread)
	mux.HandleFunc("POST /api/community/forum/t/{id}", s.requireUser(s.forumReply))
	mux.HandleFunc("PATCH /api/community/forum/t/{id}", s.requireUser(s.forumRenameThread))
	mux.HandleFunc("POST /api/community/forum/t/{id}/mod", s.requireAdminUser(s.forumThreadMod))
	mux.HandleFunc("POST /api/community/forum/t/{id}/reply-sender", s.requireAdminUser(s.forumReplySender))
	mux.HandleFunc("POST /api/community/inbound/{secret}", s.inboundEmail)
	mux.HandleFunc("PATCH /api/community/forum/p/{id}", s.requireUser(s.forumEditPost))
	mux.HandleFunc("DELETE /api/community/forum/p/{id}", s.requireUser(s.forumDeletePost))
	mux.HandleFunc("POST /api/community/forum/p/{id}/restore", s.requireAdminUser(s.forumRestorePost))
	mux.HandleFunc("POST /api/community/forum/p/{id}/report", s.requireUser(s.forumReport))
	mux.HandleFunc("GET /api/community/nodes/{pubkey}", s.nodeDiscussion)
	mux.HandleFunc("POST /api/community/nodes/{pubkey}", s.requireUser(s.nodeDiscussionPost))
	mux.HandleFunc("GET /api/community/node-counts", s.nodeDiscussionCounts)
	mux.HandleFunc("GET /api/community/reports", s.requireAdminUser(s.forumReports))
	mux.HandleFunc("POST /api/community/reports/{id}/resolve", s.requireAdminUser(s.forumResolveReport))
	mux.HandleFunc("GET /api/community/search", s.communitySearch)
}

// ---- shared checks ----

// viewer returns the signed-in user, if any (reads don't need one).
func (s *Server) viewer(r *http.Request) (store.User, bool) {
	u, _, ok := s.currentUser(r)
	return u, ok
}

// canPost writes the refusal and returns false unless the account may write.
func canPost(w http.ResponseWriter, u store.User) bool {
	if !u.EmailVerified {
		writeErr(w, http.StatusForbidden, "confirm your email address before posting")
		return false
	}
	return true
}

// cleanText trims and checks a field's length (in characters).
func cleanText(w http.ResponseWriter, field, v string, min, max int) (string, bool) {
	v = strings.TrimSpace(v)
	if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
		writeErr(w, http.StatusBadRequest, field+" contains invalid characters")
		return "", false
	}
	n := utf8.RuneCountInString(v)
	if n < min {
		if min == 1 {
			writeErr(w, http.StatusBadRequest, field+" is required")
		} else {
			writeErr(w, http.StatusBadRequest, field+" is too short")
		}
		return "", false
	}
	if n > max {
		writeErr(w, http.StatusBadRequest, field+" is too long")
		return "", false
	}
	return v, true
}

// linksAllowed enforces the new-account rule: no off-site links in the first
// day, which takes most of the value out of a throwaway spam account.
func linksAllowed(w http.ResponseWriter, u store.User, body string) bool {
	if u.IsAdmin {
		return true
	}
	created, err := time.Parse(time.RFC3339Nano, u.CreatedAt)
	if err != nil || time.Since(created) >= newAccountAge {
		return true
	}
	if community.CountExternalLinks(body) > 0 {
		writeErr(w, http.StatusForbidden, "new accounts can post links after their first day — remove the link for now")
		return false
	}
	return true
}

func (s *Server) allow(w http.ResponseWriter, rl *rateLimiter, u store.User) bool {
	if u.IsAdmin || rl.Allow(strconv.FormatInt(u.ID, 10)) {
		return true
	}
	writeErr(w, http.StatusTooManyRequests, "slow down — try again in a minute")
	return false
}

// communityErr maps store errors to statuses.
func (s *Server) communityErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, community.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, community.ErrForbidden):
		writeErr(w, http.StatusForbidden, "you can't change that")
	case errors.Is(err, community.ErrLocked):
		writeErr(w, http.StatusForbidden, "this is locked")
	case errors.Is(err, community.ErrConflict):
		writeErr(w, http.StatusConflict, "someone saved this page while you were editing — copy your text, reload, and apply it again")
	default:
		s.fail(w, err)
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}

func wikiSlug(w http.ResponseWriter, r *http.Request) (string, bool) {
	slug := r.PathValue("slug")
	if !community.ValidSlug(slug) {
		writeErr(w, http.StatusBadRequest, "invalid page name")
		return "", false
	}
	return slug, true
}

// ---- wiki ----

type wikiPageView struct {
	community.Page
	HTML      string `json:"html"`
	CreatedBy Author `json:"createdByAuthor"`
	UpdatedBy Author `json:"updatedByAuthor"`
	CanEdit   bool   `json:"canEdit"`
}

func (s *Server) wikiList(w http.ResponseWriter, r *http.Request) {
	u, _ := s.viewer(r)
	pages, err := s.community.Pages(u.IsAdmin)
	if err != nil {
		s.fail(w, err)
		return
	}
	ids := make([]int64, 0, len(pages))
	for _, p := range pages {
		ids = append(ids, p.UpdatedBy)
	}
	names := s.authorsFor(ids...)
	type item struct {
		community.PageSummary
		UpdatedByAuthor Author `json:"updatedByAuthor"`
	}
	out := make([]item, 0, len(pages))
	for _, p := range pages {
		out = append(out, item{p, names[p.UpdatedBy]})
	}
	writeJSON(w, map[string]any{"pages": out})
}

func (s *Server) pageView(p community.Page, u store.User, signedIn bool) wikiPageView {
	names := s.authorsFor(p.CreatedBy, p.UpdatedBy)
	return wikiPageView{
		Page: p, HTML: community.Render(p.Body),
		CreatedBy: names[p.CreatedBy], UpdatedBy: names[p.UpdatedBy],
		CanEdit: signedIn && u.EmailVerified && (!p.Locked || u.IsAdmin),
	}
}

func (s *Server) wikiGet(w http.ResponseWriter, r *http.Request) {
	slug, ok := wikiSlug(w, r)
	if !ok || !s.wikiVisible(w, r, slug) {
		return
	}
	p, err := s.community.Page(slug)
	if err != nil {
		s.communityErr(w, err)
		return
	}
	u, signedIn := s.viewer(r)
	writeJSON(w, s.pageView(p, u, signedIn))
}

// wikiVisible answers 404 — exactly as for a page that doesn't exist — when
// the page is admins-only and the viewer isn't an admin. Every route that
// reads or writes a page by slug goes through it.
func (s *Server) wikiVisible(w http.ResponseWriter, r *http.Request, slug string) bool {
	p, err := s.community.Page(slug)
	if err != nil || !p.AdminOnly {
		return true // missing pages are the route's own business (404 or create)
	}
	if u, ok := s.viewer(r); ok && u.IsAdmin {
		return true
	}
	writeErr(w, http.StatusNotFound, "not found")
	return false
}

func (s *Server) wikiSave(w http.ResponseWriter, r *http.Request, u store.User) {
	slug, ok := wikiSlug(w, r)
	if !ok || !s.wikiVisible(w, r, slug) || !canPost(w, u) {
		return
	}
	var req struct {
		Title   string `json:"title"`
		Body    string `json:"body"`
		Summary string `json:"summary"`
		BaseRev int    `json:"baseRev"`
	}
	if !decode(w, r, &req) {
		return
	}
	title, ok := cleanText(w, "title", req.Title, 1, maxTitleLen)
	if !ok {
		return
	}
	body, ok := cleanText(w, "page text", req.Body, 1, maxWikiBody)
	if !ok {
		return
	}
	summary, ok := cleanText(w, "edit summary", req.Summary, 0, maxSummaryLen)
	if !ok || !linksAllowed(w, u, body) || !s.allow(w, s.wikiLimiter, u) {
		return
	}
	p, err := s.community.SavePage(slug, title, body, summary, u.ID, u.IsAdmin, req.BaseRev)
	if err != nil {
		s.communityErr(w, err)
		return
	}
	s.log.Info("wiki page saved", "slug", slug, "rev", p.Rev, "user", u.ID)
	writeJSON(w, s.pageView(p, u, true))
}

func (s *Server) wikiHistory(w http.ResponseWriter, r *http.Request) {
	slug, ok := wikiSlug(w, r)
	if !ok || !s.wikiVisible(w, r, slug) {
		return
	}
	revs, err := s.community.History(slug)
	if err != nil {
		s.communityErr(w, err)
		return
	}
	ids := make([]int64, 0, len(revs))
	for _, v := range revs {
		ids = append(ids, v.UserID)
	}
	names := s.authorsFor(ids...)
	type item struct {
		community.Revision
		Author Author `json:"author"`
	}
	out := make([]item, 0, len(revs))
	for _, v := range revs {
		out = append(out, item{v, names[v.UserID]})
	}
	writeJSON(w, map[string]any{"revisions": out})
}

func (s *Server) wikiRevision(w http.ResponseWriter, r *http.Request) {
	slug, ok := wikiSlug(w, r)
	if !ok || !s.wikiVisible(w, r, slug) {
		return
	}
	n, err := strconv.Atoi(r.PathValue("rev"))
	if err != nil || n <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid revision")
		return
	}
	rev, err := s.community.RevisionOf(slug, n)
	if err != nil {
		s.communityErr(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"revision": rev, "html": community.Render(rev.Body), "author": s.authorsFor(rev.UserID)[rev.UserID],
	})
}

func (s *Server) wikiRevert(w http.ResponseWriter, r *http.Request, u store.User) {
	slug, ok := wikiSlug(w, r)
	if !ok || !s.wikiVisible(w, r, slug) || !canPost(w, u) {
		return
	}
	var req struct {
		Rev int `json:"rev"`
	}
	if !decode(w, r, &req) || !s.allow(w, s.wikiLimiter, u) {
		return
	}
	p, err := s.community.RevertPage(slug, req.Rev, u.ID, u.IsAdmin)
	if err != nil {
		s.communityErr(w, err)
		return
	}
	s.log.Info("wiki page reverted", "slug", slug, "to", req.Rev, "user", u.ID)
	writeJSON(w, s.pageView(p, u, true))
}

func (s *Server) wikiLock(w http.ResponseWriter, r *http.Request, u store.User) {
	slug, ok := wikiSlug(w, r)
	if !ok {
		return
	}
	var req struct {
		Locked bool `json:"locked"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := s.community.SetPageLocked(slug, req.Locked); err != nil {
		s.communityErr(w, err)
		return
	}
	s.log.Info("wiki page lock", "slug", slug, "locked", req.Locked, "admin", u.ID)
	writeJSON(w, map[string]bool{"ok": true})
}

// wikiVisibility makes a page admins-only, or public again (admin).
func (s *Server) wikiVisibility(w http.ResponseWriter, r *http.Request, u store.User) {
	slug, ok := wikiSlug(w, r)
	if !ok {
		return
	}
	var req struct {
		AdminOnly bool `json:"adminOnly"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := s.community.SetPageAdminOnly(slug, req.AdminOnly); err != nil {
		s.communityErr(w, err)
		return
	}
	s.log.Info("wiki page visibility", "slug", slug, "adminOnly", req.AdminOnly, "admin", u.ID)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) wikiDelete(w http.ResponseWriter, r *http.Request, u store.User) {
	slug, ok := wikiSlug(w, r)
	if !ok {
		return
	}
	if err := s.community.DeletePage(slug); err != nil {
		s.communityErr(w, err)
		return
	}
	s.log.Info("wiki page deleted", "slug", slug, "admin", u.ID)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) communityPreview(w http.ResponseWriter, r *http.Request, _ store.User) {
	var req struct {
		Body string `json:"body"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.Body) > maxWikiBody {
		writeErr(w, http.StatusBadRequest, "too long")
		return
	}
	writeJSON(w, map[string]string{"html": community.Render(req.Body)})
}

// ---- forum ----

type threadView struct {
	community.Thread
	Author   Author `json:"author"`
	LastUser Author `json:"lastAuthor"`
}

type postView struct {
	community.Post
	HTML    string `json:"html,omitempty"`
	Author  Author `json:"author"`
	Mine    bool   `json:"mine"`
	CanHide bool   `json:"canHide"`
}

func (s *Server) threadViews(ts []community.Thread) []threadView {
	ids := make([]int64, 0, 2*len(ts))
	for _, t := range ts {
		ids = append(ids, t.UserID, t.LastPostUser)
	}
	names := s.authorsFor(ids...)
	out := make([]threadView, 0, len(ts))
	for _, t := range ts {
		v := threadView{t, names[t.UserID], names[t.LastPostUser]}
		// A contact-inbox thread was opened by a visitor without an account.
		if t.Private && (t.UserID == 0 || t.LastPostUser == 0) {
			if c, err := s.community.Contact(t.ID); err == nil {
				guest := Author{Name: c.Name}
				if guest.Name == "" {
					guest.Name = c.Email
				}
				if t.UserID == 0 {
					v.Author = guest
				}
				if t.LastPostUser == 0 {
					v.LastUser = guest
				}
			}
		}
		out = append(out, v)
	}
	return out
}

func (s *Server) forumIndex(w http.ResponseWriter, r *http.Request) {
	u, _ := s.viewer(r)
	cats, err := s.community.Categories(u.IsAdmin)
	if err != nil {
		s.fail(w, err)
		return
	}
	recent, err := s.community.RecentThreads(u.IsAdmin, 15)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := map[string]any{"categories": cats, "recent": s.threadViews(recent)}
	if u.IsAdmin {
		if n, err := s.community.UnansweredContacts(); err == nil {
			out["unansweredContacts"] = n
		}
	}
	writeJSON(w, out)
}

func (s *Server) forumCategory(w http.ResponseWriter, r *http.Request) {
	u, _ := s.viewer(r)
	cat, err := s.community.Category(r.PathValue("slug"))
	if err != nil || !cat.Listed || (cat.Private && !u.IsAdmin) {
		s.communityErr(w, community.ErrNotFound)
		return
	}
	page := queryInt(r, "page", 0, 0, 1000)
	const per = 30
	ts, err := s.community.Threads(cat.ID, u.IsAdmin, per+1, page*per)
	if err != nil {
		s.fail(w, err)
		return
	}
	more := len(ts) > per
	if more {
		ts = ts[:per]
	}
	writeJSON(w, map[string]any{"category": cat, "threads": s.threadViews(ts), "more": more})
}

func (s *Server) forumNewThread(w http.ResponseWriter, r *http.Request, u store.User) {
	if !canPost(w, u) {
		return
	}
	cat, err := s.community.Category(r.PathValue("slug"))
	if err != nil || !cat.Listed {
		s.communityErr(w, community.ErrNotFound)
		return
	}
	if cat.Private {
		writeErr(w, http.StatusForbidden, "threads here are opened by the contact form")
		return
	}
	if cat.AdminOnly && !u.IsAdmin {
		writeErr(w, http.StatusForbidden, "only admins start threads here")
		return
	}
	var req struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if !decode(w, r, &req) {
		return
	}
	title, ok := cleanText(w, "title", req.Title, 3, maxTitleLen)
	if !ok {
		return
	}
	body, ok := cleanText(w, "message", req.Body, 1, maxPostBody)
	if !ok || !linksAllowed(w, u, body) || !s.allow(w, s.postLimiter, u) {
		return
	}
	th, err := s.community.CreateThread(cat.ID, title, body, u.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("forum thread created", "thread", th.ID, "category", cat.Slug, "user", u.ID)
	writeJSON(w, s.threadViews([]community.Thread{th})[0])
}

// canModerate: admins anywhere; a node's verified owner in its discussion.
func (s *Server) canModerate(u store.User, signedIn bool, th community.Thread) bool {
	if !signedIn {
		return false
	}
	if u.IsAdmin {
		return true
	}
	if th.NodePubkey == "" {
		return false
	}
	owner, ok, err := s.store.NodeOwner(th.NodePubkey)
	return err == nil && ok && owner.UserID == u.ID
}

func (s *Server) threadPayload(th community.Thread, u store.User, signedIn bool) (map[string]any, error) {
	posts, err := s.community.Posts(th.ID, u.IsAdmin)
	if err != nil {
		return nil, err
	}
	mod := s.canModerate(u, signedIn, th)
	ids := []int64{th.UserID, th.LastPostUser}
	for _, p := range posts {
		ids = append(ids, p.UserID)
	}
	names := s.authorsFor(ids...)
	var contact *community.ContactInfo
	if th.Private {
		if c, err := s.community.Contact(th.ID); err == nil {
			contact = &c
			// The visitor has no account (user id 0): show the name they gave.
			guest := c.Name
			if guest == "" {
				guest = c.Email
			}
			names[0] = Author{Name: guest}
		}
	}
	out := make([]postView, 0, len(posts))
	for _, p := range posts {
		v := postView{Post: p, Author: names[p.UserID]}
		if p.Body != "" {
			v.HTML = community.Render(p.Body)
		}
		// Sent and received messages are records: nobody edits them.
		v.Mine = signedIn && p.UserID == u.ID && p.Kind == ""
		v.CanHide = p.Hidden == "" && (v.Mine || mod)
		out = append(out, v)
	}
	res := map[string]any{
		"thread":    threadView{th, names[th.UserID], names[th.LastPostUser]},
		"posts":     out,
		"canReply":  signedIn && u.EmailVerified && (!th.Locked || u.IsAdmin),
		"canRename": signedIn && (th.UserID == u.ID || u.IsAdmin) && th.NodePubkey == "",
	}
	if contact != nil {
		res["contact"] = contact
		res["canReplySender"] = s.mailEnabled()
	}
	return res, nil
}

func (s *Server) forumThread(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	u, signedIn := s.viewer(r)
	th, err := s.community.Thread(id, u.IsAdmin)
	if err != nil {
		s.communityErr(w, err)
		return
	}
	out, err := s.threadPayload(th, u, signedIn)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, out)
}

func (s *Server) forumReply(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := pathID(w, r)
	if !ok || !canPost(w, u) {
		return
	}
	var req struct {
		Body string `json:"body"`
	}
	if !decode(w, r, &req) {
		return
	}
	body, ok := cleanText(w, "message", req.Body, 1, maxPostBody)
	if !ok || !linksAllowed(w, u, body) || !s.allow(w, s.postLimiter, u) {
		return
	}
	p, err := s.community.Reply(id, body, u.ID, u.IsAdmin)
	if err != nil {
		s.communityErr(w, err)
		return
	}
	writeJSON(w, postView{Post: p, HTML: community.Render(p.Body), Author: s.authorsFor(u.ID)[u.ID], Mine: true, CanHide: true})
}

func (s *Server) forumRenameThread(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Title string `json:"title"`
	}
	if !decode(w, r, &req) {
		return
	}
	title, ok := cleanText(w, "title", req.Title, 3, maxTitleLen)
	if !ok {
		return
	}
	if err := s.community.RenameThread(id, title, u.ID, u.IsAdmin); err != nil {
		s.communityErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) forumThreadMod(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Pinned *bool `json:"pinned"`
		Locked *bool `json:"locked"`
		Hidden *bool `json:"hidden"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := s.community.ThreadMod(id, req.Pinned, req.Locked, req.Hidden); err != nil {
		s.communityErr(w, err)
		return
	}
	s.log.Info("forum thread moderated", "thread", id, "pinned", req.Pinned, "locked", req.Locked, "hidden", req.Hidden, "admin", u.ID)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) forumEditPost(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Body string `json:"body"`
	}
	if !decode(w, r, &req) {
		return
	}
	body, ok := cleanText(w, "message", req.Body, 1, maxPostBody)
	if !ok || !linksAllowed(w, u, body) || !s.allow(w, s.postLimiter, u) {
		return
	}
	p, err := s.community.EditPost(id, body, u.ID, u.IsAdmin)
	if err != nil {
		s.communityErr(w, err)
		return
	}
	writeJSON(w, postView{Post: p, HTML: community.Render(p.Body), Author: s.authorsFor(p.UserID)[p.UserID], Mine: p.UserID == u.ID, CanHide: true})
}

func (s *Server) forumDeletePost(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	p, err := s.community.Post(id)
	if err != nil {
		s.communityErr(w, err)
		return
	}
	reason := "author"
	if p.UserID != u.ID {
		th, err := s.community.Thread(p.ThreadID, true)
		if err != nil {
			s.communityErr(w, err)
			return
		}
		if !s.canModerate(u, true, th) {
			s.communityErr(w, community.ErrForbidden)
			return
		}
		reason = "moderator"
	}
	// The store's own check is author-or-admin; a node owner moderating their
	// node's discussion was cleared above.
	if err := s.community.SetPostHidden(id, reason, u.ID, true); err != nil {
		s.communityErr(w, err)
		return
	}
	if reason == "moderator" {
		s.log.Info("forum post removed", "post", id, "by", u.ID)
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) forumRestorePost(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.community.SetPostHidden(id, "", u.ID, true); err != nil {
		s.communityErr(w, err)
		return
	}
	s.log.Info("forum post restored", "post", id, "admin", u.ID)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) forumReport(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := pathID(w, r)
	if !ok || !canPost(w, u) {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if !decode(w, r, &req) {
		return
	}
	reason, ok := cleanText(w, "reason", req.Reason, 1, maxReportLen)
	if !ok || !s.allow(w, s.reportLimiter, u) {
		return
	}
	if err := s.community.ReportPost(id, u.ID, reason); err != nil {
		s.communityErr(w, err)
		return
	}
	s.log.Info("forum post reported", "post", id, "user", u.ID)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) forumReports(w http.ResponseWriter, _ *http.Request, _ store.User) {
	reps, err := s.community.OpenReports()
	if err != nil {
		s.fail(w, err)
		return
	}
	ids := make([]int64, 0, 2*len(reps))
	for _, rp := range reps {
		ids = append(ids, rp.UserID, rp.PostUser)
	}
	names := s.authorsFor(ids...)
	type item struct {
		community.Report
		Reporter Author `json:"reporter"`
		Poster   Author `json:"poster"`
	}
	out := make([]item, 0, len(reps))
	for _, rp := range reps {
		out = append(out, item{rp, names[rp.UserID], names[rp.PostUser]})
	}
	writeJSON(w, map[string]any{"reports": out})
}

func (s *Server) forumResolveReport(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.community.ResolveReport(id, u.ID); err != nil {
		s.communityErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ---- node discussions ----

func (s *Server) nodeDiscussion(w http.ResponseWriter, r *http.Request) {
	pubkey := strings.ToUpper(r.PathValue("pubkey"))
	if !validPubkey(pubkey) {
		writeErr(w, http.StatusBadRequest, "invalid node public key")
		return
	}
	u, signedIn := s.viewer(r)
	th, err := s.community.NodeThread(pubkey, u.IsAdmin)
	if errors.Is(err, community.ErrNotFound) {
		writeJSON(w, map[string]any{"thread": nil, "posts": []postView{}, "canReply": signedIn && u.EmailVerified})
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	out, err := s.threadPayload(th, u, signedIn)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, out)
}

func (s *Server) nodeDiscussionPost(w http.ResponseWriter, r *http.Request, u store.User) {
	pubkey := strings.ToUpper(r.PathValue("pubkey"))
	if !validPubkey(pubkey) {
		writeErr(w, http.StatusBadRequest, "invalid node public key")
		return
	}
	if !canPost(w, u) {
		return
	}
	var req struct {
		Body string `json:"body"`
	}
	if !decode(w, r, &req) {
		return
	}
	body, ok := cleanText(w, "message", req.Body, 1, maxPostBody)
	if !ok || !linksAllowed(w, u, body) || !s.allow(w, s.postLimiter, u) {
		return
	}
	if exists, err := s.store.NodeExists(pubkey); err != nil {
		s.fail(w, err)
		return
	} else if !exists {
		writeErr(w, http.StatusNotFound, "unknown node")
		return
	}
	title := s.store.NodeName(pubkey)
	if title == "" {
		title = "Node " + pubkey[:8]
	}
	p, err := s.community.PostToNode(pubkey, title, body, u.ID, u.IsAdmin)
	if err != nil {
		s.communityErr(w, err)
		return
	}
	writeJSON(w, postView{Post: p, HTML: community.Render(p.Body), Author: s.authorsFor(u.ID)[u.ID], Mine: true, CanHide: true})
}

func (s *Server) nodeDiscussionCounts(w http.ResponseWriter, _ *http.Request) {
	c, err := s.community.NodeThreadCounts()
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"counts": c})
}

// ---- search ----

func (s *Server) communitySearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(q) < 2 {
		writeJSON(w, map[string]any{"hits": []community.SearchHit{}})
		return
	}
	if r := []rune(q); len(r) > 100 {
		q = string(r[:100])
	}
	u, _ := s.viewer(r)
	hits, err := s.community.Search(q, u.IsAdmin, 20)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"hits": hits})
}
