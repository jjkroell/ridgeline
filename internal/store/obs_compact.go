package store

// Compact observation storage.
//
// Every packet is heard by ~30 observers, and the original layout stored one
// full row per hearing: the whole raw packet as hex, the observer's 64-char
// public key, and type names as text, ~296 bytes a row. On prod that reached
// 14M rows / 5.8 GB for 450k distinct packets and no longer fit the VM's page
// cache. What actually differs between two hearings of one packet is small:
// the PATH (which repeaters relayed it, ~15 bytes), the observer, signal
// figures, and the time. Header and payload are the same for every observer.
//
// So the data now lives in three tables:
//
//	obs_packets   header + payload bytes, route/payload type: once per packet
//	obs_observers observer key → small integer
//	obs           one row per hearing: packet ref, path bytes, observer ref,
//	              region, SNR, RSSI, received_at (still RFC3339 text, so every
//	              existing range comparison and idx_obs_received keep working)
//
// and `observations` is a VIEW that rebuilds the original columns exactly:
// raw_hex = hex(head) || hex(path) || hex(body), the bytes in the original
// order, so reads are unchanged. The split is lossless by construction (the
// three parts are slices of the original bytes); hex comes back upper-case,
// which every consumer already normalises to (decoders accept either case, the
// API upper-cases). A raw string that is not hex, or whose framing is too short
// to split, is kept verbatim in obs.raw_hex instead.
//
// Writes: the app writes obs/obs_packets directly (Record, the deletes, the
// observer-key rewrite). INSTEAD OF triggers on the view keep a plain
// INSERT/DELETE/UPDATE-observer_id against `observations` working for tests and
// one-off tools; triggered inserts store the raw verbatim (not compacted), and
// an UPDATE through the view can change everything except the packet itself
// (hash, raw, route/payload type). The view and triggers are dropped and
// recreated on every Open, so a change here reaches converted databases.
// ⚠ A DELETE through the view reports 0 rows affected (SQLite does not count
// INSTEAD OF trigger work), so code that needs the count must target obs.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"time"
)

const obsCompactTables = `
CREATE TABLE IF NOT EXISTS obs_observers (
	id  INTEGER PRIMARY KEY,
	key TEXT UNIQUE
);
INSERT OR IGNORE INTO obs_observers (id, key) VALUES (0, NULL);

CREATE TABLE IF NOT EXISTS obs_packets (
	id           INTEGER PRIMARY KEY,
	message_hash TEXT NOT NULL,
	route_type   TEXT NOT NULL,
	payload_type TEXT NOT NULL,
	head         BLOB NOT NULL, -- header byte (+ transport codes)
	body         BLOB NOT NULL  -- payload
);
CREATE INDEX IF NOT EXISTS idx_obs_packets_hash ON obs_packets(message_hash);

CREATE TABLE IF NOT EXISTS obs (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	message_hash TEXT NOT NULL,
	packet_id    INTEGER NOT NULL,
	path         BLOB NOT NULL DEFAULT X'', -- path-length byte + path hashes
	path_hops    INTEGER NOT NULL DEFAULT 0,
	observer_ref INTEGER NOT NULL DEFAULT 0,
	region       TEXT,
	snr          REAL,
	rssi         REAL,
	received_at  TEXT NOT NULL,
	raw_hex      TEXT -- verbatim raw, only when it could not be split
);
`

// Built after a bulk load (faster than maintaining them row by row). Same
// names the original table's indexes had, which plan tests look for.
const obsCompactIndexes = `
CREATE INDEX IF NOT EXISTS idx_obs_hash ON obs(message_hash);
CREATE INDEX IF NOT EXISTS idx_obs_received ON obs(received_at DESC);
`

