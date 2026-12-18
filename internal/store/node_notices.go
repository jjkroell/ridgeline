package store

import (
	"sort"
	"strings"
	"time"
)

// NodeNoticeRepeating: the node's advert is being re-sent with identical bytes
// (see analytics.RepeatTracker), usually a reboot loop.
const NodeNoticeRepeating = "repeating"

// NodeNotice is a marker an admin put on a node so it shows on every map with
// an explanation. It stays until an admin takes it off.
type NodeNotice struct {
	PublicKey string `json:"publicKey"`
	Kind      string `json:"kind"`
	Hash      string `json:"hash,omitempty"`
	SetAt     string `json:"setAt"`
	UserID    int64  `json:"-"`
}

// NodeNotices returns every notice, newest first, from memory.
func (s *Store) NodeNotices() []NodeNotice {
	s.noticeMu.RLock()
	out := make([]NodeNotice, 0, len(s.notices))
	for _, n := range s.notices {
		out = append(out, n)
	}
	s.noticeMu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].SetAt != out[j].SetAt {
			return out[i].SetAt > out[j].SetAt
		}
		return out[i].PublicKey < out[j].PublicKey
	})
	return out
}

// NodeNoticeFor returns the notice on one node, if any.
func (s *Store) NodeNoticeFor(pubkey string) (NodeNotice, bool) {
	s.noticeMu.RLock()
	defer s.noticeMu.RUnlock()
	n, ok := s.notices[strings.ToUpper(pubkey)]
	return n, ok
}

// SetNodeNotice puts a notice on a node, replacing any it had.
func (s *Store) SetNodeNotice(pubkey, kind, hash string, userID int64, now time.Time) (NodeNotice, error) {
	n := NodeNotice{PublicKey: strings.ToUpper(pubkey), Kind: kind, Hash: strings.ToUpper(hash),
		SetAt: now.UTC().Format(time.RFC3339), UserID: userID}
	if _, err := s.db.Exec(`INSERT INTO node_notices (pubkey, kind, hash, set_at, user_id) VALUES (?,?,?,?,?)
		ON CONFLICT(pubkey) DO UPDATE SET kind = excluded.kind, hash = excluded.hash,
			set_at = excluded.set_at, user_id = excluded.user_id`,
		n.PublicKey, n.Kind, n.Hash, n.SetAt, n.UserID); err != nil {
		return NodeNotice{}, err
	}
	s.noticeMu.Lock()
	s.notices[n.PublicKey] = n
	s.noticeMu.Unlock()
	return n, nil
}

// ClearNodeNotice takes a node's notice off. No error if it had none.
func (s *Store) ClearNodeNotice(pubkey string) error {
	pubkey = strings.ToUpper(pubkey)
	if _, err := s.db.Exec(`DELETE FROM node_notices WHERE pubkey = ?`, pubkey); err != nil {
		return err
	}
	s.noticeMu.Lock()
	delete(s.notices, pubkey)
	s.noticeMu.Unlock()
	return nil
}

// loadNodeNotices fills the cache at open (a handful of rows).
func (s *Store) loadNodeNotices() error {
	rows, err := s.db.Query(`SELECT pubkey, kind, hash, set_at, user_id FROM node_notices`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[string]NodeNotice{}
	for rows.Next() {
		var n NodeNotice
		if err := rows.Scan(&n.PublicKey, &n.Kind, &n.Hash, &n.SetAt, &n.UserID); err != nil {
			return err
		}
		m[n.PublicKey] = n
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.noticeMu.Lock()
	s.notices = m
	s.noticeMu.Unlock()
	return nil
}
