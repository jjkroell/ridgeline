package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jjkroell/ridgeline/internal/github"
	"github.com/jjkroell/ridgeline/internal/store"
)

// Suggestions: Contact us → Suggest a change. A signed-in member describes a
// change to the site; it's filed in the admin inbox as a conversation (kind
// "suggestion"), where admins discuss it, can email the member, and — if it's
// worth doing — press "Send to GitHub", which opens an issue on the project's
// repository through a token in the config. Nothing reaches the public
// repository without an admin's say-so, and the member's email never does.
// Once sent, WatchSuggestions checks the issue every hour; when it's closed as
// done, the member gets an email saying their suggestion shipped.

const (
	suggestTitleMax = 120
	suggestBodyMax  = 4000
	suggestPageMax  = 200
	// suggestPerDay caps one member's suggestions in 24 hours.
	suggestPerDay = 5
)

// SetGitHub connects suggestions to a repository (nil client = not connected).
func (s *Server) SetGitHub(c *github.Client, label string) {
	s.gh = c
	s.ghLabel = strings.TrimSpace(label)
	if s.ghLabel == "" {
		s.ghLabel = "suggestion"
	}
}

// ghRepo is the connected repository ("" when not connected), for the console.
func (s *Server) ghRepo() string {
	if s.gh == nil {
		return ""
	}
	return s.gh.Repo()
}

// cleanText trims, and rejects invalid UTF-8 and NULs.
func cleanText(v string) (string, bool) {
	v = strings.TrimSpace(v)
	return v, utf8.ValidString(v) && !strings.ContainsRune(v, 0)
}

