// Package community holds Ridgeline's wiki and discussion forum.
//
// It lives in its OWN SQLite file, never the main ridgeline.db. The main store
// runs on a single connection (see store.Open), so one slow observations query
// stalls everything queued behind it. Wiki and forum reads must never wait on
// that, and their writes must never add to it. The only link back to the main
// database is the user id, resolved to a display name by the API layer.
package community

import (
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS wiki_pages (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	slug        TEXT NOT NULL UNIQUE,
	title       TEXT NOT NULL,
	body        TEXT NOT NULL,
	rev         INTEGER NOT NULL DEFAULT 1,   -- current revision number
	locked      INTEGER NOT NULL DEFAULT 0,   -- only admins may edit
	admin_only  INTEGER NOT NULL DEFAULT 0,   -- only admins may see it at all
	deleted     INTEGER NOT NULL DEFAULT 0,   -- admin removed; history kept
	created_by  INTEGER NOT NULL,
	created_at  TEXT NOT NULL,
	updated_by  INTEGER NOT NULL,
	updated_at  TEXT NOT NULL
);

-- Every saved version, including the first. A revert is a new revision whose
-- content is copied from an old one, so history only ever grows.
CREATE TABLE IF NOT EXISTS wiki_revisions (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	page_id     INTEGER NOT NULL REFERENCES wiki_pages(id),
	rev         INTEGER NOT NULL,
	title       TEXT NOT NULL,
	body        TEXT NOT NULL,
	user_id     INTEGER NOT NULL,
	summary     TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL,
	UNIQUE (page_id, rev)
);

CREATE TABLE IF NOT EXISTS forum_categories (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	slug        TEXT NOT NULL UNIQUE,
	name        TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	sort        INTEGER NOT NULL DEFAULT 0,
	admin_only  INTEGER NOT NULL DEFAULT 0,  -- only admins start threads
	listed      INTEGER NOT NULL DEFAULT 1,  -- 0 = not on the forum index (node discussions)
	private     INTEGER NOT NULL DEFAULT 0   -- only admins see it at all (contact inbox)
);

CREATE TABLE IF NOT EXISTS forum_threads (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	category_id    INTEGER NOT NULL REFERENCES forum_categories(id),
	node_pubkey    TEXT UNIQUE,              -- set for a node's discussion thread
	title          TEXT NOT NULL,
	user_id        INTEGER NOT NULL,
	created_at     TEXT NOT NULL,
	last_post_at   TEXT NOT NULL,
	last_post_user INTEGER NOT NULL,
	post_count     INTEGER NOT NULL DEFAULT 0, -- visible posts
	pinned         INTEGER NOT NULL DEFAULT 0,
	locked         INTEGER NOT NULL DEFAULT 0,
	hidden         INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_threads_cat ON forum_threads(category_id, pinned DESC, last_post_at DESC);
CREATE INDEX IF NOT EXISTS idx_threads_recent ON forum_threads(last_post_at DESC);

CREATE TABLE IF NOT EXISTS forum_posts (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	thread_id   INTEGER NOT NULL REFERENCES forum_threads(id),
	user_id     INTEGER NOT NULL,
	body        TEXT NOT NULL,
	created_at  TEXT NOT NULL,
	edited_at   TEXT,
	hidden      TEXT NOT NULL DEFAULT '',   -- '' visible, 'author' deleted by author, 'moderator' removed
	kind        TEXT NOT NULL DEFAULT ''    -- '' post, 'contact' visitor's message, 'reply' emailed to the visitor, 'inbound' their emailed reply
);
CREATE INDEX IF NOT EXISTS idx_posts_thread ON forum_posts(thread_id, id);

-- A contact-form message: the thread it opened in the inbox, and who to answer.
CREATE TABLE IF NOT EXISTS contact_messages (
	thread_id   INTEGER PRIMARY KEY REFERENCES forum_threads(id),
	name        TEXT NOT NULL,
	email       TEXT NOT NULL,
	created_at  TEXT NOT NULL,
	replied_at  TEXT,
	replies     INTEGER NOT NULL DEFAULT 0,
	user_id     INTEGER NOT NULL DEFAULT 0, -- the sender's account when signed in, else 0
	reply_token TEXT,                       -- local part of this thread's reply address (made at first reply)
	last_inbound_at TEXT,                   -- when the sender last emailed back
	waiting     INTEGER NOT NULL DEFAULT 0  -- 1: they emailed back since our last reply
);

-- Inbound emails already filed, by Message-ID, so a webhook retry can't post twice.
CREATE TABLE IF NOT EXISTS contact_inbound (
	message_id  TEXT PRIMARY KEY,
	thread_id   INTEGER NOT NULL,
	received_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS forum_reports (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	post_id     INTEGER NOT NULL REFERENCES forum_posts(id),
	user_id     INTEGER NOT NULL,
	reason      TEXT NOT NULL,
	created_at  TEXT NOT NULL,
	resolved_at TEXT,
	resolved_by INTEGER,
	UNIQUE (post_id, user_id)
);
`

// Seeded categories. "nodes" holds each node's discussion thread and is not
// listed on the forum index; it is reached from the node page.
var seedCategories = []struct {
	slug, name, desc string
	adminOnly        bool
	listed           bool
	private          bool
}{
	{"announcements", "Announcements", "News from the people running the mesh.", true, true, false},
	{"repeaters", "Repeaters & sites", "Installs, coverage, site access and maintenance.", false, true, false},
	{"hardware", "Hardware & firmware", "Radios, antennas, power, builds and firmware versions.", false, true, false},
	{"planning", "Network planning", "Frequencies, bridges, naming and where the mesh should grow.", false, true, false},
	{"help", "Help", "Getting started and troubleshooting. No question too small.", false, true, false},
	{"nodes", "Node discussions", "One thread per node, opened from the node's page.", false, false, false},
	// Contact-form messages. Admins only: discuss as a group, answer once.
	{"inbox", "Contact inbox", "Messages from the Contact us form. Only admins see this.", true, true, true},
}

// Errors the API maps to HTTP statuses.
var (
	ErrNotFound  = errors.New("community: not found")
	ErrForbidden = errors.New("community: not allowed")
	ErrConflict  = errors.New("community: page changed since you started editing")
	ErrLocked    = errors.New("community: locked")
)

// Store is the community database.
type Store struct{ db *sql.DB }

// Open opens (creating if needed) the community database at path.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("community: open: %w", err)
	}
	// One connection, like the main store: pragmas are per-connection and it
	// serialises writes. The tables are small and indexed, so it never queues.
	db.SetMaxOpenConns(1)
	for _, p := range []string{"PRAGMA journal_mode=WAL", "PRAGMA busy_timeout=5000", "PRAGMA foreign_keys=ON"} {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, fmt.Errorf("community: %s: %w", p, err)
		}
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("community: schema: %w", err)
	}
	// Columns added after the first release (CREATE TABLE IF NOT EXISTS leaves
	// an existing table as it was).
	for _, m := range []struct{ table, col, def string }{
		{"forum_categories", "private", "INTEGER NOT NULL DEFAULT 0"},
		{"forum_posts", "kind", "TEXT NOT NULL DEFAULT ''"},
		{"contact_messages", "user_id", "INTEGER NOT NULL DEFAULT 0"},
		{"wiki_pages", "admin_only", "INTEGER NOT NULL DEFAULT 0"},
		{"contact_messages", "reply_token", "TEXT"},
		{"contact_messages", "last_inbound_at", "TEXT"},
		{"contact_messages", "waiting", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if err := addColumn(db, m.table, m.col, m.def); err != nil {
			db.Close()
			return nil, fmt.Errorf("community: migrate %s.%s: %w", m.table, m.col, err)
		}
	}
	// After the migrations: on an older database the column only exists now.
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_contact_token ON contact_messages(reply_token) WHERE reply_token IS NOT NULL`); err != nil {
		db.Close()
		return nil, fmt.Errorf("community: index reply tokens: %w", err)
	}
	for i, c := range seedCategories {
		if _, err := db.Exec(`INSERT OR IGNORE INTO forum_categories (slug, name, description, sort, admin_only, listed, private)
			VALUES (?,?,?,?,?,?,?)`, c.slug, c.name, c.desc, i, c.adminOnly, c.listed, c.private); err != nil {
			db.Close()
			return nil, fmt.Errorf("community: seed categories: %w", err)
		}
	}
	return &Store{db: db}, nil
}

func addColumn(db *sql.DB, table, col, def string) error {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		if n == col {
			return nil
		}
	}
	rows.Close()
	_, err = db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + def)
	return err
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func now() string { return time.Now().UTC().Format(time.RFC3339) }

