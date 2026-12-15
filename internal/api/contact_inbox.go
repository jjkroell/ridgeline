package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jjkroell/ridgeline/internal/store"
)

// Contact inbox: every Contact us message opens a conversation that only
// admins see, in the admin console (/admin, then /admin/contact/<id>). Admins
// add notes among themselves, then one of them answers with "Reply via email":
// that emails the sender and keeps the reply in the conversation, so everyone
// sees what was sent and that it was answered. The sender never sees the
// conversation. Their emailed answer comes back into it when inbound email is
// set up (contact_inbound.go); otherwise it goes to the contactTo mailbox.
//
// Email to admins: only the first message. Every admin gets a copy (one email
// each, so no one sees the others' addresses) with a link to the console;
// notes, replies and their emailed answers stay in the console, no email.
//
// The sender's email address never leaves the server: admins answer from
// here, not from their own mailbox.

// maxContactPost bounds a note or reply.
const maxContactPost = 10000

// contactLink is the admin-console page for a conversation.
func (s *Server) contactLink(id int64) string {
	return strings.TrimRight(s.mail.BaseURL(), "/") + "/admin/contact/" + strconv.FormatInt(id, 10)
}

// contactToInbox files the message and emails each admin a copy (see
// contactCopyTo).
func (s *Server) contactToInbox(w http.ResponseWriter, userID int64, name, email, message string) {
	// The heads-up names them but never carries their address: answers go
	// through the console.
	who := name
	if who == "" {
		who = "Someone (no name given)"
	}
	first, _, _ := strings.Cut(message, "\n")
	first = strings.TrimSpace(first)
	if r := []rune(first); len(r) > 70 {
		first = string(r[:70]) + "…"
	}
	id, err := s.store.CreateContact(userID, name, email, first, message)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("contact message filed", "id", id, "from", email, "user", userID)

	if userID != 0 {
		who += " (signed-in member)"
	}
	s.tellAdmins("contact", fmt.Sprintf("[Ridgeline] New contact message from %s", who), who+" wrote:", message, id)
	writeJSON(w, map[string]bool{"ok": true})
}

// tellAdmins emails each admin (contactCopyTo) a copy of a new message or
// suggestion. A copy, so it isn't missed by those not looking at the console;
// answering it by email would skip the others, so it says where to answer.
func (s *Server) tellAdmins(kind, subject, lead, message string, id int64) {
	to := s.contactCopyTo()
	if len(to) == 0 || !s.mailEnabled() {
		return
	}
	link := s.contactLink(id)
	text := fmt.Sprintf("%s\n\n%s\n\nRead and answer it in the admin console:\n%s\n", lead, message, link)
	htmlBody := fmt.Sprintf(`<p><b>%s</b></p><blockquote style="white-space:pre-wrap">%s</blockquote>`+
		`<p><a href="%s">Read and answer it in the admin console</a>. Replies sent from there are kept with the message.</p>`,
		html.EscapeString(lead), html.EscapeString(message), html.EscapeString(link))
	for _, addr := range to {
		s.mail.SendAsync(kind, addr, subject, text, htmlBody)
	}
}

// contactCopyTo is who gets a new Contact us message by email: on the live
// site, every admin's registered address; with none (or on a dev/test server,
// whose admins are copied from the live site's and mustn't be mailed about
// test messages), the contactTo mailbox.
func (s *Server) contactCopyTo() []string {
	if s.env == "" {
		admins, err := s.store.AdminEmails()
		if err != nil {
			s.log.Error("contact: listing admin emails", "err", err)
		}
		if len(admins) > 0 {
			return admins
		}
	}
	if s.contactTo != "" {
		return []string{s.contactTo}
	}
	return nil
}

func contactID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}

func (s *Server) contactErr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrContactNotFound) {
		writeErr(w, http.StatusNotFound, "no such message")
		return
	}
	s.fail(w, err)
}

// contactBody reads {"body": "..."}: trimmed, valid UTF-8, 1..maxContactPost characters.
func contactBody(w http.ResponseWriter, r *http.Request, field string) (string, bool) {
	var req struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return "", false
	}
	v := strings.TrimSpace(req.Body)
	switch n := utf8.RuneCountInString(v); {
	case !utf8.ValidString(v) || strings.ContainsRune(v, 0):
		writeErr(w, http.StatusBadRequest, field+" contains invalid characters")
	case n == 0:
		writeErr(w, http.StatusBadRequest, field+" is required")
	case n > maxContactPost:
		writeErr(w, http.StatusBadRequest, field+" is too long")
	default:
		return v, true
	}
	return "", false
}

// GET /api/admin/contact: every conversation, and how many wait on us.
func (s *Server) adminContactList(w http.ResponseWriter, _ *http.Request, _ store.User) {
	list, err := s.store.ContactThreads()
	if err != nil {
		s.fail(w, err)
		return
	}
	waiting := 0
	for _, c := range list {
		if c.Waiting {
			waiting++
		}
	}
	writeJSON(w, map[string]any{"threads": list, "waiting": waiting, "canEmail": s.mailEnabled(), "repliesReturn": s.inboundOn(), "github": s.ghRepo()})
}

