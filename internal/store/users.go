package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrEmailTaken is returned by CreateUser when the email is already registered.
var ErrEmailTaken = errors.New("store: email already registered")

// User is a registered account. PasswordHash is never serialised to JSON.
type User struct {
	ID           int64  `json:"id"`
	Email        string `json:"email"`
	PasswordHash string `json:"-"`
	DisplayName  string `json:"displayName"`
	IsAdmin      bool   `json:"isAdmin"`
	CanClaim     bool   `json:"canClaim"`
	// Blocked accounts cannot log in and their sessions are invalidated.
	Blocked bool `json:"blocked"`
	// EmailVerified is set once the account confirms its address. New accounts
	// (except the bootstrap owner) start unverified and cannot log in until they do.
	EmailVerified bool `json:"emailVerified"`
	// IsOwner marks the protected initial admin: it cannot be demoted, blocked,
	// or removed by anyone (guarantees the deployment always keeps its owner).
	IsOwner   bool   `json:"isOwner"`
	CreatedAt string `json:"createdAt"`
	LastLogin string `json:"lastLogin,omitempty"`
	// SOSAlerts opts the account in to an email when an emergency word is
	// heard on #sos (see api/sos_alerts.go). Off unless the user turns it on.
	SOSAlerts bool `json:"sosAlerts"`
	// SOSAlertTests also emails #sos alerts that say they're a test ("SOS
	// test…"); off by default, so subscribers only hear about real calls.
	SOSAlertTests bool `json:"sosAlertTests"`
	// When SOSAlerts / SOSAlertTests last changed; empty if never (or before
	// changes were recorded).
	SOSAlertsAt     string `json:"sosAlertsAt,omitempty"`
	SOSAlertTestsAt string `json:"sosAlertTestsAt,omitempty"`
	// SOSMonitor lists the account publicly as monitoring #sos, with its
	// radio SOSMonitorName (kept while off). Off unless the user turns it on.
	SOSMonitor     bool   `json:"sosMonitor"`
	SOSMonitorName string `json:"sosMonitorName"`
	// ExpertTips adds a "behind the scenes" section to tooltips site-wide (how
	// each figure is computed). A registered-user feature; off by default.
	ExpertTips bool `json:"expertTips"`
}

// Session is a server-side login session keyed by the SHA-256 of the cookie
// token. The plaintext token lives only in the user's cookie.
type Session struct {
	TokenHash string
	UserID    int64
	CSRF      string
	CreatedAt string
	ExpiresAt string
	LastSeen  string
}

// UserCount returns the number of registered accounts (used to bootstrap the
// first account as admin).
func (s *Store) UserCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CreateUser inserts a new account. The email is lowercased and must be unique.
// The first account ever created is bootstrapped as admin with can_claim set, so
// the deployment has an owner who can grant claim rights to others. Returns
// ErrEmailTaken when the email is already registered.
func (s *Store) CreateUser(email, passwordHash, displayName string) (User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	now := time.Now().UTC().Format(time.RFC3339Nano)

	// Bootstrap: the first user is the owner/admin. The "is this the first
	// account?" test runs INSIDE the insert, which SQLite executes atomically;
	// counting first and inserting after let two concurrent first registrations
	// both see zero users and both become protected owners.
	//
	// Every registered user may claim nodes (no admin approval needed). The
	// bootstrap account is additionally admin + the protected owner.
	// The bootstrap owner is auto-verified (there's no one to email a link to yet,
	// and the deployment must always have a usable owner account).
	res, err := s.db.Exec(`
		INSERT INTO users (email, password_hash, display_name, is_admin, can_claim, protected, email_verified, created_at)
		SELECT ?, ?, ?, b, 1, b, b, ? FROM (SELECT NOT EXISTS (SELECT 1 FROM users) AS b)`,
		email, passwordHash, nullStr(displayName), now)
	if err != nil {
		if isUniqueViolation(err) {
			return User{}, ErrEmailTaken
		}
		return User{}, err
	}
	id, _ := res.LastInsertId()
	// Report the flags actually stored, not a guess made before the insert.
	u, ok, err := s.GetUserByID(id)
	if err == nil && !ok {
		err = fmt.Errorf("store: created user %d not found", id)
	}
	return u, err
}

