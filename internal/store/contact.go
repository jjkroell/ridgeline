package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Contact us conversations (schema in store.go, API in api/contact_inbox.go).
// A message from the contact form opens a conversation that only admins see,
// in the admin console. Admins add notes among themselves, then one answers by
// email; the reply is kept in the conversation, and the sender's emailed
// answer comes back into it (api/contact_inbound.go).

// ErrContactNotFound: no such conversation.
var ErrContactNotFound = errors.New("contact conversation not found")

// ErrContactDuplicate: this emailed reply (same Message-ID) was already filed.
var ErrContactDuplicate = errors.New("already filed")

// ErrContactFull: the conversation already holds MaxContactInbound emailed replies.
var ErrContactFull = errors.New("too many emailed replies on this conversation")

// MaxContactInbound caps the emailed replies kept on one conversation, so a
// reply address that leaks into a mailing list or a loop can't fill the database.
const MaxContactInbound = 50

// ContactThread is one conversation. The sender's email address is never
// included: admins answer through the console, not from their own mailbox.
type ContactThread struct {
	ID            int64  `json:"id"`
	UserID        int64  `json:"userId,omitempty"`
	UserName      string `json:"userName,omitempty"` // their account's display name, if a member
	Name          string `json:"name"`
	Subject       string `json:"subject"`
	CreatedAt     string `json:"createdAt"`
	LastAt        string `json:"lastAt"`
	RepliedAt     string `json:"repliedAt,omitempty"`
	Replies       int    `json:"replies"`
	LastInboundAt string `json:"lastInboundAt,omitempty"`
	Waiting       bool   `json:"waiting"`
	Posts         int    `json:"posts"`
	// Kind is "contact" (the Contact us form), "suggestion" (Suggest a
	// change: Subject is its title) or "edit" (Suggest an edit on a page: a
	// pull request). The rest is for suggestions and edits only.
	Kind     string `json:"kind"`
	Page     string `json:"page,omitempty"`     // the page it's about, if they said
	Credit   bool   `json:"credit,omitempty"`   // they agreed to be named on GitHub
	GHIssue  int    `json:"ghIssue,omitempty"`  // the GitHub issue an admin sent it to
	GHURL    string `json:"ghUrl,omitempty"`    // …and its page
	GHState  string `json:"ghState,omitempty"`  // open or closed, as last checked
	GHReason string `json:"ghReason,omitempty"` // why it closed: completed, not_planned…
	// Edits: the paragraph's markup before, and as suggested (textedit).
	EditOld string `json:"editOld,omitempty"`
	EditNew string `json:"editNew,omitempty"`
	// ClosedAt is when an admin closed it ("" = open). Closed conversations
	// are listed last and never count as waiting; an email back from the
	// sender reopens it.
	ClosedAt string `json:"closedAt,omitempty"`
}

// ContactPost is one entry in a conversation.
type ContactPost struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"` // message, note, reply, inbound, github, closed, reopened
	UserID    int64  `json:"userId,omitempty"`
	Author    string `json:"author,omitempty"` // the admin, for notes and replies
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

// ContactRecipient is what's needed to email the sender.
type ContactRecipient struct {
	ID    int64
	Name  string
	Email string
}

func contactNow() string { return time.Now().UTC().Format(time.RFC3339) }

const contactThreadCols = `t.id, t.user_id, COALESCE(u.display_name, ''), t.name, t.subject, t.created_at, t.last_at,
	COALESCE(t.replied_at, ''), t.replies, COALESCE(t.last_inbound_at, ''), t.waiting,
	(SELECT COUNT(*) FROM contact_posts p WHERE p.thread_id = t.id),
	t.kind, t.page, t.credit, t.gh_issue, t.gh_url, t.gh_state, t.gh_reason, t.edit_old, t.edit_new, t.closed_at`

const contactThreadFrom = ` FROM contact_threads t LEFT JOIN users u ON u.id = t.user_id AND t.user_id != 0`

func scanContactThread(sc interface{ Scan(...any) error }) (ContactThread, error) {
	var c ContactThread
	var waiting, credit int
	err := sc.Scan(&c.ID, &c.UserID, &c.UserName, &c.Name, &c.Subject, &c.CreatedAt, &c.LastAt,
		&c.RepliedAt, &c.Replies, &c.LastInboundAt, &waiting, &c.Posts,
		&c.Kind, &c.Page, &credit, &c.GHIssue, &c.GHURL, &c.GHState, &c.GHReason, &c.EditOld, &c.EditNew, &c.ClosedAt)
	c.Waiting = waiting != 0
	c.Credit = credit != 0
	return c, err
}

