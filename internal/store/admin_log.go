package store

import "time"

// The admin activity log: every change an admin makes through the admin API
// (switches, members, blocks, purges, contact conversations…), with who and
// when, so a change like the #sos switch being turned off can be traced.
// Written by the API's admin gatekeeper after the action succeeds. Not keyed
// to users(id): the row outlives the admin's account, so the name at the time
// is kept too.

// AdminLogEntry is one admin action.
type AdminLogEntry struct {
	ID      int64  `json:"id"`
	At      string `json:"at"`
	UserID  int64  `json:"userId"`
	Actor   string `json:"actor"`   // the admin's display name at the time
	Action  string `json:"action"`  // the API route, e.g. "POST /api/admin/emergency"
	Summary string `json:"summary"` // plain words: "Turned the #sos emergency switch OFF"
	Detail  string `json:"detail,omitempty"`
}

const adminLogSchema = `CREATE TABLE IF NOT EXISTS admin_log (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	at      TEXT NOT NULL,
	user_id INTEGER NOT NULL,
	actor   TEXT NOT NULL DEFAULT '',
	action  TEXT NOT NULL,
	summary TEXT NOT NULL,
	detail  TEXT NOT NULL DEFAULT ''
)`

// WriteAdminLog records one admin action (At is filled in if empty).
func (s *Store) WriteAdminLog(e AdminLogEntry) error {
	if e.At == "" {
		e.At = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.Exec(`INSERT INTO admin_log (at, user_id, actor, action, summary, detail) VALUES (?,?,?,?,?,?)`,
		e.At, e.UserID, e.Actor, e.Action, e.Summary, e.Detail)
	return err
}

// AdminLog lists entries newest first, limit at a time; before (an id, 0 for
// the newest) pages back. q, if set, matches the admin's name or the summary.
func (s *Store) AdminLog(q string, before int64, limit int) ([]AdminLogEntry, bool, error) {
	where, args := `WHERE 1=1`, []any{}
	if before > 0 {
		where += ` AND id < ?`
		args = append(args, before)
	}
	if q != "" {
		where += ` AND (instr(lower(actor), lower(?)) > 0 OR instr(lower(summary), lower(?)) > 0)`
		args = append(args, q, q)
	}
	rows, err := s.db.Query(`SELECT id, at, user_id, actor, action, summary, detail FROM admin_log `+where+` ORDER BY id DESC LIMIT ?`,
		append(args, limit+1)...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []AdminLogEntry{}
	for rows.Next() {
		var e AdminLogEntry
		if err := rows.Scan(&e.ID, &e.At, &e.UserID, &e.Actor, &e.Action, &e.Summary, &e.Detail); err != nil {
			return nil, false, err
		}
		out = append(out, e)
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, rows.Err()
}