// GetUserByEmail looks up an account by (lowercased) email. ok is false when no
// such user exists.
func (s *Store) GetUserByEmail(email string) (User, bool, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	return s.scanUser(s.db.QueryRow(`
		SELECT id, email, password_hash, COALESCE(display_name,''), is_admin, can_claim,
		       blocked, protected, created_at, COALESCE(last_login,''), email_verified, sos_alerts, sos_alert_tests,
		       sos_alerts_at, sos_alert_tests_at, (sos_monitor = 1 AND sos_monitor_channel = '`+SOSChannel+`'), sos_monitor_name, expert_tips
		FROM users WHERE email = ?`, email))
}

// GetUserByID looks up an account by id. ok is false when no such user exists.
func (s *Store) GetUserByID(id int64) (User, bool, error) {
	return s.scanUser(s.db.QueryRow(`
		SELECT id, email, password_hash, COALESCE(display_name,''), is_admin, can_claim,
		       blocked, protected, created_at, COALESCE(last_login,''), email_verified, sos_alerts, sos_alert_tests,
		       sos_alerts_at, sos_alert_tests_at, (sos_monitor = 1 AND sos_monitor_channel = '`+SOSChannel+`'), sos_monitor_name, expert_tips
		FROM users WHERE id = ?`, id))
}

func (s *Store) scanUser(row *sql.Row) (User, bool, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName, &u.IsAdmin,
		&u.CanClaim, &u.Blocked, &u.IsOwner, &u.CreatedAt, &u.LastLogin, &u.EmailVerified, &u.SOSAlerts, &u.SOSAlertTests,
		&u.SOSAlertsAt, &u.SOSAlertTestsAt, &u.SOSMonitor, &u.SOSMonitorName, &u.ExpertTips)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	return u, true, nil
}

