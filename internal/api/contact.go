package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Contact form: a way for members to reach the network's maintainers from
// the public pages, without publishing an address for scrapers to harvest.
// Signed-in accounts only: the reply goes to the account's confirmed email.
//
// Each message is filed as a conversation in the admin console (see
// contact_inbox.go), and every admin gets a copy by email (contactCopyTo). The submitter chooses
// the message, never a destination: nothing here lets a request name a
// recipient, so the form can't be used as a relay.

// contactMaxMessage bounds the body. Long enough for a detailed report of a
// node misbehaving, short enough that the endpoint cannot be used to push bulk
// content through the relay.
const contactMaxMessage = 4000

// SetContactTo names a fallback mailbox: it gets the copy of a new message
// when no admin can (and on a dev server, instead of the admins), and is the
// Reply-To of our answers while inbound email is off.
func (s *Server) SetContactTo(addr string) { s.contactTo = strings.TrimSpace(addr) }

type contactReq struct {
	Name    string `json:"name"` // optional; defaults to their display name
	Message string `json:"message"`
	// Website is a honeypot. It is hidden from people by CSS and left empty by
	// every real submission; a bot that fills every field it finds trips it.
	// Deliberately named something a scraper would want to autofill.
	Website string `json:"website"`
}

func (s *Server) contact(w http.ResponseWriter, r *http.Request) {
	var req contactReq
	// 16 KB: comfortably above the field caps below, and a bound on what a
	// caller can make the decoder allocate.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "malformed request"})
		return
	}

	// Members only (Jesse, 2026-12-15): a message comes from a signed-in
	// account with a confirmed address, which is where the answer goes. With
	// the session's CSRF token, so another site can't post under their name.
	u, sess, ok := s.currentUser(r)
	if !ok {
		writeJSONStatus(w, http.StatusUnauthorized, map[string]string{"error": "you need an account to send a message — please sign in"})
		return
	}
	if !csrfOK(r, sess) {
		writeJSONStatus(w, http.StatusForbidden, map[string]string{"error": "invalid or missing CSRF token"})
		return
	}
	if !u.EmailVerified && !u.IsOwner {
		writeJSONStatus(w, http.StatusForbidden, map[string]string{"error": "confirm your email address first, so we can reply to it"})
		return
	}

	// Honeypot: answer exactly as a success would, and send nothing. Telling a
	// bot it was caught only teaches whoever wrote it to stop filling the field.
	if strings.TrimSpace(req.Website) != "" {
		writeJSON(w, map[string]bool{"ok": true})
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	req.Message = strings.TrimSpace(req.Message)
	if req.Message == "" || len([]rune(req.Message)) > contactMaxMessage {
		writeJSONStatus(w, http.StatusBadRequest,
			map[string]string{"error": fmt.Sprintf("message is required, and at most %d characters", contactMaxMessage)})
		return
	}
	if req.Name == "" {
		req.Name = u.DisplayName
	}
	if len([]rune(req.Name)) > 100 {
		req.Name = string([]rune(req.Name)[:100])
	}

	// Same limiters as registration and password reset: per-IP, then per
	// address. Checked before any work runs.
	if !s.emailRateOK(r, u.Email) {
		writeJSONStatus(w, http.StatusTooManyRequests,
			map[string]string{"error": "too many messages from here — please try again later"})
		return
	}
	s.contactToInbox(w, u.ID, req.Name, u.Email, req.Message)
}
