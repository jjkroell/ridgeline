package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jjkroell/ridgeline/internal/store"
)

// Emailed replies to the contact inbox.
//
// "Reply via email" sets Reply-To: c-<code>@<inboundDomain>, a code unique to
// the conversation. The domain's MX points at Brevo, which parses whatever
// arrives and POSTs it as JSON to /api/contact/inbound/<secret>. Each email
// whose recipient carries a known code is filed in that conversation, which
// shows as waiting on us again.
//
// Trust: Brevo doesn't sign inbound webhooks, so the unguessable secret in the
// URL is the only proof a request came from it; compare it in constant time
// and answer anything else with a plain 404. Everything in the payload is
// written by whoever sent the email: it's stored and shown as plain text
// (never as HTML), and only reaches admins.

const (
	maxInboundRequest = 4 << 20 // whole webhook body; attachments aren't inlined
	minInboundSecret  = 32
	// Brevo's spam score (SpamAssassin-style); at or above this, don't file it.
	inboundSpamCutoff = 6.0
)

var inboundLocal = regexp.MustCompile(`^c-([a-z2-7]{16})$`)

// SetInbound turns on emailed replies to the contact inbox. Both empty = off.
func (s *Server) SetInbound(domain, secret string) error {
	domain = strings.ToLower(strings.TrimSpace(domain))
	secret = strings.TrimSpace(secret)
	if domain == "" && secret == "" {
		return nil
	}
	switch {
	case domain == "" || secret == "":
		return errors.New("email.inboundDomain and email.inboundSecret must both be set")
	case len(secret) < minInboundSecret:
		return fmt.Errorf("email.inboundSecret must be at least %d characters", minInboundSecret)
	case strings.ContainsAny(secret, "/?#% "):
		return errors.New("email.inboundSecret must be URL-safe (letters, digits, - or _)")
	}
	s.inboundDomain, s.inboundSecret = domain, secret
	return nil
}

func (s *Server) inboundOn() bool {
	return s.inboundDomain != "" && s.inboundSecret != "" && s.mailEnabled()
}

type inboundMailbox struct {
	Address string `json:"Address"`
	Name    string `json:"Name"`
}

// Brevo's docs show Recipients both as mailboxes and as plain strings; take either.
type inboundAddrs []inboundMailbox

func (a *inboundAddrs) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil // null or unexpected shape: no addresses
	}
	for _, r := range raw {
		var m inboundMailbox
		if json.Unmarshal(r, &m) == nil && m.Address != "" {
			*a = append(*a, m)
			continue
		}
		var str string
		if json.Unmarshal(r, &str) == nil && str != "" {
			*a = append(*a, inboundMailbox{Address: str})
		}
	}
	return nil
}

type inboundItem struct {
	MessageID                string         `json:"MessageId"`
	From                     inboundMailbox `json:"From"`
	To                       inboundAddrs   `json:"To"`
	Cc                       inboundAddrs   `json:"Cc"`
	Recipients               inboundAddrs   `json:"Recipients"`
	Subject                  string         `json:"Subject"`
	RawTextBody              *string        `json:"RawTextBody"`
	ExtractedMarkdownMessage string         `json:"ExtractedMarkdownMessage"`
	SpamScore                *float64       `json:"SpamScore"`
	Spam                     *struct {
		Score float64 `json:"Score"`
	} `json:"Spam"`
	Attachments []struct {
		Name string `json:"Name"`
	} `json:"Attachments"`
}