// SetUserLastLogin stamps a successful login time.
func (s *Store) SetUserLastLogin(id int64) error {
	_, err := s.db.Exec(`UPDATE users SET last_login = ? WHERE id = ?`,
		time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}

// AdminEmails is the address of every admin who can receive mail: verified
// and not blocked, oldest account first.
func (s *Store) AdminEmails() ([]string, error) {
	rows, err := s.db.Query(`SELECT email FROM users
		WHERE is_admin = 1 AND blocked = 0 AND email_verified = 1 AND email <> ''
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ListUsers returns all accounts (admin view), newest first.
func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`
		SELECT id, email, password_hash, COALESCE(display_name,''), is_admin, can_claim,
		       blocked, protected, created_at, COALESCE(last_login,''), email_verified, sos_alerts, sos_alert_tests,
		       sos_alerts_at, sos_alert_tests_at, (sos_monitor = 1 AND sos_monitor_channel = '` + SOSChannel + `'), sos_monitor_name, expert_tips
		FROM users ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName, &u.IsAdmin,
			&u.CanClaim, &u.Blocked, &u.IsOwner, &u.CreatedAt, &u.LastLogin, &u.EmailVerified, &u.SOSAlerts, &u.SOSAlertTests,
			&u.SOSAlertsAt, &u.SOSAlertTestsAt, &u.SOSMonitor, &u.SOSMonitorName, &u.ExpertTips); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UserBrief is a minimal public identity for pickers/autocomplete: just enough
// to show and select a registered user, never their email or flags.
type UserBrief struct {
	ID          int64  `json:"id"`
	DisplayName string `json:"displayName"`
}

// SearchUsersByName finds up to limit non-blocked users whose display name
// contains q (case-insensitive), for the share autocomplete. Users without a
// display name are excluded (they have no public handle to match). excludeID
// drops one user (typically the requester) from the results. Prefix matches rank
// ahead of mid-string matches.
func (s *Store) SearchUsersByName(q string, excludeID int64, limit int) ([]UserBrief, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	like := "%" + strings.ToLower(q) + "%"
	prefix := strings.ToLower(q) + "%"
	rows, err := s.db.Query(`
		SELECT id, display_name FROM users
		WHERE blocked = 0
		  AND display_name IS NOT NULL AND display_name != ''
		  AND id != ?
		  AND LOWER(display_name) LIKE ?
		ORDER BY (LOWER(display_name) LIKE ?) DESC, display_name COLLATE NOCASE
		LIMIT ?`, excludeID, like, prefix, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserBrief
	for rows.Next() {
		var u UserBrief
		if err := rows.Scan(&u.ID, &u.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// SetSOSAlerts turns an account's #sos alert emails on or off.
func (s *Store) SetSOSAlerts(id int64, on bool) error {
	return s.setSOSAlertSetting(id, "alerts", on)
}

// SetSOSAlertTests chooses whether an account's #sos alert emails include
// test messages.
func (s *Store) SetSOSAlertTests(id int64, on bool) error {
	return s.setSOSAlertSetting(id, "tests", on)
}

// setSOSAlertSetting stores one #sos alert setting. A real change also stamps
// the account's *_at column and adds a sos_alert_changes row; re-saving the
// same value leaves both alone.
func (s *Store) setSOSAlertSetting(id int64, setting string, on bool) error {
	col, atCol := "sos_alerts", "sos_alerts_at"
	if setting == "tests" {
		col, atCol = "sos_alert_tests", "sos_alert_tests_at"
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE users SET `+col+` = ?, `+atCol+` = ? WHERE id = ? AND `+col+` <> ?`,
		boolInt(on), now, id, boolInt(on))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		if _, err := tx.Exec(`INSERT INTO sos_alert_changes (user_id, setting, value, changed_at)
			VALUES (?, ?, ?, ?)`, id, setting, boolInt(on), now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SOSAlertRecipients returns the accounts to email about a #sos alert: opted
// in, address verified, not blocked.
func (s *Store) SOSAlertRecipients() ([]User, error) {
	rows, err := s.db.Query(`
		SELECT id, email, COALESCE(display_name,''), sos_alert_tests FROM users
		WHERE sos_alerts = 1 AND email_verified = 1 AND blocked = 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u := User{SOSAlerts: true, EmailVerified: true}
		if err := rows.Scan(&u.ID, &u.Email, &u.DisplayName, &u.SOSAlertTests); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// SetDisplayName updates an account's public display name / callsign.
func (s *Store) SetDisplayName(id int64, name string) error {
	_, err := s.db.Exec(`UPDATE users SET display_name = ? WHERE id = ?`, nullStr(name), id)
	return err
}

// UpdatePassword replaces an account's password hash. Existing sessions stay
// valid (they aren't derived from the password); the caller decides whether to
// revoke them.
func (s *Store) UpdatePassword(id int64, passwordHash string) error {
	_, err := s.db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, id)
	return err
}

// UpdateEmail changes an account's email and resets its verified flag, so the new
// address must be confirmed. The email is lowercased and must be unique; returns
// ErrEmailTaken on a collision.
func (s *Store) UpdateEmail(id int64, newEmail string) error {
	newEmail = strings.ToLower(strings.TrimSpace(newEmail))
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE users SET email = ?, email_verified = 0 WHERE id = ?`, newEmail, id); err != nil {
		if isUniqueViolation(err) {
			return ErrEmailTaken
		}
		return err
	}
	// Tokens mailed to the old address must not vouch for the new one: a reset
	// completed with one marks the account's (new) email verified.
	for _, q := range []string{
		`DELETE FROM password_resets WHERE user_id = ?`,
		`DELETE FROM email_verifications WHERE user_id = ?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetUserAdmin grants or revokes an account's admin rights (admin action).
// Claiming is universal, so can_claim is no longer an admin-managed flag.
func (s *Store) SetUserAdmin(id int64, isAdmin bool) error {
	_, err := s.db.Exec(`UPDATE users SET is_admin = ? WHERE id = ?`, boolInt(isAdmin), id)
	return err
}

// SetUserBlocked suspends (blocked=true) or restores (blocked=false) an account.
// Blocking also invalidates the user's active sessions so access is cut
// immediately; call DeleteUserSessions from the caller for that.
func (s *Store) SetUserBlocked(id int64, blocked bool) error {
	if _, err := s.db.Exec(`UPDATE users SET blocked = ? WHERE id = ?`, boolInt(blocked), id); err != nil {
		return err
	}
	return s.loadSOSMonitors() // a blocked account leaves the #sos list
}

// DeleteUser permanently removes an account and its sessions (the sessions FK is
// ON DELETE CASCADE, but this deletes them explicitly so it works regardless of
// pragma state).
func (s *Store) DeleteUser(id int64) error {
	s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, id)
	s.db.Exec(`DELETE FROM node_notice_hides WHERE user_id = ?`, id)
	if _, err := s.db.Exec(`DELETE FROM users WHERE id = ?`, id); err != nil {
		return err
	}
	s.loadSOSMonitors()
	return nil
}

// DeleteUserAndReleaseNodes permanently removes an account and, for every node it
// verifiably owned, records ownerLabel as the node's previous owner (so the public
// page can show "previously owned by …") before the ownership claim is cascaded
// away. Deleting the user row cascades their claims, notes, private locations,
// location shares, and sessions (all FK ON DELETE CASCADE). Runs in one
// transaction so a node is never left both un-owned and un-stamped.
func (s *Store) DeleteUserAndReleaseNodes(id int64, ownerLabel string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // no-op after a successful Commit

	// Stamp every node this user verifiably owned, before the cascade drops the
	// claim rows. Pending claims are not ownership and are intentionally skipped.
	rows, err := tx.Query(`SELECT node_pubkey FROM node_claims WHERE user_id = ? AND status = 'verified'`, id)
	if err != nil {
		return err
	}
	var owned []string
	for rows.Next() {
		var pk string
		if err := rows.Scan(&pk); err != nil {
			rows.Close()
			return err
		}
		owned = append(owned, pk)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, pk := range owned {
		if _, err := tx.Exec(`UPDATE nodes SET prev_owner_name = ? WHERE pubkey = ?`, ownerLabel, pk); err != nil {
			return err
		}
	}

	// Explicit session delete (as DeleteUser does) plus the user row; the user's
	// claims/notes/locations/shares cascade off the users FK.
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM users WHERE id = ?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// The removed account may have held pending claims; refresh the ingest cache.
	s.loadPendingClaims()
	s.loadSOSMonitors() // nor may they stay on the #sos list
	return nil
}

// DeleteUserSessions removes all of a user's login sessions (used when blocking
// so existing logins stop working immediately).
func (s *Store) DeleteUserSessions(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

// DeleteOtherSessions signs a user out everywhere except the session whose
// token hash is keepHash (the caller's own).
func (s *Store) DeleteOtherSessions(userID int64, keepHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`, userID, keepHash)
	return err
}

// --- Sessions ---

// CreateSession stores a session row. tokenHash is the SHA-256 of the cookie
// token; csrf is the double-submit token. The session expires at ttl from now.
func (s *Store) CreateSession(tokenHash string, userID int64, csrf string, ttl time.Duration) error {
	now := time.Now().UTC()
	_, err := s.db.Exec(`
		INSERT INTO sessions (token_hash, user_id, csrf, created_at, expires_at, last_seen)
		VALUES (?,?,?,?,?,?)`,
		tokenHash, userID, csrf,
		now.Format(time.RFC3339Nano),
		now.Add(ttl).Format(time.RFC3339Nano),
		now.Format(time.RFC3339Nano))
	return err
}

// SessionUser resolves a session token hash to its (unexpired) session and user.
// ok is false when the token is unknown or expired; an expired session is
// deleted opportunistically. It also refreshes last_seen.
func (s *Store) SessionUser(tokenHash string) (Session, User, bool, error) {
	var sess Session
	err := s.db.QueryRow(`
		SELECT token_hash, user_id, csrf, created_at, expires_at, last_seen
		FROM sessions WHERE token_hash = ?`, tokenHash).
		Scan(&sess.TokenHash, &sess.UserID, &sess.CSRF, &sess.CreatedAt, &sess.ExpiresAt, &sess.LastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, User{}, false, nil
	}
	if err != nil {
		return Session{}, User{}, false, err
	}
	if exp, perr := time.Parse(time.RFC3339Nano, sess.ExpiresAt); perr == nil && time.Now().After(exp) {
		s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
		return Session{}, User{}, false, nil
	}
	user, ok, err := s.GetUserByID(sess.UserID)
	if err != nil || !ok {
		return Session{}, User{}, false, err
	}
	// A blocked account's sessions are void — drop this one and deny.
	if user.Blocked {
		s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
		return Session{}, User{}, false, nil
	}
	// Best-effort activity stamp; ignore errors (a read path shouldn't fail here).
	s.db.Exec(`UPDATE sessions SET last_seen = ? WHERE token_hash = ?`,
		time.Now().UTC().Format(time.RFC3339Nano), tokenHash)
	return sess, user, true, nil
}

// DeleteSession removes a single session (logout).
func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// PruneSessions deletes sessions whose expiry is before the given RFC3339 time.
func (s *Store) PruneSessions(before string) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at < ?`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// isUniqueViolation reports whether err is a SQLite UNIQUE constraint failure
// (used to map a duplicate email to ErrEmailTaken).
func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// SetExpertTips turns an account's expert tooltips on or off.
func (s *Store) SetExpertTips(id int64, on bool) error {
	_, err := s.db.Exec(`UPDATE users SET expert_tips = ? WHERE id = ?`, boolInt(on), id)
	return err
}