// POST /api/suggestions {title, body, page, credit}: members only.
func (s *Server) suggest(w http.ResponseWriter, r *http.Request, u store.User) {
	var req struct {
		Title  string `json:"title"`
		Body   string `json:"body"`
		Page   string `json:"page"`
		Credit bool   `json:"credit"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	if !u.EmailVerified && !u.IsOwner {
		writeErr(w, http.StatusForbidden, "confirm your email address first, so we can tell you what happens to it")
		return
	}
	title, ok1 := cleanText(req.Title)
	body, ok2 := cleanText(req.Body)
	page, ok3 := cleanText(req.Page)
	title = strings.Join(strings.Fields(title), " ") // one line
	page = strings.Join(strings.Fields(page), " ")
	switch {
	case !ok1 || !ok2 || !ok3:
		writeErr(w, http.StatusBadRequest, "the suggestion contains invalid characters")
		return
	case utf8.RuneCountInString(title) < 3 || utf8.RuneCountInString(title) > suggestTitleMax:
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("give it a short title (3 to %d characters)", suggestTitleMax))
		return
	case body == "" || utf8.RuneCountInString(body) > suggestBodyMax:
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("describe the change (at most %d characters)", suggestBodyMax))
		return
	case utf8.RuneCountInString(page) > suggestPageMax:
		writeErr(w, http.StatusBadRequest, "the page is too long")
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
	name := u.DisplayName
	id, err := s.store.CreateSuggestion(u.ID, name, u.Email, title, page, body, req.Credit)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("suggestion filed", "id", id, "user", u.ID)
	who := name
	if who == "" {
		who = "A member"
	}
	msg := body
	if page != "" {
		msg = "Page: " + page + "\n\n" + body
	}
	s.tellAdmins("suggestion", fmt.Sprintf("[Ridgeline] New suggestion: %s", title),
		fmt.Sprintf("%s suggested “%s”:", who, title), msg, id)
	writeJSON(w, map[string]bool{"ok": true})
}

// mention matches an @name GitHub would turn into a notification.
var mention = regexp.MustCompile(`@([A-Za-z0-9])`)

// noMentions stops text from pinging GitHub users: a zero-width space after @.
func noMentions(v string) string { return mention.ReplaceAllString(v, "@​$1") }

// suggestionFooter is appended to every issue: where it came from, and who
// (by name only if they agreed).
func suggestionFooter(t store.ContactThread) string {
	var b strings.Builder
	b.WriteString("\n\n---\n")
	if t.Page != "" {
		b.WriteString("**Page:** " + noMentions(t.Page) + "\n\n")
	}
	who := "a Ridgeline member"
	if t.Credit && t.Name != "" {
		who = "**" + noMentions(t.Name) + "**"
	}
	b.WriteString("_Suggested by " + who + " through Ridgeline's Contact us page, and sent here by an admin._")
	return b.String()
}

// POST /api/admin/contact/{id}/github {title, body}: open the GitHub issue for
// a suggestion. The admin may tidy the title and description first; the
// footer (page, who) is added here.
func (s *Server) adminSuggestionToGitHub(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := contactID(w, r)
	if !ok {
		return
	}
	if s.gh == nil {
		writeErr(w, http.StatusServiceUnavailable, "GitHub isn't connected on this server")
		return
	}
	var req struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	title, ok1 := cleanText(req.Title)
	body, ok2 := cleanText(req.Body)
	title = strings.Join(strings.Fields(title), " ")
	if !ok1 || !ok2 || title == "" || body == "" || utf8.RuneCountInString(title) > 200 || utf8.RuneCountInString(body) > maxContactPost {
		writeErr(w, http.StatusBadRequest, "a title and a description are needed")
		return
	}
	t, _, err := s.store.ContactThread(id)
	if err != nil {
		s.contactErr(w, err)
		return
	}
	if t.Kind != "suggestion" && t.Kind != "edit" {
		writeErr(w, http.StatusBadRequest, "only suggestions go to GitHub")
		return
	}
	if t.GHIssue != 0 {
		writeErr(w, http.StatusConflict, fmt.Sprintf("already sent as #%d", t.GHIssue))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	// An edit becomes a pull request (body = the new wording); a suggestion an issue.
	var issue github.Issue
	if t.Kind == "edit" {
		why := ""
		if _, posts, err := s.store.ContactThread(id); err == nil && len(posts) > 0 {
			why = posts[0].Body
		}
		issue.Number, issue.URL, err = s.openEditPull(ctx, t, why, title, strings.Join(strings.Fields(body), " "))
	} else {
		issue, err = s.gh.CreateIssue(ctx, noMentions(title), noMentions(body)+suggestionFooter(t), []string{s.ghLabel})
	}
	if err != nil {
		s.log.Error("suggestion: sending to GitHub", "id", id, "kind", t.Kind, "err", err)
		if isBadEdit(err) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, "GitHub refused it: "+err.Error())
		return
	}
	p, err := s.store.SetSuggestionIssue(id, u.ID, issue.Number, issue.URL)
	if err != nil {
		// The issue exists but isn't recorded: say so, so nobody sends it twice.
		s.log.Error("suggestion: recording the GitHub issue", "id", id, "issue", issue.Number, "err", err)
		writeErr(w, http.StatusInternalServerError, fmt.Sprintf("opened %s but couldn't record it here", issue.URL))
		return
	}
	s.log.Info("suggestion sent to GitHub", "id", id, "issue", issue.Number, "admin", u.ID)

	// Tell the member it's been taken up, and where to follow it.
	if to, _, err := s.store.ContactRecipientFor(id); err == nil && to.Email != "" && s.mailEnabled() && t.Kind == "edit" {
		subject, text, htmlBody := editSentEmail(t.Subject, issue.URL)
		s.mail.SendAsync("suggestion-sent", to.Email, subject, text, htmlBody)
	} else if err == nil && to.Email != "" && s.mailEnabled() {
		subject := "Your Ridgeline suggestion is on GitHub"
		text := fmt.Sprintf("Thanks for your suggestion, “%s”. The admins have added it to the project's list of changes on GitHub:\n%s\n\n"+
			"You can follow it there; you don't need a GitHub account to read it. We'll email you when it's done.\n", t.Subject, issue.URL)
		htmlBody := fmt.Sprintf(`<p>Thanks for your suggestion, “%s”. The admins have added it to the project's list of changes on GitHub:</p>`+
			`<p><a href="%s">%s</a></p><p>You can follow it there; you don't need a GitHub account to read it. We'll email you when it's done.</p>`,
			html.EscapeString(t.Subject), html.EscapeString(issue.URL), html.EscapeString(issue.URL))
		s.mail.SendAsync("suggestion-sent", to.Email, subject, text, htmlBody)
	}
	writeJSON(w, map[string]any{"post": p, "issue": issue.Number, "url": issue.URL})
}