const obsCompactView = `
DROP VIEW IF EXISTS observations;
CREATE VIEW observations AS
SELECT o.id           AS id,
       o.message_hash AS message_hash,
       COALESCE(o.raw_hex, hex(p.head) || hex(o.path) || hex(p.body)) AS raw_hex,
       p.route_type   AS route_type,
       p.payload_type AS payload_type,
       o.path_hops    AS path_hops,
       k.key          AS observer_id,
       o.region       AS region,
       o.snr          AS snr,
       o.rssi         AS rssi,
       o.received_at  AS received_at
FROM obs o
JOIN obs_packets   p ON p.id = o.packet_id
JOIN obs_observers k ON k.id = o.observer_ref;

CREATE TRIGGER observations_insert INSTEAD OF INSERT ON observations
BEGIN
	INSERT OR IGNORE INTO obs_observers (key)
		SELECT NEW.observer_id WHERE NEW.observer_id IS NOT NULL;
	INSERT INTO obs_packets (message_hash, route_type, payload_type, head, body)
		SELECT NEW.message_hash, NEW.route_type, NEW.payload_type, X'', X''
		WHERE NOT EXISTS (SELECT 1 FROM obs_packets
			WHERE message_hash = NEW.message_hash AND route_type = NEW.route_type
			  AND payload_type = NEW.payload_type AND head = X'' AND body = X'');
	INSERT INTO obs (id, message_hash, packet_id, path, path_hops, observer_ref,
	                 region, snr, rssi, received_at, raw_hex)
	VALUES (NEW.id, NEW.message_hash,
		(SELECT id FROM obs_packets
			WHERE message_hash = NEW.message_hash AND route_type = NEW.route_type
			  AND payload_type = NEW.payload_type AND head = X'' AND body = X''
			LIMIT 1),
		X'', COALESCE(NEW.path_hops, 0),
		COALESCE((SELECT id FROM obs_observers WHERE key = NEW.observer_id), 0),
		NEW.region, NEW.snr, NEW.rssi, NEW.received_at, NEW.raw_hex);
END;

CREATE TRIGGER observations_delete INSTEAD OF DELETE ON observations
BEGIN
	DELETE FROM obs WHERE id = OLD.id;
END;

CREATE TRIGGER observations_update INSTEAD OF UPDATE ON observations
BEGIN
	INSERT OR IGNORE INTO obs_observers (key)
		SELECT NEW.observer_id WHERE NEW.observer_id IS NOT NULL;
	UPDATE obs SET
		id           = NEW.id,
		path_hops    = NEW.path_hops,
		observer_ref = COALESCE((SELECT id FROM obs_observers WHERE key = NEW.observer_id), 0),
		region       = NEW.region,
		snr          = NEW.snr,
		rssi         = NEW.rssi,
		received_at  = NEW.received_at
	WHERE id = OLD.id;
END;
`

// splitRaw cuts a raw packet into the part every observer shares (header +
// transport codes, and payload) and the part that is per-hearing (path-length
// byte + path). head||path||body is always exactly the original bytes. ok is
// false when the string is not hex or too short to frame.
func splitRaw(rawHex string) (head, path, body []byte, ok bool) {
	b, err := hex.DecodeString(rawHex)
	if err != nil || len(b) < 2 {
		return nil, nil, nil, false
	}
	off := 1
	if rt := b[0] & 0x03; rt == 0 || rt == 3 { // transport flood / direct
		off += 4
	}
	if len(b) < off+1 {
		return nil, nil, nil, false
	}
	pl := b[off]
	pathBytes := int(pl&0x3F) * (int(pl>>6) + 1)
	end := off + 1 + pathBytes
	if len(b) < end {
		return nil, nil, nil, false
	}
	return b[:off], b[off:end], b[end:], true
}

// obsWriter resolves the packet and observer references for new obs rows. It
// keeps no state between calls except prepared lookups, so it is safe after
// any delete or key rewrite.
type obsRow struct {
	ID          int64 // 0 = assign
	MessageHash string
	RawHex      string
	RouteType   string
	PayloadType string
	PathHops    int
	ObserverID  string // "" = none
	Region      sql.NullString
	SNR, RSSI   any
	ReceivedAt  string
}

