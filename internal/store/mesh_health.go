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

// HealthFixedKeep is how long a "fixed" mark matters: past it, the repeat
// record (24 h) and the advert window (6 h) no longer hold anything from
// before the fix.
const HealthFixedKeep = 25 * time.Hour

// HealthFixed returns the devices an admin marked fixed in the last
// HealthFixedKeep, with when. From memory.
func (s *Store) HealthFixed(now time.Time) map[string]time.Time {
	s.healthFixedMu.RLock()
	defer s.healthFixedMu.RUnlock()
	out := make(map[string]time.Time, len(s.healthFixed))
	for pk, at := range s.healthFixed {
		if now.Sub(at) < HealthFixedKeep {
			out[pk] = at
		}
	}
	return out
}

// SetHealthFixed marks a device on the mesh health meter fixed at now (on),
// or takes the mark off. Marks past HealthFixedKeep are tidied away here.
func (s *Store) SetHealthFixed(pubkey string, on bool, userID int64, now time.Time) error {
	pubkey = strings.ToUpper(pubkey)
	stale := now.Add(-HealthFixedKeep).UTC().Format(time.RFC3339)
	if _, err := s.db.Exec(`DELETE FROM mesh_health_fixed WHERE fixed_at < ?`, stale); err != nil {
		return err
	}
	if on {
		if _, err := s.db.Exec(`INSERT INTO mesh_health_fixed (pubkey, fixed_at, user_id) VALUES (?,?,?)
			ON CONFLICT(pubkey) DO UPDATE SET fixed_at = excluded.fixed_at, user_id = excluded.user_id`,
			pubkey, now.UTC().Format(time.RFC3339), userID); err != nil {
			return err
		}
	} else if _, err := s.db.Exec(`DELETE FROM mesh_health_fixed WHERE pubkey = ?`, pubkey); err != nil {
		return err
	}
	s.healthFixedMu.Lock()
	for pk, at := range s.healthFixed {
		if now.Sub(at) >= HealthFixedKeep {
			delete(s.healthFixed, pk)
		}
	}
	if on {
		s.healthFixed[pubkey] = now.UTC().Truncate(time.Second)
	} else {
		delete(s.healthFixed, pubkey)
	}
	s.healthFixedMu.Unlock()
	return nil
}

// loadHealthFixed fills the cache at open (a handful of rows).
func (s *Store) loadHealthFixed() error {
	rows, err := s.db.Query(`SELECT pubkey, fixed_at FROM mesh_health_fixed`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[string]time.Time{}
	for rows.Next() {
		var pk, at string
		if err := rows.Scan(&pk, &at); err != nil {
			return err
		}
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			m[pk] = t
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.healthFixedMu.Lock()
	s.healthFixed = m
	s.healthFixedMu.Unlock()
	return nil
}
