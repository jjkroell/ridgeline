package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jjkroell/ridgeline/internal/store"
	"github.com/jjkroell/ridgeline/internal/textedit"
)

// Suggested edits: on the FAQ and Settings pages a signed-in member can pick
// a paragraph, reword it, and send that as a suggestion. It is filed in the
// admin inbox (kind "edit") with the paragraph before and after; an admin may
// adjust the wording, then "Open pull request" changes exactly that paragraph
// in the page's source on a new branch and opens a pull request. When it's
// merged, the member is emailed (WatchSuggestions). The paragraph is found in
// the source on GitHub's default branch by its text (package textedit), so
// the site and the repository must not have drifted apart for that paragraph.

// editPages maps a page to its source file in the repository. Only these
// offer "Suggest an edit".
var editPages = map[string]string{
	"/faq":      "web/src/routes/faq/+page.svelte",
	"/settings": "web/src/routes/settings/+page.svelte",
}

const (
	editMaxMarkup = 4000
	editMaxWhy    = 2000
	editSrcTTL    = 10 * time.Minute
)

// editSource caches each page's source from GitHub for editSrcTTL, so
// members clicking around a page don't call GitHub every time.
type editSource struct {
	mu     sync.Mutex
	branch string
	files  map[string]editFile
}

type editFile struct {
	text, sha string
	at        time.Time
}

// pageSource returns the page's source on the default branch, and the branch.
// fresh skips the cache (opening a pull request needs the current file).
func (s *Server) pageSource(ctx context.Context, path string, fresh bool) (editFile, string, error) {
	s.editSrc.mu.Lock()
	defer s.editSrc.mu.Unlock()
	if s.editSrc.files == nil {
		s.editSrc.files = map[string]editFile{}
	}
	if f, ok := s.editSrc.files[path]; ok && !fresh && time.Since(f.at) < editSrcTTL {
		return f, s.editSrc.branch, nil
	}
	if s.editSrc.branch == "" || fresh {
		b, err := s.gh.DefaultBranch(ctx)
		if err != nil {
			return editFile{}, "", err
		}
		s.editSrc.branch = b
	}
	f, err := s.gh.GetFile(ctx, path, s.editSrc.branch)
	if err != nil {
		return editFile{}, "", err
	}
	ef := editFile{text: f.Text, sha: f.SHA, at: time.Now()}
	s.editSrc.files[path] = ef
	return ef, s.editSrc.branch, nil
}

// GET /api/edits: whether "Suggest an edit" is offered, and on which pages.
func (s *Server) editsEnabled(w http.ResponseWriter, _ *http.Request) {
	pages := []string{}
	if s.gh != nil {
		for p := range editPages {
			pages = append(pages, p)
		}
		sort.Strings(pages)
	}
	writeJSON(w, map[string]any{"enabled": s.gh != nil, "pages": pages})
}

func editPageFile(w http.ResponseWriter, page string) (string, bool) {
	file, ok := editPages[page]
	if !ok {
		writeErr(w, http.StatusBadRequest, "edits can't be suggested on that page")
	}
	return file, ok
}