// CreateContact files a contact-form message as a new conversation.
func (s *Store) CreateContact(userID int64, name, email, subject, body string) (int64, error) {
	now := contactNow()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO contact_threads (user_id, name, email, subject, created_at, last_at) VALUES (?,?,?,?,?,?)`,
		userID, name, email, subject, now, now)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(`INSERT INTO contact_posts (thread_id, kind, user_id, body, created_at) VALUES (?, 'message', ?, ?, ?)`,
		id, userID, body, now); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// ContactThreads lists every conversation: open ones before closed, the ones
// waiting on us first, then newest activity first. A few hundred rows at
// most, so it's read whole.
func (s *Store) ContactThreads() ([]ContactThread, error) {
	rows, err := s.db.Query(`SELECT ` + contactThreadCols + contactThreadFrom + ` ORDER BY t.closed_at != '', t.waiting DESC, t.last_at DESC, t.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ContactThread{}
	for rows.Next() {
		c, err := scanContactThread(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ContactThread returns one conversation and everything in it, oldest first.
func (s *Store) ContactThread(id int64) (ContactThread, []ContactPost, error) {
	c, err := scanContactThread(s.db.QueryRow(`SELECT `+contactThreadCols+contactThreadFrom+` WHERE t.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil, ErrContactNotFound
	}
	if err != nil {
		return c, nil, err
	}
	rows, err := s.db.Query(`SELECT p.id, p.kind, p.user_id, COALESCE(u.display_name, ''), p.body, p.created_at
		FROM contact_posts p LEFT JOIN users u ON u.id = p.user_id AND p.user_id != 0
		WHERE p.thread_id = ? ORDER BY p.id`, id)
	if err != nil {
		return c, nil, err
	}
	defer rows.Close()
	posts := []ContactPost{}
	for rows.Next() {
		var p ContactPost
		if err := rows.Scan(&p.ID, &p.Kind, &p.UserID, &p.Author, &p.Body, &p.CreatedAt); err != nil {
			return c, nil, err
		}
		posts = append(posts, p)
	}
	return c, posts, rows.Err()
}

// ContactRecipientFor returns who to email for a conversation, and their
// original message (quoted under a reply).
func (s *Store) ContactRecipientFor(id int64) (ContactRecipient, string, error) {
	r := ContactRecipient{ID: id}
	err := s.db.QueryRow(`SELECT name, email FROM contact_threads WHERE id = ?`, id).Scan(&r.Name, &r.Email)
	if errors.Is(err, sql.ErrNoRows) {
		return r, "", ErrContactNotFound
	}
	if err != nil {
		return r, "", err
	}
	var original string
	err = s.db.QueryRow(`SELECT body FROM contact_posts WHERE thread_id = ? AND kind = 'message' ORDER BY id LIMIT 1`, id).Scan(&original)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return r, "", err
	}
	return r, original, nil
}

// addContactPost appends to a conversation and applies change to its row.
func (s *Store) addContactPost(id int64, kind string, userID int64, body, change string, args ...any) (ContactPost, error) {
	return s.addContactPostWhere(id, kind, userID, body, change, "", args...)
}

// addContactPostWhere is addContactPost, only if the row also matches where
// (otherwise ErrContactNotFound).
func (s *Store) addContactPostWhere(id int64, kind string, userID int64, body, change, where string, args ...any) (ContactPost, error) {
	now := contactNow()
	tx, err := s.db.Begin()
	if err != nil {
		return ContactPost{}, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE contact_threads SET last_at = ?`+change+` WHERE id = ?`+where, append(append([]any{now}, args...), id)...)
	if err != nil {
		return ContactPost{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ContactPost{}, ErrContactNotFound
	}
	res, err = tx.Exec(`INSERT INTO contact_posts (thread_id, kind, user_id, body, created_at) VALUES (?,?,?,?,?)`, id, kind, userID, body, now)
	if err != nil {
		return ContactPost{}, err
	}
	pid, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		return ContactPost{}, err
	}
	p := ContactPost{ID: pid, Kind: kind, UserID: userID, Body: body, CreatedAt: now}
	if userID != 0 {
		_ = s.db.QueryRow(`SELECT display_name FROM users WHERE id = ?`, userID).Scan(&p.Author)
	}
	return p, nil
}

// AddContactNote adds an admin's note: seen by admins only, never emailed.
func (s *Store) AddContactNote(id, adminID int64, body string) (ContactPost, error) {
	return s.addContactPost(id, "note", adminID, body, "")
}

// RecordContactReply keeps the reply an admin emailed, and marks the
// conversation answered.
func (s *Store) RecordContactReply(id, adminID int64, body string) (ContactPost, error) {
	now := contactNow()
	return s.addContactPost(id, "reply", adminID, body, `, replied_at = ?, replies = replies + 1, waiting = 0`, now)
}

// SetContactWaiting marks a conversation as needing an answer, or not (an
// admin handled it another way, or it's spam they'd rather keep).
// Marking a closed one waiting reopens it.
func (s *Store) SetContactWaiting(id int64, waiting bool) error {
	res, err := s.db.Exec(`UPDATE contact_threads SET waiting = ?, closed_at = CASE WHEN ? THEN '' ELSE closed_at END WHERE id = ?`, waiting, waiting, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrContactNotFound
	}
	return nil
}

// ErrContactUnchanged: closing a closed conversation, or reopening an open one.
var ErrContactUnchanged = errors.New("contact: already in that state")

// SetContactClosed closes a conversation (no longer waiting on us, listed
// last) or reopens it, and logs who did it in the conversation.
func (s *Store) SetContactClosed(id, adminID int64, closed bool) (ContactPost, error) {
	var p ContactPost
	var err error
	if closed {
		p, err = s.addContactPostWhere(id, "closed", adminID, "Closed the conversation", `, closed_at = ?, waiting = 0`, ` AND closed_at = ''`, contactNow())
	} else {
		p, err = s.addContactPostWhere(id, "reopened", adminID, "Reopened the conversation", `, closed_at = ''`, ` AND closed_at != ''`)
	}
	if errors.Is(err, ErrContactNotFound) {
		var n int
		if s.db.QueryRow(`SELECT COUNT(*) FROM contact_threads WHERE id = ?`, id).Scan(&n); n > 0 {
			return p, ErrContactUnchanged
		}
	}
	return p, err
}

// DeleteContact removes a conversation and everything in it.
func (s *Store) DeleteContact(id int64) error {
	res, err := s.db.Exec(`DELETE FROM contact_threads WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrContactNotFound
	}
	return nil
}

// ContactsWaiting counts conversations that need an answer from us.
func (s *Store) ContactsWaiting() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM contact_threads WHERE waiting = 1`).Scan(&n)
	return n, err
}

// ContactReplyToken returns the conversation's reply-address code, making one
// the first time: 16 lowercase base32 characters (80 random bits).
func (s *Store) ContactReplyToken(id int64) (string, error) {
	var tok sql.NullString
	err := s.db.QueryRow(`SELECT reply_token FROM contact_threads WHERE id = ?`, id).Scan(&tok)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrContactNotFound
	}
	if err != nil {
		return "", err
	}
	if tok.Valid && tok.String != "" {
		return tok.String, nil
	}
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	fresh := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
	if _, err := s.db.Exec(`UPDATE contact_threads SET reply_token = ? WHERE id = ? AND reply_token IS NULL`, fresh, id); err != nil {
		return "", err
	}
	// Another request may have set one first; whichever is stored wins.
	err = s.db.QueryRow(`SELECT reply_token FROM contact_threads WHERE id = ?`, id).Scan(&tok)
	return tok.String, err
}

// ContactByToken finds the conversation a reply address belongs to.
func (s *Store) ContactByToken(token string) (ContactRecipient, error) {
	var r ContactRecipient
	err := s.db.QueryRow(`SELECT id, name, email FROM contact_threads WHERE reply_token = ?`, strings.ToLower(token)).
		Scan(&r.ID, &r.Name, &r.Email)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrContactNotFound
	}
	return r, err
}

// RecordContactInbound files the sender's emailed reply and marks the
// conversation as waiting on us again (reopening it if it was closed). messageID (may be empty) stops a
// webhook retry from filing the same email twice.
func (s *Store) RecordContactInbound(id int64, messageID, body string) (ContactPost, error) {
	now := contactNow()
	tx, err := s.db.Begin()
	if err != nil {
		return ContactPost{}, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM contact_posts WHERE thread_id = ? AND kind = 'inbound'`, id).Scan(&n); err != nil {
		return ContactPost{}, err
	}
	if n >= MaxContactInbound {
		return ContactPost{}, ErrContactFull
	}
	if messageID != "" {
		res, err := tx.Exec(`INSERT OR IGNORE INTO contact_inbound (message_id, thread_id, received_at) VALUES (?,?,?)`, messageID, id, now)
		if err != nil {
			return ContactPost{}, err
		}
		if k, _ := res.RowsAffected(); k == 0 {
			return ContactPost{}, ErrContactDuplicate
		}
	}
	// Waiting on us again, and open again if an admin had closed it.
	res, err := tx.Exec(`UPDATE contact_threads SET last_at = ?, last_inbound_at = ?, waiting = 1, closed_at = '' WHERE id = ?`, now, now, id)
	if err != nil {
		return ContactPost{}, err
	}
	if k, _ := res.RowsAffected(); k == 0 {
		return ContactPost{}, ErrContactNotFound
	}
	res, err = tx.Exec(`INSERT INTO contact_posts (thread_id, kind, user_id, body, created_at) VALUES (?, 'inbound', 0, ?, ?)`, id, body, now)
	if err != nil {
		return ContactPost{}, err
	}
	pid, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		return ContactPost{}, err
	}
	return ContactPost{ID: pid, Kind: "inbound", Body: body, CreatedAt: now}, nil
}

// --- Suggestions (Contact us → Suggest a change) ---

// CreateSuggestion files a member's suggestion as a new conversation: the
// title is its subject, the description its first message.
func (s *Store) CreateSuggestion(userID int64, name, email, title, page, body string, credit bool) (int64, error) {
	now := contactNow()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO contact_threads (user_id, name, email, subject, created_at, last_at, kind, page, credit)
		VALUES (?,?,?,?,?,?,'suggestion',?,?)`, userID, name, email, title, now, now, page, credit)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(`INSERT INTO contact_posts (thread_id, kind, user_id, body, created_at) VALUES (?, 'message', ?, ?, ?)`,
		id, userID, body, now); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// CreateEdit files a member's suggested text edit: subject names the page
// and section, why is its first message (may be empty), old and new the
// paragraph's markup.
func (s *Store) CreateEdit(userID int64, name, email, subject, page, why, oldMarkup, newMarkup string, credit bool) (int64, error) {
	now := contactNow()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO contact_threads (user_id, name, email, subject, created_at, last_at, kind, page, credit, edit_old, edit_new)
		VALUES (?,?,?,?,?,?,'edit',?,?,?,?)`, userID, name, email, subject, now, now, page, credit, oldMarkup, newMarkup)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if why == "" {
		why = "(no reason given)"
	}
	if _, err := tx.Exec(`INSERT INTO contact_posts (thread_id, kind, user_id, body, created_at) VALUES (?, 'message', ?, ?, ?)`,
		id, userID, why, now); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// SuggestionsSince counts a member's suggestions and edits since a time (RFC 3339).
func (s *Store) SuggestionsSince(userID int64, since string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM contact_threads WHERE kind IN ('suggestion', 'edit') AND user_id = ? AND created_at >= ?`,
		userID, since).Scan(&n)
	return n, err
}

// SetSuggestionIssue records the GitHub issue (or, for an edit, pull
// request) a suggestion was sent to, with a line in the conversation saying
// who sent it. Refuses (ErrContactNotFound) if it isn't a suggestion or edit,
// or was already sent.
func (s *Store) SetSuggestionIssue(id, adminID int64, issue int, url string) (ContactPost, error) {
	return s.addContactPostWhere(id, "github", adminID, fmt.Sprintf("Sent to GitHub as #%d", issue),
		`, gh_issue = ?, gh_url = ?, gh_state = 'open', waiting = 0`, ` AND kind IN ('suggestion', 'edit') AND gh_issue = 0`, issue, url)
}

// SuggestionIssue is a suggestion whose GitHub issue is still open.
type SuggestionIssue struct {
	ID     int64
	Kind   string // suggestion (an issue) or edit (a pull request)
	Issue  int
	URL    string
	Title  string
	Name   string
	Email  string
	UserID int64
}

// OpenSuggestionIssues lists the suggestions whose GitHub issue was open when
// last checked.
func (s *Store) OpenSuggestionIssues() ([]SuggestionIssue, error) {
	rows, err := s.db.Query(`SELECT id, kind, gh_issue, gh_url, subject, name, email, user_id FROM contact_threads
		WHERE kind IN ('suggestion', 'edit') AND gh_issue > 0 AND gh_state = 'open' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SuggestionIssue
	for rows.Next() {
		var x SuggestionIssue
		if err := rows.Scan(&x.ID, &x.Kind, &x.Issue, &x.URL, &x.Title, &x.Name, &x.Email, &x.UserID); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// CloseSuggestionIssue records that its GitHub issue was closed, and why.
func (s *Store) CloseSuggestionIssue(id int64, reason, body string) (ContactPost, error) {
	return s.addContactPostWhere(id, "github", 0, body, `, gh_state = 'closed', gh_reason = ?`, ` AND gh_state = 'open'`, reason)
}