type execQuerier interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
	Query(query string, args ...any) (*sql.Rows, error)
}

// observerRef returns the small integer for an observer key, creating it.
func observerRef(q execQuerier, key string) (int64, error) {
	if key == "" {
		return 0, nil
	}
	var id int64
	err := q.QueryRow(`SELECT id FROM obs_observers WHERE key = ?`, key).Scan(&id)
	if err == nil {
		return id, nil
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	res, err := q.Exec(`INSERT INTO obs_observers (key) VALUES (?)`, key)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// packetRef returns the obs_packets id holding exactly these shared bytes,
// creating it. Rows sharing a message hash are few (normally one).
func packetRef(q execQuerier, hash, rt, pt string, head, body []byte) (int64, error) {
	rows, err := q.Query(`SELECT id, head, body FROM obs_packets
		WHERE message_hash = ? AND route_type = ? AND payload_type = ?`, hash, rt, pt)
	if err != nil {
		return 0, err
	}
	var found int64
	for rows.Next() {
		var id int64
		var h, b []byte
		if err := rows.Scan(&id, &h, &b); err != nil {
			rows.Close()
			return 0, err
		}
		if found == 0 && bytes.Equal(h, head) && bytes.Equal(b, body) {
			found = id
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if found != 0 {
		return found, nil
	}
	res, err := q.Exec(`INSERT INTO obs_packets (message_hash, route_type, payload_type, head, body)
		VALUES (?,?,?,?,?)`, hash, rt, pt, nonNil(head), nonNil(body))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func nonNil(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

// insertObs stores one hearing in compact form.
func insertCompactObs(q execQuerier, r obsRow) error {
	head, path, body, ok := splitRaw(r.RawHex)
	var verbatim any
	if !ok {
		head, path, body = nil, nil, nil
		verbatim = r.RawHex
	}
	pid, err := packetRef(q, r.MessageHash, r.RouteType, r.PayloadType, head, body)
	if err != nil {
		return fmt.Errorf("packet ref: %w", err)
	}
	oref, err := observerRef(q, r.ObserverID)
	if err != nil {
		return fmt.Errorf("observer ref: %w", err)
	}
	var id any
	if r.ID != 0 {
		id = r.ID
	}
	_, err = q.Exec(`INSERT INTO obs (id, message_hash, packet_id, path, path_hops, observer_ref,
		region, snr, rssi, received_at, raw_hex) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		id, r.MessageHash, pid, nonNil(path), r.PathHops, oref,
		r.Region, r.SNR, r.RSSI, r.ReceivedAt, verbatim)
	return err
}

func objectType(db *sql.DB, name string) string {
	var t string
	db.QueryRow(`SELECT type FROM sqlite_schema WHERE name = ?`, name).Scan(&t)
	return t
}

// ensureCompactObservations brings any database to the compact layout: a new
// one gets it directly; one still holding the original observations TABLE is
// converted in place (resumable: an interrupted run restarts from the intact
// legacy table).
func ensureCompactObservations(db *sql.DB) error {
	switch {
	case objectType(db, "observations") == "table" || objectType(db, "observations_legacy") == "table":
		if err := migrateLegacyObservations(db); err != nil {
			return fmt.Errorf("compact observations: %w", err)
		}
	}
	for _, stmt := range []string{obsCompactTables, obsCompactIndexes, obsCompactView} {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

// migrateLegacyObservations converts the original one-wide-row-per-hearing
// table, keeping every id (so anything that remembers an observation id, and
// AUTOINCREMENT's never-reuse promise, still holds).
func migrateLegacyObservations(db *sql.DB) error {
	start := time.Now()
	if objectType(db, "observations") == "table" {
		// Drop the legacy indexes first: the conversion reads by rowid only,
		// and their names are reused on the new table.
		for _, s := range []string{
			`DROP INDEX IF EXISTS idx_obs_hash`,
			`DROP INDEX IF EXISTS idx_obs_received`,
			`ALTER TABLE observations RENAME TO observations_legacy`,
		} {
			if _, err := db.Exec(s); err != nil {
				return fmt.Errorf("%s: %w", s, err)
			}
		}
	}
	// A previous attempt may have died part-way: start the new tables afresh.
	for _, s := range []string{
		`DROP VIEW IF EXISTS observations`,
		`DROP TABLE IF EXISTS obs`,
		`DROP TABLE IF EXISTS obs_packets`,
		`DROP TABLE IF EXISTS obs_observers`,
		`DELETE FROM sqlite_sequence WHERE name = 'obs'`,
	} {
		if _, err := db.Exec(s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	if _, err := db.Exec(obsCompactTables); err != nil {
		return err
	}
	var total int64
	db.QueryRow(`SELECT COUNT(*) FROM observations_legacy`).Scan(&total)
	slog.Info("compacting observations: converting the original table", "rows", total)

	type pkt struct {
		id         int64
		rt, pt     string
		head, body []byte
	}
	packets := map[string][]pkt{}
	observers := map[string]int64{}
	var nextPacket, nextObserver int64 = 1, 1

	const batch = 20000
	var lastID, done int64
	lastLog := time.Now()
	for {
		rows, err := db.Query(`SELECT id, message_hash, raw_hex, route_type, payload_type,
			path_hops, COALESCE(observer_id,''), region, snr, rssi, received_at
			FROM observations_legacy WHERE id > ? ORDER BY id LIMIT ?`, lastID, batch)
		if err != nil {
			return err
		}
		var buf []obsRow
		for rows.Next() {
			var r obsRow
			var snr, rssi sql.NullFloat64
			if err := rows.Scan(&r.ID, &r.MessageHash, &r.RawHex, &r.RouteType, &r.PayloadType,
				&r.PathHops, &r.ObserverID, &r.Region, &snr, &rssi, &r.ReceivedAt); err != nil {
				rows.Close()
				return err
			}
			if snr.Valid {
				r.SNR = snr.Float64
			}
			if rssi.Valid {
				r.RSSI = rssi.Float64
			}
			buf = append(buf, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(buf) == 0 {
			break
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		insPkt, _ := tx.Prepare(`INSERT INTO obs_packets (id, message_hash, route_type, payload_type, head, body) VALUES (?,?,?,?,?,?)`)
		insObsr, _ := tx.Prepare(`INSERT INTO obs_observers (id, key) VALUES (?,?)`)
		insObs, err := tx.Prepare(`INSERT INTO obs (id, message_hash, packet_id, path, path_hops, observer_ref,
			region, snr, rssi, received_at, raw_hex) VALUES (?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			tx.Rollback()
			return err
		}
		for _, r := range buf {
			head, path, body, ok := splitRaw(r.RawHex)
			var verbatim any
			if !ok {
				head, path, body = []byte{}, []byte{}, []byte{}
				verbatim = r.RawHex
			}
			var pid int64
			for _, p := range packets[r.MessageHash] {
				if p.rt == r.RouteType && p.pt == r.PayloadType &&
					bytes.Equal(p.head, head) && bytes.Equal(p.body, body) {
					pid = p.id
					break
				}
			}
			if pid == 0 {
				pid = nextPacket
				nextPacket++
				if _, err := insPkt.Exec(pid, r.MessageHash, r.RouteType, r.PayloadType, nonNil(head), nonNil(body)); err != nil {
					tx.Rollback()
					return fmt.Errorf("insert packet: %w", err)
				}
				packets[r.MessageHash] = append(packets[r.MessageHash],
					pkt{pid, r.RouteType, r.PayloadType, bytes.Clone(head), bytes.Clone(body)})
			}
			var oref int64
			if r.ObserverID != "" {
				var seen bool
				if oref, seen = observers[r.ObserverID]; !seen {
					oref = nextObserver
					nextObserver++
					if _, err := insObsr.Exec(oref, r.ObserverID); err != nil {
						tx.Rollback()
						return fmt.Errorf("insert observer: %w", err)
					}
					observers[r.ObserverID] = oref
				}
			}
			if _, err := insObs.Exec(r.ID, r.MessageHash, pid, nonNil(path), r.PathHops, oref,
				r.Region, r.SNR, r.RSSI, r.ReceivedAt, verbatim); err != nil {
				tx.Rollback()
				return fmt.Errorf("insert obs %d: %w", r.ID, err)
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		lastID = buf[len(buf)-1].ID
		done += int64(len(buf))
		if time.Since(lastLog) > 15*time.Second {
			slog.Info("compacting observations", "done", done, "of", total)
			lastLog = time.Now()
		}
	}

	// Carry AUTOINCREMENT's high-water mark so no id is ever handed out twice.
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, s := range []string{
		`DELETE FROM sqlite_sequence WHERE name = 'obs'`,
		`INSERT INTO sqlite_sequence (name, seq) SELECT 'obs', MAX(seq) FROM sqlite_sequence
			WHERE name IN ('observations', 'observations_legacy')`,
		`DROP TABLE observations_legacy`,
		`DELETE FROM sqlite_sequence WHERE name IN ('observations', 'observations_legacy')`,
	} {
		if _, err := tx.Exec(s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	slog.Info("compacting observations: building indexes")
	if _, err := db.Exec(obsCompactIndexes); err != nil {
		return err
	}
	slog.Info("compacting observations: done", "rows", done, "packets", nextPacket-1,
		"observers", nextObserver-1, "took", time.Since(start).Round(time.Second))
	return nil
}

// gcObsPackets removes packet rows no hearing refers to any more, after
// retention has pruned the oldest hearings. Only packets older than the oldest
// surviving hearing's packet are candidates, so each pass touches roughly what
// retention just freed. Returns rows removed.
func (s *Store) gcObsPackets(limit int) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM obs_packets WHERE id IN (
		SELECT p.id FROM obs_packets p
		WHERE p.id < COALESCE((SELECT packet_id FROM obs ORDER BY id LIMIT 1), 0)
		  AND NOT EXISTS (SELECT 1 FROM obs o WHERE o.message_hash = p.message_hash AND o.packet_id = p.id)
		LIMIT ?)`, limit)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// repointObserverKey moves every hearing recorded under observer key from to
// key to. Usually a rename of the one obs_observers row (O(1), no obs rows
// touched); only when to already has hearings of its own are rows repointed.
func repointObserverKey(q execQuerier, from, to string) error {
	if from == to || from == "" {
		return nil
	}
	var fromID, toID int64
	if err := q.QueryRow(`SELECT id FROM obs_observers WHERE key = ?`, from).Scan(&fromID); err == sql.ErrNoRows {
		return nil
	} else if err != nil {
		return err
	}
	err := q.QueryRow(`SELECT id FROM obs_observers WHERE key = ?`, to).Scan(&toID)
	if err == sql.ErrNoRows {
		_, err = q.Exec(`UPDATE obs_observers SET key = ? WHERE id = ?`, to, fromID)
		return err
	}
	if err != nil {
		return err
	}
	if _, err := q.Exec(`UPDATE obs SET observer_ref = ? WHERE observer_ref = ?`, toID, fromID); err != nil {
		return err
	}
	_, err = q.Exec(`DELETE FROM obs_observers WHERE id = ?`, fromID)
	return err
}

// gcPacketsAfterPrune drops packet rows the prune left unreferenced, in small
// locked batches like the prune itself. Best effort: a leftover row costs a few
// dozen bytes and the next day's pass picks it up.
func (s *Store) gcPacketsAfterPrune(ctx context.Context) {
	for ctx.Err() == nil {
		s.mu.Lock()
		n, err := s.gcObsPackets(2000)
		s.mu.Unlock()
		if err != nil {
			slog.Warn("observation packet gc", "err", err)
			return
		}
		if n < 2000 {
			return
		}
		time.Sleep(prunePause)
	}
}
