package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
)

// Contact form: a way for operators to reach the network's maintainers from
// the public pages, without publishing an address for scrapers to harvest.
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
	Name    string `json:"name"`
	Email   string `json:"email"`
	Message string `json:"message"`
	// Website is a honeypot. It is hidden from people by CSS and left empty by
	// every real submission; a bot that fills every field it finds trips it.
	// Deliberately named something a scraper would want to autofill.
	Website string `json:"website"`
}

func (s *Server) contact(w http.ResponseWriter, r *http.Request) {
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

	// A signed-in member's message is linked to their account. Only with the
	// session's CSRF token: the cookie alone would let another site post a
	// message under someone's name.
	var userID int64
	if u, sess, ok := s.currentUser(r); ok && csrfOK(r, sess) {
		userID = u.ID
		if req.Name == "" {
			req.Name = u.DisplayName
		}
	}
	s.contactToInbox(w, userID, req.Name, addr.Address, req.Message)
}