// ---- Wiki ----

// Page is a wiki page's current version.
type Page struct {
	Slug      string `json:"slug"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Rev       int    `json:"rev"`
	Locked    bool   `json:"locked"`
	AdminOnly bool   `json:"adminOnly"` // hidden from everyone but admins
	CreatedBy int64  `json:"createdBy"`
	CreatedAt string `json:"createdAt"`
	UpdatedBy int64  `json:"updatedBy"`
	UpdatedAt string `json:"updatedAt"`
}

// PageSummary is a page in the index (no body).
type PageSummary struct {
	Slug      string `json:"slug"`
	Title     string `json:"title"`
	Rev       int    `json:"rev"`
	Locked    bool   `json:"locked"`
	AdminOnly bool   `json:"adminOnly"`
	UpdatedBy int64  `json:"updatedBy"`
	UpdatedAt string `json:"updatedAt"`
}

// Revision is one saved version of a page.
type Revision struct {
	Rev       int    `json:"rev"`
	Title     string `json:"title"`
	Body      string `json:"body,omitempty"`
	UserID    int64  `json:"userId"`
	Summary   string `json:"summary"`
	CreatedAt string `json:"createdAt"`
}

// Pages lists every live page the viewer may see, most recently changed first.
func (s *Store) Pages(isAdmin bool) ([]PageSummary, error) {
	rows, err := s.db.Query(`SELECT slug, title, rev, locked, admin_only, updated_by, updated_at
		FROM wiki_pages WHERE deleted = 0 AND (admin_only = 0 OR ?) ORDER BY updated_at DESC`, isAdmin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PageSummary{}
	for rows.Next() {
		var p PageSummary
		if err := rows.Scan(&p.Slug, &p.Title, &p.Rev, &p.Locked, &p.AdminOnly, &p.UpdatedBy, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Page returns a live page by slug. Callers check AdminOnly against the
// viewer (the API does, for every wiki route).
func (s *Store) Page(slug string) (Page, error) {
	var p Page
	err := s.db.QueryRow(`SELECT slug, title, body, rev, locked, admin_only, created_by, created_at, updated_by, updated_at
		FROM wiki_pages WHERE slug = ? AND deleted = 0`, slug).
		Scan(&p.Slug, &p.Title, &p.Body, &p.Rev, &p.Locked, &p.AdminOnly, &p.CreatedBy, &p.CreatedAt, &p.UpdatedBy, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Page{}, ErrNotFound
	}
	return p, err
}

// SavePage creates a page (baseRev 0) or saves a new revision of it. baseRev
// is the revision the editor started from: if someone saved in between, the
// save is refused with ErrConflict rather than silently overwriting them. A
// locked page takes only admin edits. A deleted page with the same slug is
// brought back as a new revision.
func (s *Store) SavePage(slug, title, body, summary string, userID int64, isAdmin bool, baseRev int) (Page, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Page{}, err
	}
	defer tx.Rollback()
	t := now()
	var id int64
	var rev int
	var locked, deleted, adminOnly bool
	err = tx.QueryRow(`SELECT id, rev, locked, deleted, admin_only FROM wiki_pages WHERE slug = ?`, slug).Scan(&id, &rev, &locked, &deleted, &adminOnly)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if baseRev != 0 {
			return Page{}, ErrNotFound
		}
		res, err := tx.Exec(`INSERT INTO wiki_pages (slug, title, body, rev, created_by, created_at, updated_by, updated_at)
			VALUES (?,?,?,1,?,?,?,?)`, slug, title, body, userID, t, userID, t)
		if err != nil {
			return Page{}, err
		}
		id, _ = res.LastInsertId()
		rev = 1
	case err != nil:
		return Page{}, err
	default:
		// An admins-only page doesn't exist for anyone else — not even to
		// bring back after it was deleted.
		if adminOnly && !isAdmin {
			return Page{}, ErrNotFound
		}
		if locked && !isAdmin {
			return Page{}, ErrLocked
		}
		// A deleted page is recreated from "new page" (baseRev 0).
		if (deleted && baseRev != 0) || (!deleted && baseRev != rev) {
			return Page{}, ErrConflict
		}
		rev++
		if _, err := tx.Exec(`UPDATE wiki_pages SET title = ?, body = ?, rev = ?, deleted = 0, updated_by = ?, updated_at = ?
			WHERE id = ?`, title, body, rev, userID, t, id); err != nil {
			return Page{}, err
		}
	}
	if _, err := tx.Exec(`INSERT INTO wiki_revisions (page_id, rev, title, body, user_id, summary, created_at)
		VALUES (?,?,?,?,?,?,?)`, id, rev, title, body, userID, summary, t); err != nil {
		return Page{}, err
	}
	if err := tx.Commit(); err != nil {
		return Page{}, err
	}
	return s.Page(slug)
}

// History lists a page's revisions, newest first (bodies omitted).
func (s *Store) History(slug string) ([]Revision, error) {
	rows, err := s.db.Query(`SELECT r.rev, r.title, r.user_id, r.summary, r.created_at
		FROM wiki_revisions r JOIN wiki_pages p ON p.id = r.page_id
		WHERE p.slug = ? AND p.deleted = 0 ORDER BY r.rev DESC`, slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Revision{}
	for rows.Next() {
		var r Revision
		if err := rows.Scan(&r.Rev, &r.Title, &r.UserID, &r.Summary, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return out, nil
}

// RevisionOf returns one revision of a live page, body included.
func (s *Store) RevisionOf(slug string, rev int) (Revision, error) {
	var r Revision
	err := s.db.QueryRow(`SELECT r.rev, r.title, r.body, r.user_id, r.summary, r.created_at
		FROM wiki_revisions r JOIN wiki_pages p ON p.id = r.page_id
		WHERE p.slug = ? AND p.deleted = 0 AND r.rev = ?`, slug, rev).
		Scan(&r.Rev, &r.Title, &r.Body, &r.UserID, &r.Summary, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Revision{}, ErrNotFound
	}
	return r, err
}

// RevertPage saves an old revision's content as a new revision.
func (s *Store) RevertPage(slug string, toRev int, userID int64, isAdmin bool) (Page, error) {
	old, err := s.RevisionOf(slug, toRev)
	if err != nil {
		return Page{}, err
	}
	cur, err := s.Page(slug)
	if err != nil {
		return Page{}, err
	}
	return s.SavePage(slug, old.Title, old.Body, fmt.Sprintf("Reverted to revision %d", toRev), userID, isAdmin, cur.Rev)
}

// SetPageAdminOnly hides a page from everyone but admins, or shows it again.
func (s *Store) SetPageAdminOnly(slug string, adminOnly bool) error {
	return s.affectOne(`UPDATE wiki_pages SET admin_only = ? WHERE slug = ? AND deleted = 0`, adminOnly, slug)
}

// SetPageLocked locks or unlocks a page (admin).
func (s *Store) SetPageLocked(slug string, locked bool) error {
	return s.affectOne(`UPDATE wiki_pages SET locked = ? WHERE slug = ? AND deleted = 0`, locked, slug)
}

// DeletePage hides a page (admin). Its history is kept; saving a new page with
// the same slug brings it back.
func (s *Store) DeletePage(slug string) error {
	return s.affectOne(`UPDATE wiki_pages SET deleted = 1 WHERE slug = ? AND deleted = 0`, slug)
}

func (s *Store) affectOne(q string, args ...any) error {
	res, err := s.db.Exec(q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- Forum ----

// Category is a forum category with its activity.
type Category struct {
	ID          int64  `json:"-"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	AdminOnly   bool   `json:"adminOnly"`
	Private     bool   `json:"private"`
	Listed      bool   `json:"-"`
	Threads     int    `json:"threads"`
	LastPostAt  string `json:"lastPostAt,omitempty"`
}

