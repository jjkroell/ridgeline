package api

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/mail"
	"strings"
)

// Contact form: a way for operators to reach the network's maintainer from the
// public pages, without publishing an address for scrapers to harvest.
//
// It sends to one fixed, configured recipient and nowhere else. The submitter
// chooses the message, never the destination — an open relay is the failure
// mode this endpoint has to avoid, and the only defence that actually works is
// not letting the request name a recipient at all.
//
// Off unless contactTo is configured, so an instance that has not opted in
// answers 503 rather than silently swallowing messages.

// contactMaxMessage bounds the body. Long enough for a detailed report of a
// node misbehaving, short enough that the endpoint cannot be used to push bulk
// content through the relay.
const contactMaxMessage = 4000

// SetContactTo names the mailbox the contact form delivers to. Empty (the
// default) disables the endpoint.
func (s *Server) SetContactTo(addr string) { s.contactTo = strings.TrimSpace(addr) }

type contactReq struct {
	Name    string `json:"name"`
	Email   string `json:"email"`
	Message string `json:"message"`
	// Website is a honeypot. It is hidden from people by CSS and left empty by
	// every real submission; a bot that fills every field it finds trips it.
	// Deliberately named something a scraper would want to autofill.
	Website string `json:"website"`
}

func (s *Server) contact(w http.ResponseWriter, r *http.Request) {
	// With the forum on, messages go to the admins' contact inbox (see
	// contactToInbox) and don't need a mailbox; without it, they need both.
	if s.community == nil && (s.contactTo == "" || !s.mailEnabled()) {
		writeJSONStatus(w, http.StatusServiceUnavailable,
			map[string]string{"error": "the contact form is not configured on this instance"})
		return
	}

	var req contactReq
	// 16 KB: comfortably above the field caps below, and a bound on what an
	// unauthenticated caller can make the decoder allocate.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "malformed request"})
		return
	}

	// Honeypot: answer exactly as a success would, and send nothing. Telling a
	// bot it was caught only teaches whoever wrote it to stop filling the field.
	if strings.TrimSpace(req.Website) != "" {
		writeJSON(w, map[string]bool{"ok": true})
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	req.Email = strings.TrimSpace(req.Email)
	req.Message = strings.TrimSpace(req.Message)

	if req.Message == "" || len([]rune(req.Message)) > contactMaxMessage {
		writeJSONStatus(w, http.StatusBadRequest,
			map[string]string{"error": fmt.Sprintf("message is required, and at most %d characters", contactMaxMessage)})
		return
	}
	// A reply address is required: a report nobody can answer is worth little,
	// and the alternative is a mailbox of anonymous notes with no way to ask a
	// follow-up question.
	addr, err := mail.ParseAddress(req.Email)
	if err != nil {
		writeJSONStatus(w, http.StatusBadRequest,
			map[string]string{"error": "a valid email address is required so we can reply"})
		return
	}
	if len([]rune(req.Name)) > 100 {
		req.Name = string([]rune(req.Name)[:100])
	}

	// Same limiters as registration and password reset: per-IP, then per
	// submitting address. Checked before any work runs.
	if !s.emailRateOK(r, req.Email) {
		writeJSONStatus(w, http.StatusTooManyRequests,
			map[string]string{"error": "too many messages from here — please try again later"})
		return
	}

	if s.community != nil {
		// A signed-in member's message is linked to their account. Only with
		// the session's CSRF token: the cookie alone would let another site
		// post a message under someone's name.
		var userID int64
		if u, sess, ok := s.currentUser(r); ok && csrfOK(r, sess) {
			userID = u.ID
			if req.Name == "" {
				req.Name = u.DisplayName
			}
		}
		s.contactToInbox(w, userID, req.Name, addr.Address, req.Message)
		return
	}

	from := req.Email
	if req.Name != "" {
		from = req.Name + " <" + req.Email + ">"
	}
	subject := fmt.Sprintf("[Ridgeline] Message from %s", from)

	// Reply-To is the visitor, so the operator's Reply goes to them rather than
	// to the unattended From address. Only this message overrides the configured
	// Reply-To; verification and notification mail keep it. The address is the
	// parsed one (no display-name tricks), and mail.Address encodes the name.
	// The body repeats it, for clients that ignore Reply-To.
	replyTo := (&mail.Address{Name: req.Name, Address: addr.Address}).String()
	text := fmt.Sprintf("From: %s\nReply to: %s\n\n%s\n", from, req.Email, req.Message)
	htmlBody := fmt.Sprintf(
		`<p>From: %s<br>Reply to: <a href="mailto:%s">%s</a></p><hr><p style="white-space:pre-wrap">%s</p>`,
		html.EscapeString(from),
		html.EscapeString(req.Email), html.EscapeString(req.Email),
		html.EscapeString(req.Message))

	s.mail.SendAsyncReplyTo("contact", s.contactTo, replyTo, subject, text, htmlBody)
	s.log.Info("contact form submitted", "from", req.Email)
	writeJSON(w, map[string]bool{"ok": true})
}
