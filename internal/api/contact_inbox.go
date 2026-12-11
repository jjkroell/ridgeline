package api

import (
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"

	"github.com/jjkroell/ridgeline/internal/community"
	"github.com/jjkroell/ridgeline/internal/store"
)

// Contact inbox: with the forum on, a contact-form message opens a thread in
// the admins-only "inbox" category instead of being emailed. Admins discuss it
// there as a group, then one of them answers with "Reply to sender": that
// emails the visitor and is kept in the thread as a marked post, so everyone
// sees exactly what was sent and that it was answered.
//
// The visitor never gets an account and never sees the thread. Their replies
// to our email come back into the thread when inbound email is set up (see
// contact_inbound.go); otherwise they go to the contact mailbox.

// contactToInbox files the message and tells the contact mailbox it arrived.
func (s *Server) contactToInbox(w http.ResponseWriter, userID int64, name, email, message string) {
	who := name
	if who == "" {
		who = email
	}
	first, _, _ := strings.Cut(message, "\n")
	if r := []rune(strings.TrimSpace(first)); len(r) > 70 {
		first = string(r[:70]) + "…"
	}
	th, err := s.community.CreateContactThread(userID, name, email, who+": "+strings.TrimSpace(first), message)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("contact form filed to inbox", "thread", th.ID, "from", email, "user", userID)

	// A heads-up, so a message isn't missed by admins who aren't watching the
	// forum. Replying to it by email would skip the group, so it says where to answer.
	if s.contactTo != "" && s.mailEnabled() {
		link := strings.TrimRight(s.mail.BaseURL(), "/") + "/forum/t/" + strconv.FormatInt(th.ID, 10)
		if userID != 0 {
			who += " (signed-in member)"
		}
		subject := fmt.Sprintf("[Ridgeline] New contact message from %s", who)
		text := fmt.Sprintf("%s <%s> wrote:\n\n%s\n\nDiscuss and reply in the contact inbox (admins only):\n%s\n", name, email, message, link)
		htmlBody := fmt.Sprintf(`<p><b>%s</b> &lt;%s&gt; wrote:</p><blockquote style="white-space:pre-wrap">%s</blockquote>`+
			`<p><a href="%s">Discuss and reply in the contact inbox</a> (admins only). Replies sent from there are copied into the thread.</p>`,
			html.EscapeString(name), html.EscapeString(email), html.EscapeString(message), html.EscapeString(link))
		s.mail.SendAsync("contact", s.contactTo, subject, text, htmlBody)
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// forumReplySender emails an admin's answer to the person who used the contact
// form, and records it in the thread.
func (s *Server) forumReplySender(w http.ResponseWriter, r *http.Request, u store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if !s.mailEnabled() {
		writeErr(w, http.StatusServiceUnavailable, "email isn't configured on this server, so replies can't be sent")
		return
	}
	contact, err := s.community.Contact(id)
	if err != nil {
		s.communityErr(w, err)
		return
	}
	var req struct {
		Body string `json:"body"`
	}
	if !decode(w, r, &req) {
		return
	}
	body, ok := cleanText(w, "reply", req.Body, 1, maxPostBody)
	if !ok || !s.allow(w, s.postLimiter, u) {
		return
	}
	posts, err := s.community.Posts(id, true)
	if err != nil {
		s.fail(w, err)
		return
	}
	original := ""
	if len(posts) > 0 && posts[0].Kind == "contact" {
		original = posts[0].Body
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
	htmlBody := fmt.Sprintf(`%s<p>— %s, %s</p><hr><p style="color:#666">You wrote:</p><blockquote style="color:#666;white-space:pre-wrap">%s</blockquote>`,
		community.Render(body), html.EscapeString(signer), html.EscapeString(site), html.EscapeString(original))
	subject := "Re: your message to " + site
	// Their reply comes back into this thread when inbound email is on;
	// otherwise it goes to the team mailbox, not the unattended From address.
	replyTo := s.contactTo
	if s.inboundOn() {
		tok, err := s.community.ContactReplyToken(id)
		if err != nil {
			s.fail(w, err)
			return
		}
		replyTo = "c-" + tok + "@" + s.inboundDomain
	}
	if replyTo == "" {
		s.mail.SendAsync("contact-reply", contact.Email, subject, text, htmlBody)
	} else {
		s.mail.SendAsyncReplyTo("contact-reply", contact.Email, replyTo, subject, text, htmlBody)
	}

	p, err := s.community.RecordContactReply(id, u.ID, body)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("contact reply sent", "thread", id, "to", contact.Email, "admin", u.ID)
	writeJSON(w, postView{Post: p, HTML: community.Render(p.Body), Author: s.authorsFor(u.ID)[u.ID], CanHide: true})
}