// Thread is a forum thread's header.
type Thread struct {
	ID           int64  `json:"id"`
	Category     string `json:"category"`
	CategoryName string `json:"categoryName"`
	NodePubkey   string `json:"nodePubkey,omitempty"`
	Title        string `json:"title"`
	UserID       int64  `json:"userId"`
	CreatedAt    string `json:"createdAt"`
	LastPostAt   string `json:"lastPostAt"`
	LastPostUser int64  `json:"lastPostUser"`
	Replies      int    `json:"replies"` // visible posts after the first
	Pinned       bool   `json:"pinned"`
	Locked       bool   `json:"locked"`
	Hidden       bool   `json:"hidden"`
	Private      bool   `json:"private,omitempty"` // in an admins-only category
}

// Post is one message in a thread.
type Post struct {
	ID        int64  `json:"id"`
	ThreadID  int64  `json:"threadId"`
	UserID    int64  `json:"userId"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
	EditedAt  string `json:"editedAt,omitempty"`
	Hidden    string `json:"hidden,omitempty"`
	Kind      string `json:"kind,omitempty"` // '' post, 'contact' visitor's message, 'reply' emailed to them
}

// Categories lists the listed categories with thread counts. Hidden threads
// count only for admins.
func (s *Store) Categories(isAdmin bool) ([]Category, error) {
	rows, err := s.db.Query(`SELECT c.id, c.slug, c.name, c.description, c.admin_only, c.private,
			(SELECT COUNT(*) FROM forum_threads t WHERE t.category_id = c.id AND (t.hidden = 0 OR ?)),
			COALESCE((SELECT MAX(t.last_post_at) FROM forum_threads t WHERE t.category_id = c.id AND (t.hidden = 0 OR ?)), '')
		FROM forum_categories c WHERE c.listed = 1 AND (c.private = 0 OR ?) ORDER BY c.sort`, isAdmin, isAdmin, isAdmin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Category{}
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.ID, &c.Slug, &c.Name, &c.Description, &c.AdminOnly, &c.Private, &c.Threads, &c.LastPostAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Category returns one category by slug (listed or not).
func (s *Store) Category(slug string) (Category, error) {
	var c Category
	err := s.db.QueryRow(`SELECT id, slug, name, description, admin_only, private, listed FROM forum_categories WHERE slug = ?`, slug).
		Scan(&c.ID, &c.Slug, &c.Name, &c.Description, &c.AdminOnly, &c.Private, &c.Listed)
	if errors.Is(err, sql.ErrNoRows) {
		return Category{}, ErrNotFound
	}
	return c, err
}

const threadCols = `t.id, c.slug, c.name, COALESCE(t.node_pubkey,''), t.title, t.user_id, t.created_at,
	t.last_post_at, t.last_post_user, t.post_count, t.pinned, t.locked, t.hidden, c.private`

func scanThread(sc interface{ Scan(...any) error }) (Thread, error) {
	var t Thread
	var posts int
	err := sc.Scan(&t.ID, &t.Category, &t.CategoryName, &t.NodePubkey, &t.Title, &t.UserID, &t.CreatedAt,
		&t.LastPostAt, &t.LastPostUser, &posts, &t.Pinned, &t.Locked, &t.Hidden, &t.Private)
	if posts > 0 {
		t.Replies = posts - 1
	}
	return t, err
}

func (s *Store) threads(q string, args ...any) ([]Thread, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Thread{}
	for rows.Next() {
		t, err := scanThread(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Threads lists a category's threads: pinned first, then by latest post.
func (s *Store) Threads(categoryID int64, isAdmin bool, limit, offset int) ([]Thread, error) {
	return s.threads(`SELECT `+threadCols+` FROM forum_threads t JOIN forum_categories c ON c.id = t.category_id
		WHERE t.category_id = ? AND ((t.hidden = 0 AND c.private = 0) OR ?)
		ORDER BY t.pinned DESC, t.last_post_at DESC LIMIT ? OFFSET ?`, categoryID, isAdmin, limit, offset)
}

// RecentThreads lists the most recently active threads in every category,
// node discussions included.
func (s *Store) RecentThreads(isAdmin bool, limit int) ([]Thread, error) {
	return s.threads(`SELECT `+threadCols+` FROM forum_threads t JOIN forum_categories c ON c.id = t.category_id
		WHERE ((t.hidden = 0 AND c.private = 0) OR ?) ORDER BY t.last_post_at DESC LIMIT ?`, isAdmin, limit)
}

// Thread returns one thread. Hidden threads are ErrNotFound unless isAdmin.
func (s *Store) Thread(id int64, isAdmin bool) (Thread, error) {
	t, err := scanThread(s.db.QueryRow(`SELECT `+threadCols+` FROM forum_threads t
		JOIN forum_categories c ON c.id = t.category_id WHERE t.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (t.Hidden || t.Private) && !isAdmin) {
		return Thread{}, ErrNotFound
	}
	return t, err
}

