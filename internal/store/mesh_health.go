package store

import (
	"strings"
	"time"
)

// HealthNamed reports whether an admin confirmed that a device on the mesh
// health meter may be named publicly. From memory.
func (s *Store) HealthNamed(pubkey string) bool {
	s.healthNamedMu.RLock()
	defer s.healthNamedMu.RUnlock()
	_, ok := s.healthNamed[strings.ToUpper(pubkey)]
	return ok
}

// SetHealthNamed confirms (or withdraws) public naming of a device on the
// mesh health meter. It stays until withdrawn, so a device that comes back
// is named again without a fresh review.
func (s *Store) SetHealthNamed(pubkey string, on bool, userID int64, now time.Time) error {
	pubkey = strings.ToUpper(pubkey)
	if on {
		at := now.UTC().Format(time.RFC3339)
		if _, err := s.db.Exec(`INSERT INTO mesh_health_named (pubkey, named_at, user_id) VALUES (?,?,?)
			ON CONFLICT(pubkey) DO UPDATE SET named_at = excluded.named_at, user_id = excluded.user_id`,
			pubkey, at, userID); err != nil {
			return err
		}
		s.healthNamedMu.Lock()
		s.healthNamed[pubkey] = at
		s.healthNamedMu.Unlock()
		return nil
	}
	if _, err := s.db.Exec(`DELETE FROM mesh_health_named WHERE pubkey = ?`, pubkey); err != nil {
		return err
	}
	s.healthNamedMu.Lock()
	delete(s.healthNamed, pubkey)
	s.healthNamedMu.Unlock()
	return nil
}

// loadHealthNamed fills the cache at open (a handful of rows).
func (s *Store) loadHealthNamed() error {
	rows, err := s.db.Query(`SELECT pubkey, named_at FROM mesh_health_named`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var pk, at string
		if err := rows.Scan(&pk, &at); err != nil {
			return err
		}
		m[pk] = at
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.healthNamedMu.Lock()
	s.healthNamed = m
	s.healthNamedMu.Unlock()
	return nil
}
