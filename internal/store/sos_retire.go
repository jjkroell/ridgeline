package store

import (
	"encoding/hex"
	"errors"
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
)

// Ridgeline's #sos integration ends at 23:59 Pacific on Sunday 31 January
// 2027, whatever the admin switch says. BC has kept UTC-7 all year since
// November 2026 (tz labels it MST), so that is 06:59 UTC on 1 February. From then on:
//   - EmergencyEnabled is false for good and the switch can't turn it back on;
//   - #sos is no longer decoded, built in or discoverable (RetireSOS marks it
//     removed, so traffic on it never confirms it again and it can't be
//     restored); browsers that have it in their own channel list keep it, as
//     an ordinary channel they can remove;
//   - the account, admin and roster endpoints refuse with 410, the guide and
//     its old links (/sos, /mayday, /survey) go to the home page.
//
// The stored data (monitoring list, alert-email choices, resolved rings, the
// emergency-channel survey's answers) stays, unused, for SOSPurgeAfter, the
// same 45 days the mesh traffic is kept, and PurgeSOSData then deletes it.
// The What's new note announcing this ran from 16 December 2026.
var SOSRetireAt = time.Date(2027, time.February, 1, 6, 59, 0, 0, time.UTC)

// SOSPurgeAfter is how long after SOSRetireAt the stored #sos data is deleted.
const SOSPurgeAfter = 45 * 24 * time.Hour

// ErrSOSRetired is returned for any #sos change after SOSRetireAt.
var ErrSOSRetired = errors.New("Ridgeline's #sos integration has ended")

// SOSRetired reports whether the #sos integration has ended at now.
func SOSRetired(now time.Time) bool { return !now.Before(SOSRetireAt) }

// SOSPurgeDue reports whether the stored #sos data is due for deletion at now.
func SOSPurgeDue(now time.Time) bool { return !now.Before(SOSRetireAt.Add(SOSPurgeAfter)) }

// RetireSOS stops decoding #sos and takes it off the channel lists for good:
// it is stored as a removed channel (so discovery never confirms it again)
// and hidden from the admin's removed list. Idempotent; called once
// SOSRetired, at startup or when the moment passes.
func (s *Store) RetireSOS(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var wasPending bool
	_ = s.db.QueryRow(`SELECT status = 'pending' FROM channel_candidates WHERE name = ?`, SOSChannel).Scan(&wasPending)
	key := hex.EncodeToString(meshcore.DeriveHashtagKey(SOSChannel))
	if _, err := s.db.Exec(`
		INSERT INTO channel_candidates (name, source, status, key_hex, first_added)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET status = excluded.status`,
		SOSChannel, ChannelSourceConfig, ChannelRemoved, key, now.UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	s.chanMu.Lock()
	kept := s.confirmedChans[:0:0]
	for _, c := range s.confirmedChans {
		if c.Name != SOSChannel {
			kept = append(kept, c)
		}
	}
	s.confirmedChans = kept
	s.removedChans[SOSChannel] = true
	if wasPending && s.pendingChans > 0 {
		s.pendingChans--
	}
	s.chanMu.Unlock()
	meshcore.UnregisterChannel(SOSChannel)

	s.sosMu.Lock()
	s.sosLastAlert, s.sosAlerts = "", nil
	s.sosMu.Unlock()
	return nil
}

// PurgeSOSData deletes what the #sos integration stored: each account's
// alert-email and monitoring settings, their change history, the resolved map
// rings, the emergency-channel survey's answers (with its salt) and the admin
// switch. Idempotent and cheap (small tables, and only the users rows that
// still carry a setting are written); run once SOSPurgeDue.
func (s *Store) PurgeSOSData() (users int64, err error) {
	s.sosRosterMu.Lock()
	defer s.sosRosterMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE users SET sos_alerts = 0, sos_alert_tests = 0, sos_alerts_at = '',
		sos_alert_tests_at = '', sos_monitor = 0, sos_monitor_name = '', sos_monitor_at = ''
		WHERE sos_alerts != 0 OR sos_alert_tests != 0 OR sos_alerts_at != '' OR sos_alert_tests_at != ''
		   OR sos_monitor != 0 OR sos_monitor_name != '' OR sos_monitor_at != ''`)
	if err != nil {
		return 0, err
	}
	users, _ = res.RowsAffected()
	for _, q := range []string{
		`DELETE FROM sos_alert_changes`,
		`DELETE FROM sos_resolved`,
		`DELETE FROM survey_responses`,
		`DELETE FROM site_settings WHERE key IN ('emergency', 'survey_salt')`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.emergency.Store(false)
	s.sosMu.Lock()
	s.sosMonitors = nil
	s.sosResolved = map[string]string{}
	s.sosLastAlert, s.sosAlerts = "", nil
	s.sosMu.Unlock()
	return users, nil
}