// WatchSuggestions checks the open GitHub issues every hour, records when one
// is closed, and emails the member when it was closed as done. Returns at once
// when GitHub isn't connected.
func (s *Server) WatchSuggestions(ctx context.Context) {
	if s.gh == nil {
		return
	}
	t := time.NewTimer(2 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.checkSuggestions(ctx)
		t.Reset(time.Hour)
	}
}

func (s *Server) checkSuggestions(ctx context.Context) {
	open, err := s.store.OpenSuggestionIssues()
	if err != nil {
		s.log.Error("suggestions: listing open issues", "err", err)
		return
	}
	for _, x := range open {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		var issue github.Issue
		var err error
		if x.Kind == "edit" {
			// A pull request: done when merged, not planned when closed without.
			var pr github.Pull
			pr, err = s.gh.GetPull(cctx, x.Issue)
			issue = github.Issue{Number: pr.Number, URL: pr.URL, State: pr.State}
			if pr.State == "closed" {
				issue.StateReason = "not_planned"
				if pr.Merged {
					issue.StateReason = "completed"
				}
			}
		} else {
			issue, err = s.gh.GetIssue(cctx, x.Issue)
		}
		cancel()
		reason := ""
		switch {
		case err != nil && (strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "HTTP 410")):
			reason = "deleted"
		case err != nil:
			s.log.Warn("suggestions: checking an issue", "issue", x.Issue, "err", err)
			continue
		case issue.State != "closed":
			continue
		default:
			reason = issue.StateReason
		}
		note := map[string]string{
			"completed":   "Closed on GitHub as done",
			"not_planned": "Closed on GitHub as not planned",
			"duplicate":   "Closed on GitHub as a duplicate",
			"deleted":     "The GitHub issue was deleted or moved",
		}[reason]
		if note == "" {
			note = "Closed on GitHub"
		}
		what := "issue"
		if x.Kind == "edit" {
			what = "pull request"
			note = map[string]string{"completed": "Merged on GitHub", "not_planned": "Closed on GitHub without merging"}[reason]
			if note == "" {
				note = "The GitHub pull request was deleted or moved"
			}
		}
		if _, err := s.store.CloseSuggestionIssue(x.ID, reason, fmt.Sprintf("%s (%s #%d)", note, what, x.Issue)); err != nil {
			if !errors.Is(err, store.ErrContactNotFound) {
				s.log.Error("suggestions: recording a closed issue", "id", x.ID, "err", err)
			}
			continue
		}
		s.log.Info("suggestion closed on GitHub", "id", x.ID, "issue", x.Issue, "reason", reason)
		if reason == "completed" && x.Email != "" && s.mailEnabled() {
			subject := "Your Ridgeline suggestion is done"
			if x.Kind == "edit" {
				subject = "Your suggested edit to Ridgeline is done"
			}
			text := fmt.Sprintf("Good news: the change you suggested, “%s”, is done. It's on the site now, or will be with the next update.\n\n%s\n\nThanks for helping make Ridgeline better.\n", x.Title, x.URL)
			htmlBody := fmt.Sprintf(`<p>Good news: the change you suggested, “%s”, is done. It's on the site now, or will be with the next update.</p><p><a href="%s">%s</a></p><p>Thanks for helping make Ridgeline better.</p>`,
				html.EscapeString(x.Title), html.EscapeString(x.URL), html.EscapeString(x.URL))
			s.mail.SendAsync("suggestion-done", x.Email, subject, text, htmlBody)
		}
	}
}