// NodeThread returns a node's discussion thread, or ErrNotFound if nobody has
// posted about the node yet.
func (s *Store) NodeThread(pubkey string, isAdmin bool) (Thread, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM forum_threads WHERE node_pubkey = ?`, strings.ToUpper(pubkey)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Thread{}, ErrNotFound
	}
	if err != nil {
		return Thread{}, err
	}
	return s.Thread(id, isAdmin)
}

// NodeThreadCounts maps node pubkeys to their discussion's visible post count,
// for badges on node lists.
func (s *Store) NodeThreadCounts() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT node_pubkey, post_count FROM forum_threads
		WHERE node_pubkey IS NOT NULL AND hidden = 0 AND post_count > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// Posts returns a thread's posts in order. Removed posts keep their place (so
// replies still read in order) but lose their body unless isAdmin.
func (s *Store) Posts(threadID int64, isAdmin bool) ([]Post, error) {
	rows, err := s.db.Query(`SELECT id, thread_id, user_id, body, created_at, COALESCE(edited_at,''), hidden, kind
		FROM forum_posts WHERE thread_id = ? ORDER BY id`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Post{}
	for rows.Next() {
		var p Post
		if err := rows.Scan(&p.ID, &p.ThreadID, &p.UserID, &p.Body, &p.CreatedAt, &p.EditedAt, &p.Hidden, &p.Kind); err != nil {
			return nil, err
		}
		if p.Hidden != "" && !isAdmin {
			p.Body = ""
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Post returns one post.
func (s *Store) Post(id int64) (Post, error) {
	var p Post
	err := s.db.QueryRow(`SELECT id, thread_id, user_id, body, created_at, COALESCE(edited_at,''), hidden, kind
		FROM forum_posts WHERE id = ?`, id).Scan(&p.ID, &p.ThreadID, &p.UserID, &p.Body, &p.CreatedAt, &p.EditedAt, &p.Hidden, &p.Kind)
	if errors.Is(err, sql.ErrNoRows) {
		return Post{}, ErrNotFound
	}
	return p, err
}

// CreateThread starts a thread with its first post.
func (s *Store) CreateThread(categoryID int64, title, body string, userID int64) (Thread, error) {
	return s.createThread(categoryID, "", title, body, userID)
}

func (s *Store) createThread(categoryID int64, nodePubkey, title, body string, userID int64) (Thread, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Thread{}, err
	}
	defer tx.Rollback()
	t := now()
	var node any
	if nodePubkey != "" {
		node = nodePubkey
	}
	res, err := tx.Exec(`INSERT INTO forum_threads (category_id, node_pubkey, title, user_id, created_at, last_post_at, last_post_user, post_count)
		VALUES (?,?,?,?,?,?,?,1)`, categoryID, node, title, userID, t, t, userID)
	if err != nil {
		return Thread{}, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(`INSERT INTO forum_posts (thread_id, user_id, body, created_at) VALUES (?,?,?,?)`,
		id, userID, body, t); err != nil {
		return Thread{}, err
	}
	if err := tx.Commit(); err != nil {
		return Thread{}, err
	}
	return s.Thread(id, true)
}

// Reply adds a post to a thread. Locked threads take replies only from admins.
func (s *Store) Reply(threadID int64, body string, userID int64, isAdmin bool) (Post, error) {
	th, err := s.Thread(threadID, isAdmin)
	if err != nil {
		return Post{}, err
	}
	if th.Locked && !isAdmin {
		return Post{}, ErrLocked
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Post{}, err
	}
	defer tx.Rollback()
	t := now()
	res, err := tx.Exec(`INSERT INTO forum_posts (thread_id, user_id, body, created_at) VALUES (?,?,?,?)`, threadID, userID, body, t)
	if err != nil {
		return Post{}, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(`UPDATE forum_threads SET last_post_at = ?, last_post_user = ?, post_count = post_count + 1 WHERE id = ?`,
		t, userID, threadID); err != nil {
		return Post{}, err
	}
	if err := tx.Commit(); err != nil {
		return Post{}, err
	}
	return s.Post(id)
}

// PostToNode adds a post to a node's discussion, creating the thread on the
// first post. title is used only when the thread is created.
func (s *Store) PostToNode(pubkey, title, body string, userID int64, isAdmin bool) (Post, error) {
	pubkey = strings.ToUpper(pubkey)
	th, err := s.NodeThread(pubkey, true)
	if errors.Is(err, ErrNotFound) {
		cat, err := s.Category("nodes")
		if err != nil {
			return Post{}, err
		}
		th, err = s.createThread(cat.ID, pubkey, title, body, userID)
		if err != nil {
			return Post{}, err
		}
		posts, err := s.Posts(th.ID, true)
		if err != nil || len(posts) == 0 {
			return Post{}, err
		}
		return posts[0], nil
	}
	if err != nil {
		return Post{}, err
	}
	if th.Hidden && !isAdmin {
		return Post{}, ErrLocked
	}
	return s.Reply(th.ID, body, userID, isAdmin)
}

// EditPost changes a post's body. Authors edit their own; admins any.
func (s *Store) EditPost(id int64, body string, userID int64, isAdmin bool) (Post, error) {
	p, err := s.Post(id)
	if err != nil {
		return Post{}, err
	}
	if p.Hidden != "" {
		return Post{}, ErrNotFound
	}
	// A visitor's message and an emailed reply are records of what was
	// actually said; editing them would make the thread lie.
	if p.Kind != "" || (p.UserID != userID && !isAdmin) {
		return Post{}, ErrForbidden
	}
	if _, err := s.db.Exec(`UPDATE forum_posts SET body = ?, edited_at = ? WHERE id = ?`, body, now(), id); err != nil {
		return Post{}, err
	}
	return s.Post(id)
}

// SetPostHidden removes a post (author: "author", admin: "moderator") or, for
// admins, restores it (reason ""). The thread's visible-post count follows.
func (s *Store) SetPostHidden(id int64, reason string, userID int64, isAdmin bool) error {
	p, err := s.Post(id)
	if err != nil {
		return err
	}
	if reason == "" || p.UserID != userID {
		if !isAdmin {
			return ErrForbidden
		}
	}
	if p.Hidden == reason {
		return nil
	}
	delta := 0
	switch {
	case p.Hidden == "" && reason != "":
		delta = -1
	case p.Hidden != "" && reason == "":
		delta = 1
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE forum_posts SET hidden = ? WHERE id = ?`, reason, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE forum_threads SET post_count = post_count + ? WHERE id = ?`, delta, p.ThreadID); err != nil {
		return err
	}
	return tx.Commit()
}

// ThreadMod changes a thread's moderation flags (admin). nil leaves a flag.
func (s *Store) ThreadMod(id int64, pinned, locked, hidden *bool) error {
	if _, err := s.Thread(id, true); err != nil {
		return err
	}
	for col, v := range map[string]*bool{"pinned": pinned, "locked": locked, "hidden": hidden} {
		if v == nil {
			continue
		}
		if _, err := s.db.Exec(`UPDATE forum_threads SET `+col+` = ? WHERE id = ?`, *v, id); err != nil {
			return err
		}
	}
	return nil
}

// RenameThread changes a thread's title (author of the first post, or admin).
func (s *Store) RenameThread(id int64, title string, userID int64, isAdmin bool) error {
	th, err := s.Thread(id, isAdmin)
	if err != nil {
		return err
	}
	if th.UserID != userID && !isAdmin {
		return ErrForbidden
	}
	_, err = s.db.Exec(`UPDATE forum_threads SET title = ? WHERE id = ?`, title, id)
	return err
}

// ---- Reports ----

// Report is a member's flag on a post, for the admins.
type Report struct {
	ID        int64  `json:"id"`
	PostID    int64  `json:"postId"`
	ThreadID  int64  `json:"threadId"`
	Thread    string `json:"thread"`
	PostBody  string `json:"postBody"`
	PostUser  int64  `json:"postUserId"`
	PostState string `json:"postHidden,omitempty"`
	UserID    int64  `json:"userId"`
	Reason    string `json:"reason"`
	CreatedAt string `json:"createdAt"`
}

// ReportPost records a report. A member reports a post once; again is a no-op.
func (s *Store) ReportPost(postID, userID int64, reason string) error {
	if _, err := s.Post(postID); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO forum_reports (post_id, user_id, reason, created_at) VALUES (?,?,?,?)`,
		postID, userID, reason, now())
	return err
}