func (s *Server) inboundEmail(w http.ResponseWriter, r *http.Request) {
	if !s.inboundOn() || subtle.ConstantTimeCompare([]byte(r.PathValue("secret")), []byte(s.inboundSecret)) != 1 {
		http.NotFound(w, r)
		return
	}
	var payload struct {
		Items []inboundItem `json:"items"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxInboundRequest)).Decode(&payload); err != nil {
		writeErr(w, http.StatusBadRequest, "unreadable payload")
		return
	}
	filed := 0
	for _, it := range payload.Items {
		if s.fileInbound(it) {
			filed++
		}
	}
	// 200 even for mail we dropped: retrying wouldn't change the answer.
	writeJSON(w, map[string]int{"filed": filed})
}

// fileInbound files one email, reporting whether it was kept.
func (s *Server) fileInbound(it inboundItem) bool {
	from := strings.TrimSpace(it.From.Address)
	tok := s.inboundToken(it)
	if tok == "" {
		s.log.Info("inbound email: no reply code in its recipients, dropped", "from", from)
		return false
	}
	c, err := s.store.ContactByToken(tok)
	if err != nil {
		s.log.Info("inbound email: unknown reply code, dropped", "from", from)
		return false
	}
	score := 0.0
	if it.SpamScore != nil {
		score = *it.SpamScore
	} else if it.Spam != nil {
		score = it.Spam.Score
	}
	if score >= inboundSpamCutoff {
		s.log.Warn("inbound email: spam score too high, dropped", "id", c.ID, "from", from, "score", score)
		return false
	}

	body := strings.TrimSpace(it.ExtractedMarkdownMessage)
	if body == "" && it.RawTextBody != nil {
		body = stripQuoted(*it.RawTextBody)
	}
	body = strings.ToValidUTF8(strings.ReplaceAll(body, "\x00", ""), "")
	if body == "" {
		body = "(empty reply)"
	}
	if r := []rune(body); len(r) > maxContactPost-200 {
		body = string(r[:maxContactPost-200]) + "\n\n(cut off: the email was longer than a message allows)"
	}
	var notes []string
	if !strings.EqualFold(from, c.Email) {
		notes = append(notes, fmt.Sprintf("sent from %s, not the address they gave", from))
	}
	if n := len(it.Attachments); n > 0 {
		notes = append(notes, fmt.Sprintf("%d attachment%s not kept", n, map[bool]string{true: "", false: "s"}[n == 1]))
	}
	if len(notes) > 0 {
		body += "\n\n(" + strings.Join(notes, "; ") + ")"
	}

	msgID := strings.TrimSpace(it.MessageID)
	if utf8.RuneCountInString(msgID) > 500 {
		msgID = string([]rune(msgID)[:500])
	}
	p, err := s.store.RecordContactInbound(c.ID, msgID, body)
	switch {
	case errors.Is(err, store.ErrContactDuplicate):
		s.log.Info("inbound email: already filed", "id", c.ID, "messageId", msgID)
		return false
	case errors.Is(err, store.ErrContactFull):
		s.log.Warn("inbound email: conversation has too many emailed replies, dropped", "id", c.ID, "from", from)
		return false
	case err != nil:
		s.log.Error("inbound email: filing failed", "id", c.ID, "err", err)
		return false
	}
	s.log.Info("inbound email filed", "id", c.ID, "post", p.ID, "from", from)

	if s.contactTo != "" {
		who := c.Name
		if who == "" {
			who = "Someone (no name given)"
		}
		link := s.contactLink(c.ID)
		subject := fmt.Sprintf("[Ridgeline] %s replied to our contact message", who)
		text := fmt.Sprintf("%s replied by email:\n\n%s\n\nIt's in the admin console:\n%s\n", who, body, link)
		htmlBody := fmt.Sprintf(`<p><b>%s</b> replied by email:</p><blockquote style="white-space:pre-wrap">%s</blockquote><p><a href="%s">Open it in the admin console</a>.</p>`,
			html.EscapeString(who), html.EscapeString(body), html.EscapeString(link))
		s.mail.SendAsync("contact-inbound", s.contactTo, subject, text, htmlBody)
	}
	return true
}

// inboundToken finds c-<code>@<our inbound domain> among the recipients.
func (s *Server) inboundToken(it inboundItem) string {
	for _, list := range []inboundAddrs{it.Recipients, it.To, it.Cc} {
		for _, m := range list {
			local, dom, ok := strings.Cut(strings.ToLower(strings.TrimSpace(m.Address)), "@")
			if !ok || dom != s.inboundDomain {
				continue
			}
			if sm := inboundLocal.FindStringSubmatch(local); sm != nil {
				return sm[1]
			}
		}
	}
	return ""
}

var quoteHeader = regexp.MustCompile(`(?i)^(on .+ wrote:|-+ ?original message ?-+|from: .+)$`)

// stripQuoted keeps the new part of a plain-text reply: everything above the
// first "On … wrote:" / "-----Original Message-----" line or quoted block.
// Only used when Brevo's own extraction comes back empty.
func stripQuoted(text string) string {
	var keep []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, ">") || quoteHeader.MatchString(t) {
			break
		}
		keep = append(keep, line)
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}