// POST /api/edits/source {page, text}: the paragraph whose text the member
// clicked, as editable markup.
func (s *Server) editSourceParagraph(w http.ResponseWriter, r *http.Request, _ store.User) {
	if s.gh == nil {
		writeErr(w, http.StatusServiceUnavailable, "suggesting edits isn't available on this server")
		return
	}
	var req struct {
		Page string `json:"page"`
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	file, ok := editPageFile(w, req.Page)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	src, _, err := s.pageSource(ctx, file, false)
	if err != nil {
		s.log.Error("edits: reading the page source", "file", file, "err", err)
		writeErr(w, http.StatusBadGateway, "couldn't read the page's text from GitHub — please try again later")
		return
	}
	p, ok := textedit.Find(src.text, req.Text)
	if !ok {
		writeErr(w, http.StatusUnprocessableEntity,
			"this part of the page is built by the site's code, so it can't be edited here. Use Contact us → Suggest a change to describe the change instead")
		return
	}
	writeJSON(w, map[string]string{"markup": p.Markup, "section": p.Section, "heading": p.Heading})
}

// POST /api/edits {page, old, new, why, credit}: file a suggested edit.
func (s *Server) suggestEdit(w http.ResponseWriter, r *http.Request, u store.User) {
	if s.gh == nil {
		writeErr(w, http.StatusServiceUnavailable, "suggesting edits isn't available on this server")
		return
	}
	var req struct {
		Page   string `json:"page"`
		Old    string `json:"old"`
		New    string `json:"new"`
		Why    string `json:"why"`
		Credit bool   `json:"credit"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	if !u.EmailVerified && !u.IsOwner {
		writeErr(w, http.StatusForbidden, "confirm your email address first, so we can tell you what happens to it")
		return
	}
	file, ok := editPageFile(w, req.Page)
	if !ok {
		return
	}
	newMk, ok1 := cleanText(req.New)
	why, ok2 := cleanText(req.Why)
	if !ok1 || !ok2 {
		writeErr(w, http.StatusBadRequest, "the edit contains invalid characters")
		return
	}
	newMk = strings.Join(strings.Fields(newMk), " ")
	switch {
	case newMk == "" || utf8.RuneCountInString(newMk) > editMaxMarkup:
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("the new wording is needed (at most %d characters)", editMaxMarkup))
		return
	case utf8.RuneCountInString(why) > editMaxWhy:
		writeErr(w, http.StatusBadRequest, "the reason is too long")
		return
	case newMk == req.Old:
		writeErr(w, http.StatusBadRequest, "nothing was changed")
		return
	}
	if err := textedit.Check(newMk); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	since := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	if n, err := s.store.SuggestionsSince(u.ID, since); err != nil {
		s.fail(w, err)
		return
	} else if n >= suggestPerDay {
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("that's %d suggestions today, the most for one day — please try again tomorrow", suggestPerDay))
		return
	}
	// The paragraph must still be on the page as they saw it.
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	src, _, err := s.pageSource(ctx, file, false)
	if err != nil {
		s.log.Error("edits: reading the page source", "file", file, "err", err)
		writeErr(w, http.StatusBadGateway, "couldn't read the page's text from GitHub — please try again later")
		return
	}
	p, ok := textedit.FindMarkup(src.text, req.Old)
	if !ok {
		writeErr(w, http.StatusConflict, "that paragraph has changed since the page loaded — reload the page and try again")
		return
	}
	where := strings.TrimPrefix(req.Page, "/")
	where = strings.ToUpper(where[:1]) + where[1:]
	if req.Page == "/faq" {
		where = "FAQ"
	}
	subject := "Edit: " + where
	if p.Heading != "" {
		subject += " — " + p.Heading
	}
	if r := []rune(subject); len(r) > 120 {
		subject = string(r[:119]) + "…"
	}
	pageRef := req.Page
	if p.Section != "" {
		pageRef += "#" + p.Section
	}
	id, err := s.store.CreateEdit(u.ID, u.DisplayName, u.Email, subject, pageRef, why, p.Markup, newMk, req.Credit)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("suggested edit filed", "id", id, "user", u.ID, "page", pageRef)
	who := u.DisplayName
	if who == "" {
		who = "A member"
	}
	msg := "Before:\n" + textedit.Plain(p.Markup) + "\n\nAfter:\n" + textedit.Plain(newMk)
	if why != "" {
		msg = "Why: " + why + "\n\n" + msg
	}
	s.tellAdmins("suggestion", fmt.Sprintf("[Ridgeline] Suggested edit: %s", subject), fmt.Sprintf("%s suggested an edit on %s:", who, pageRef), msg, id)
	writeJSON(w, map[string]bool{"ok": true})
}

// openEditPull changes the paragraph on a new branch and opens the pull
// request. newMk is the wording as the admin left it.
func (s *Server) openEditPull(ctx context.Context, t store.ContactThread, why, title, newMk string) (int, string, error) {
	page, _, _ := strings.Cut(t.Page, "#")
	file, ok := editPages[page]
	if !ok {
		return 0, "", fmt.Errorf("unknown page %q", t.Page)
	}
	if err := textedit.Check(newMk); err != nil {
		return 0, "", errBadEdit{err.Error()}
	}
	src, base, err := s.pageSource(ctx, file, true)
	if err != nil {
		return 0, "", err
	}
	p, ok := textedit.FindMarkup(src.text, t.EditOld)
	if !ok {
		return 0, "", errBadEdit{"the paragraph isn't on the page in that form any more (it was changed or removed since), so the edit can't be applied"}
	}
	out, err := textedit.Apply(src.text, p, newMk)
	if err != nil {
		return 0, "", errBadEdit{err.Error()}
	}
	if out == src.text {
		return 0, "", errBadEdit{"the new wording is the same as the page's"}
	}
	head, err := s.gh.BranchSHA(ctx, base)
	if err != nil {
		return 0, "", err
	}
	branch := fmt.Sprintf("suggestion/edit-%d", t.ID)
	if err := s.gh.CreateBranch(ctx, branch, head); err != nil {
		// Left over from an attempt that failed later on: use a fresh name.
		branch = fmt.Sprintf("suggestion/edit-%d-%d", t.ID, time.Now().Unix())
		if err := s.gh.CreateBranch(ctx, branch, head); err != nil {
			return 0, "", err
		}
	}
	who := "a Ridgeline member"
	if t.Credit && t.Name != "" {
		who = noMentions(t.Name)
	}
	msg := noMentions(title) + "\n\nSuggested by " + who + " through Ridgeline's Suggest an edit, and sent by an admin."
	if err := s.gh.UpdateFile(ctx, file, branch, out, src.sha, msg); err != nil {
		return 0, "", err
	}
	quote := func(v string) string { return "> " + strings.ReplaceAll(noMentions(textedit.Plain(v)), "\n", "\n> ") }
	var body strings.Builder
	if why != "" && why != "(no reason given)" {
		body.WriteString(noMentions(why) + "\n\n")
	}
	body.WriteString("**Before**\n" + quote(t.EditOld) + "\n\n**After**\n" + quote(newMk) + "\n\n")
	body.WriteString("Only this paragraph of `" + file + "` changes.")
	foot := suggestionFooter(t)
	foot = strings.Replace(foot, "through Ridgeline's Contact us page", "through Ridgeline's Suggest an edit", 1)
	body.WriteString(foot)
	pr, err := s.gh.CreatePull(ctx, noMentions(title), body.String(), branch, base)
	if err != nil {
		return 0, "", err
	}
	if err := s.gh.AddLabels(ctx, pr.Number, []string{s.ghLabel}); err != nil {
		s.log.Warn("edits: labelling the pull request", "pr", pr.Number, "err", err)
	}
	return pr.Number, pr.URL, nil
}

// errBadEdit: the edit itself can't be applied (shown to the admin as is).
type errBadEdit struct{ msg string }

func (e errBadEdit) Error() string { return e.msg }

func isBadEdit(err error) bool {
	var b errBadEdit
	return errors.As(err, &b)
}

// editSentEmail tells the member their edit is now a pull request.
func editSentEmail(title, url string) (subject, text, htmlBody string) {
	subject = "Your suggested edit to Ridgeline is on GitHub"
	text = fmt.Sprintf("Thanks for your suggested edit (%s). The admins have turned it into a change on the project's GitHub:\n%s\n\n"+
		"You can follow it there; you don't need a GitHub account to read it. We'll email you when it's on the site.\n", title, url)
	htmlBody = fmt.Sprintf(`<p>Thanks for your suggested edit (%s). The admins have turned it into a change on the project's GitHub:</p>`+
		`<p><a href="%s">%s</a></p><p>You can follow it there; you don't need a GitHub account to read it. We'll email you when it's on the site.</p>`,
		html.EscapeString(title), html.EscapeString(url), html.EscapeString(url))
	return
}