// GET /api/admin/contact/{id}
func (s *Server) adminContactGet(w http.ResponseWriter, r *http.Request, _ store.User) {
	id, ok := contactID(w, r)
	if !ok {
		return
	}
	c, posts, err := s.store.ContactThread(id)
	if err != nil {
		s.contactErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"thread": c, "posts": posts, "canEmail": s.mailEnabled(), "repliesReturn": s.inboundOn(), "github": s.ghRepo()})
}

// POST /api/admin/contact/{id}/notes: a note for the other admins.
func (s *Server) adminContactNote(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := contactID(w, r)
	if !ok {
		return
	}
	body, ok := contactBody(w, r, "note")
	if !ok {
		return
	}
	p, err := s.store.AddContactNote(id, u.ID, body)
	if err != nil {
		s.contactErr(w, err)
		return
	}
	writeJSON(w, p)
}

// POST /api/admin/contact/{id}/reply: email the sender, and keep the reply.
func (s *Server) adminContactReply(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := contactID(w, r)
	if !ok {
		return
	}
	if !s.mailEnabled() {
		writeErr(w, http.StatusServiceUnavailable, "email isn't configured on this server, so replies can't be sent")
		return
	}
	body, ok := contactBody(w, r, "reply")
	if !ok {
		return
	}
	to, original, err := s.store.ContactRecipientFor(id)
	if err != nil {
		s.contactErr(w, err)
		return
	}

	site := s.site.Name
	if site == "" {
		site = "Ridgeline"
	}
	signer := u.DisplayName
	if signer == "" {
		signer = "The " + site + " team"
	}
	quoted := "> " + strings.ReplaceAll(original, "\n", "\n> ")
	text := fmt.Sprintf("%s\n\n— %s, %s\n\n---\nYou wrote:\n%s\n", body, signer, site, quoted)
	htmlBody := fmt.Sprintf(`<p style="white-space:pre-wrap">%s</p><p>— %s, %s</p><hr><p style="color:#666">You wrote:</p><blockquote style="color:#666;white-space:pre-wrap">%s</blockquote>`,
		html.EscapeString(body), html.EscapeString(signer), html.EscapeString(site), html.EscapeString(original))
	subject := "Re: your message to " + site
	// Their answer comes back into this conversation when inbound email is on;
	// otherwise it goes to the team mailbox, not the unattended From address.
	replyTo := s.contactTo
	if s.inboundOn() {
		tok, err := s.store.ContactReplyToken(id)
		if err != nil {
			s.fail(w, err)
			return
		}
		replyTo = "c-" + tok + "@" + s.inboundDomain
	}
	if replyTo == "" {
		s.mail.SendAsync("contact-reply", to.Email, subject, text, htmlBody)
	} else {
		s.mail.SendAsyncReplyTo("contact-reply", to.Email, replyTo, subject, text, htmlBody)
	}

	p, err := s.store.RecordContactReply(id, u.ID, body)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("contact reply sent", "id", id, "to", to.Email, "admin", u.ID)
	writeJSON(w, p)
}

// POST /api/admin/contact/{id}/status {"waiting": bool}
func (s *Server) adminContactStatus(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := contactID(w, r)
	if !ok {
		return
	}
	var req struct {
		Waiting bool `json:"waiting"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	if err := s.store.SetContactWaiting(id, req.Waiting); err != nil {
		s.contactErr(w, err)
		return
	}
	s.log.Info("contact status changed", "id", id, "waiting", req.Waiting, "admin", u.ID)
	writeJSON(w, map[string]bool{"ok": true})
}

// POST /api/admin/contact/{id}/close {"closed": bool}: close or reopen.
func (s *Server) adminContactClose(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := contactID(w, r)
	if !ok {
		return
	}
	var req struct {
		Closed bool `json:"closed"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	p, err := s.store.SetContactClosed(id, u.ID, req.Closed)
	if errors.Is(err, store.ErrContactUnchanged) {
		writeErr(w, http.StatusConflict, map[bool]string{true: "already closed", false: "already open"}[req.Closed])
		return
	}
	if err != nil {
		s.contactErr(w, err)
		return
	}
	s.log.Info("contact conversation closed", "id", id, "closed", req.Closed, "admin", u.ID)
	writeJSON(w, map[string]any{"post": p})
}

// DELETE /api/admin/contact/{id}
func (s *Server) adminContactDelete(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := contactID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteContact(id); err != nil {
		s.contactErr(w, err)
		return
	}
	s.log.Info("contact conversation deleted", "id", id, "admin", u.ID)
	writeJSON(w, map[string]bool{"ok": true})
}