// OpenReports lists unresolved reports, oldest first.
func (s *Store) OpenReports() ([]Report, error) {
	rows, err := s.db.Query(`SELECT r.id, r.post_id, p.thread_id, t.title, p.body, p.user_id, p.hidden, r.user_id, r.reason, r.created_at
		FROM forum_reports r JOIN forum_posts p ON p.id = r.post_id JOIN forum_threads t ON t.id = p.thread_id
		WHERE r.resolved_at IS NULL ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Report{}
	for rows.Next() {
		var r Report
		if err := rows.Scan(&r.ID, &r.PostID, &r.ThreadID, &r.Thread, &r.PostBody, &r.PostUser, &r.PostState,
			&r.UserID, &r.Reason, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ResolveReport closes a report (admin), along with any other open reports on
// the same post.
func (s *Store) ResolveReport(id, adminID int64) error {
	var postID int64
	if err := s.db.QueryRow(`SELECT post_id FROM forum_reports WHERE id = ?`, id).Scan(&postID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	_, err := s.db.Exec(`UPDATE forum_reports SET resolved_at = ?, resolved_by = ? WHERE post_id = ? AND resolved_at IS NULL`,
		now(), adminID, postID)
	return err
}

// ---- Search ----

// SearchHit is one result: a wiki page or a forum thread.
type SearchHit struct {
	Kind    string `json:"kind"` // wiki | thread
	Slug    string `json:"slug,omitempty"`
	ID      int64  `json:"id,omitempty"`
	Title   string `json:"title"`
	Snippet string `json:"snippet"`
	When    string `json:"when"`
}

// Search finds pages and threads containing every word of q. A plain LIKE
// scan: fine at community scale, and the tables live apart from observations.
func (s *Store) Search(q string, isAdmin bool, limit int) ([]SearchHit, error) {
	words := strings.Fields(strings.ToLower(q))
	if len(words) == 0 {
		return []SearchHit{}, nil
	}
	if len(words) > 6 {
		words = words[:6]
	}
	var wikiWhere, postWhere []string
	var wikiArgs, postArgs []any
	for _, w := range words {
		pat := "%" + escapeLike(w) + "%"
		wikiWhere = append(wikiWhere, `(lower(title) LIKE ? ESCAPE '\' OR lower(body) LIKE ? ESCAPE '\')`)
		wikiArgs = append(wikiArgs, pat, pat)
		postWhere = append(postWhere, `(lower(t.title) LIKE ? ESCAPE '\' OR lower(p.body) LIKE ? ESCAPE '\')`)
		postArgs = append(postArgs, pat, pat)
	}
	out := []SearchHit{}
	rows, err := s.db.Query(`SELECT slug, title, body, updated_at FROM wiki_pages WHERE deleted = 0 AND (admin_only = 0 OR ?) AND `+
		strings.Join(wikiWhere, " AND ")+` ORDER BY updated_at DESC LIMIT ?`, append(append([]any{isAdmin}, wikiArgs...), limit)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var h SearchHit
		var body string
		if err := rows.Scan(&h.Slug, &h.Title, &body, &h.When); err != nil {
			rows.Close()
			return nil, err
		}
		h.Kind, h.Snippet = "wiki", snippet(body, words[0])
		out = append(out, h)
	}
	rows.Close()
	postArgs = append([]any{isAdmin}, postArgs...)
	rows, err = s.db.Query(`SELECT t.id, t.title, p.body, p.created_at FROM forum_posts p
		JOIN forum_threads t ON t.id = p.thread_id
		JOIN forum_categories c ON c.id = t.category_id
		WHERE p.hidden = '' AND ((t.hidden = 0 AND c.private = 0) OR ?) AND `+strings.Join(postWhere, " AND ")+`
		ORDER BY p.id DESC LIMIT ?`, append(postArgs, limit*3)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[int64]bool{}
	for rows.Next() {
		var h SearchHit
		var body string
		if err := rows.Scan(&h.ID, &h.Title, &body, &h.When); err != nil {
			return nil, err
		}
		if seen[h.ID] || len(seen) >= limit {
			continue
		}
		seen[h.ID] = true
		h.Kind, h.Snippet = "thread", snippet(body, words[0])
		out = append(out, h)
	}
	return out, rows.Err()
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// snippet returns ~160 characters of plain text around the first match.
func snippet(body, word string) string {
	r := []rune(body)
	i := strings.Index(strings.ToLower(body), word)
	start := 0
	if i > 0 {
		start = len([]rune(body[:i])) - 60
		if start < 0 {
			start = 0
		}
	}
	end := start + 160
	if end > len(r) {
		end = len(r)
	}
	out := strings.Join(strings.Fields(string(r[start:end])), " ")
	if start > 0 {
		out = "…" + out
	}
	if end < len(r) {
		out += "…"
	}
	return out
}

// ---- Contact inbox ----

// ContactInfo is who sent a contact-form message, and whether it was answered.
type ContactInfo struct {
	ThreadID  int64  `json:"threadId"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	CreatedAt string `json:"createdAt"`
	RepliedAt string `json:"repliedAt,omitempty"`
	Replies   int    `json:"replies"`
	UserID    int64  `json:"userId,omitempty"` // sender's account, when they were signed in
	// LastInboundAt: when they last emailed back; Waiting: since our last reply.
	LastInboundAt string `json:"lastInboundAt,omitempty"`
	Waiting       bool   `json:"waiting,omitempty"`
	ReplyToken    string `json:"-"`
}

// CreateContactThread files a contact-form message as a thread in the inbox.
// userID is the sender's account when they were signed in; 0 for a visitor
// without one, whom the API shows by the name they gave.
func (s *Store) CreateContactThread(userID int64, name, email, title, body string) (Thread, error) {
	cat, err := s.Category("inbox")
	if err != nil {
		return Thread{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Thread{}, err
	}
	defer tx.Rollback()
	t := now()
	res, err := tx.Exec(`INSERT INTO forum_threads (category_id, title, user_id, created_at, last_post_at, last_post_user, post_count)
		VALUES (?,?,?,?,?,?,1)`, cat.ID, title, userID, t, t, userID)
	if err != nil {
		return Thread{}, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(`INSERT INTO forum_posts (thread_id, user_id, body, created_at, kind) VALUES (?,?,?,?,'contact')`,
		id, userID, body, t); err != nil {
		return Thread{}, err
	}
	if _, err := tx.Exec(`INSERT INTO contact_messages (thread_id, name, email, created_at, user_id) VALUES (?,?,?,?,?)`,
		id, name, email, t, userID); err != nil {
		return Thread{}, err
	}
	if err := tx.Commit(); err != nil {
		return Thread{}, err
	}
	return s.Thread(id, true)
}

// Contact returns the sender of an inbox thread (ErrNotFound for any other thread).
func (s *Store) Contact(threadID int64) (ContactInfo, error) {
	var c ContactInfo
	err := s.db.QueryRow(`SELECT `+contactCols+` FROM contact_messages WHERE thread_id = ?`, threadID).
		Scan(&c.ThreadID, &c.Name, &c.Email, &c.CreatedAt, &c.RepliedAt, &c.Replies, &c.UserID, &c.LastInboundAt, &c.ReplyToken, &c.Waiting)
	if errors.Is(err, sql.ErrNoRows) {
		return ContactInfo{}, ErrNotFound
	}
	return c, err
}

// RecordContactReply adds the reply an admin emailed to the sender to the
// thread, so the group sees exactly what was sent.
func (s *Store) RecordContactReply(threadID, adminID int64, body string) (Post, error) {
	if _, err := s.Contact(threadID); err != nil {
		return Post{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Post{}, err
	}
	defer tx.Rollback()
	t := now()
	res, err := tx.Exec(`INSERT INTO forum_posts (thread_id, user_id, body, created_at, kind) VALUES (?,?,?,?,'reply')`,
		threadID, adminID, body, t)
	if err != nil {
		return Post{}, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(`UPDATE forum_threads SET last_post_at = ?, last_post_user = ?, post_count = post_count + 1 WHERE id = ?`,
		t, adminID, threadID); err != nil {
		return Post{}, err
	}
	if _, err := tx.Exec(`UPDATE contact_messages SET replied_at = ?, replies = replies + 1, waiting = 0 WHERE thread_id = ?`, t, threadID); err != nil {
		return Post{}, err
	}
	if err := tx.Commit(); err != nil {
		return Post{}, err
	}
	return s.Post(id)
}

// UnansweredContacts counts inbox threads waiting on us: never answered, or the
// sender emailed back since our last reply (hidden threads — spam an admin
// dismissed — don't count).
func (s *Store) UnansweredContacts() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM contact_messages m JOIN forum_threads t ON t.id = m.thread_id
		WHERE (m.replies = 0 OR m.waiting = 1) AND t.hidden = 0`).Scan(&n)
	return n, err
}

const contactCols = `thread_id, name, email, created_at, COALESCE(replied_at,''), replies, user_id,
	COALESCE(last_inbound_at,''), COALESCE(reply_token,''), waiting`

// ContactReplyToken returns the thread's reply-address code, making one the
// first time. 80 random bits, lowercase base32: unguessable, and safe in an
// email local part whatever the receiving side does with case.
func (s *Store) ContactReplyToken(threadID int64) (string, error) {
	c, err := s.Contact(threadID)
	if err != nil {
		return "", err
	}
	if c.ReplyToken != "" {
		return c.ReplyToken, nil
	}
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
	if _, err := s.db.Exec(`UPDATE contact_messages SET reply_token = ? WHERE thread_id = ? AND reply_token IS NULL`, tok, threadID); err != nil {
		return "", err
	}
	c, err = s.Contact(threadID) // another request may have set one first
	return c.ReplyToken, err
}

// ContactByToken finds the thread a reply address belongs to.
func (s *Store) ContactByToken(token string) (ContactInfo, error) {
	var c ContactInfo
	err := s.db.QueryRow(`SELECT `+contactCols+` FROM contact_messages WHERE reply_token = ?`, strings.ToLower(token)).
		Scan(&c.ThreadID, &c.Name, &c.Email, &c.CreatedAt, &c.RepliedAt, &c.Replies, &c.UserID, &c.LastInboundAt, &c.ReplyToken, &c.Waiting)
	if errors.Is(err, sql.ErrNoRows) {
		return ContactInfo{}, ErrNotFound
	}
	return c, err
}

// ErrDuplicate: this inbound email (same Message-ID) was already filed.
var ErrDuplicate = errors.New("already filed")

// MaxInboundPerThread caps emailed replies kept on one thread, so a reply
// address that leaks into a mail loop or a spammer's list can't flood it.
const MaxInboundPerThread = 50

// RecordInbound files the sender's emailed reply in their thread, as their
// post (their account when linked, else the guest name), and marks the thread
// waiting on us. messageID de-duplicates webhook retries.
func (s *Store) RecordInbound(threadID int64, messageID, body string) (Post, error) {
	c, err := s.Contact(threadID)
	if err != nil {
		return Post{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Post{}, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM contact_inbound WHERE thread_id = ?`, threadID).Scan(&n); err != nil {
		return Post{}, err
	}
	if n >= MaxInboundPerThread {
		return Post{}, ErrForbidden
	}
	t := now()
	if messageID != "" {
		res, err := tx.Exec(`INSERT OR IGNORE INTO contact_inbound (message_id, thread_id, received_at) VALUES (?,?,?)`, messageID, threadID, t)
		if err != nil {
			return Post{}, err
		}
		if k, _ := res.RowsAffected(); k == 0 {
			return Post{}, ErrDuplicate
		}
	}
	res, err := tx.Exec(`INSERT INTO forum_posts (thread_id, user_id, body, created_at, kind) VALUES (?,?,?,?,'inbound')`,
		threadID, c.UserID, body, t)
	if err != nil {
		return Post{}, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(`UPDATE forum_threads SET last_post_at = ?, last_post_user = ?, post_count = post_count + 1 WHERE id = ?`,
		t, c.UserID, threadID); err != nil {
		return Post{}, err
	}
	if _, err := tx.Exec(`UPDATE contact_messages SET last_inbound_at = ?, waiting = 1 WHERE thread_id = ?`, t, threadID); err != nil {
		return Post{}, err
	}
	if err := tx.Commit(); err != nil {
		return Post{}, err
	}
	return s.Post(id)
}
