package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A flood advert heard twice: same header + payload, different paths.
const (
	compactHead  = "11"                        // flood, advert
	compactBody  = "AABBCCDDEEFF"              // payload
	compactPathA = "02" + "0102"               // 2 hops, 1-byte hashes
	compactPathB = "83" + "A1A2A3B1B2B3C1C2C3" // 3 hops, 3-byte hashes
)

func TestSplitRawIsLossless(t *testing.T) {
	for _, raw := range []string{
		compactHead + compactPathA + compactBody,
		compactHead + compactPathB + compactBody,
		"11" + "00" + "DEADBEEF",                 // zero hops
		"13" + "01020304" + "41" + "AA" + "CAFE", // transport flood: 4 code bytes
		"11" + "00",                              // empty payload
		"15" + "42" + "aabbccdd" + "ff",          // lower case, 2 hops of 2 bytes
	} {
		head, path, body, ok := splitRaw(raw)
		if !ok {
			t.Fatalf("%s: did not split", raw)
		}
		got := fmt.Sprintf("%X%X%X", head, path, body)
		if got != strings.ToUpper(raw) {
			t.Errorf("%s: reassembled %s", raw, got)
		}
	}
	for _, raw := range []string{"", "1", "ZZ", "11", "1142", "13010203", "114201"} {
		if _, _, _, ok := splitRaw(raw); ok {
			t.Errorf("%q: should not split (not hex or too short)", raw)
		}
	}
}

// The view must give back every column exactly as it went in, and two hearings
// of one packet must share a single obs_packets row.
func TestCompactRecordRoundTrip(t *testing.T) {
	st := testStore(t)
	snr := 7.25
	rows := []obsRow{
		{MessageHash: "H1", RawHex: compactHead + compactPathA + compactBody, RouteType: "Flood", PayloadType: "Advert",
			PathHops: 2, ObserverID: "OBS-A", Region: sql.NullString{String: "YVR", Valid: true}, SNR: snr, RSSI: -101.0,
			ReceivedAt: "2026-12-01T00:00:00.123456789Z"},
		{MessageHash: "H1", RawHex: compactHead + compactPathB + compactBody, RouteType: "Flood", PayloadType: "Advert",
			PathHops: 3, ObserverID: "OBS-B", ReceivedAt: "2026-12-01T00:00:01Z"},
		{MessageHash: "H2", RawHex: "not-hex", RouteType: "Flood", PayloadType: "GroupText", ReceivedAt: "2026-12-01T00:00:02Z"},
	}
	for _, r := range rows {
		if err := insertCompactObs(st.db, r); err != nil {
			t.Fatal(err)
		}
	}
	var packets int
	st.db.QueryRow(`SELECT COUNT(*) FROM obs_packets`).Scan(&packets)
	if packets != 2 {
		t.Errorf("obs_packets = %d, want 2 (one shared by both hearings of H1)", packets)
	}
	q, err := st.db.Query(`SELECT message_hash, raw_hex, route_type, payload_type, path_hops,
		observer_id, region, snr, rssi, received_at FROM observations ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	i := 0
	for q.Next() {
		var hash, raw, rt, pt, at string
		var hops int
		var obs, region sql.NullString
		var gotSNR, gotRSSI sql.NullFloat64
		if err := q.Scan(&hash, &raw, &rt, &pt, &hops, &obs, &region, &gotSNR, &gotRSSI, &at); err != nil {
			t.Fatal(err)
		}
		w := rows[i]
		if hash != w.MessageHash || raw != w.RawHex || rt != w.RouteType || pt != w.PayloadType ||
			hops != w.PathHops || obs.String != w.ObserverID || obs.Valid != (w.ObserverID != "") ||
			region != w.Region || at != w.ReceivedAt {
			t.Errorf("row %d came back as %s %s %s %s %d %v %v %s", i, hash, raw, rt, pt, hops, obs, region, at)
		}
		if (w.SNR == nil) == gotSNR.Valid || (w.SNR != nil && gotSNR.Float64 != w.SNR.(float64)) {
			t.Errorf("row %d snr %v, want %v", i, gotSNR, w.SNR)
		}
		i++
	}
	if i != len(rows) {
		t.Fatalf("got %d rows, want %d", i, len(rows))
	}
}

// An existing database with the original wide table converts on Open: same ids,
// same column values, AUTOINCREMENT keeps counting from where it was.
func TestLegacyObservationsConvertOnOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		CREATE TABLE observations (
			id INTEGER PRIMARY KEY AUTOINCREMENT, message_hash TEXT NOT NULL, raw_hex TEXT NOT NULL,
			route_type TEXT NOT NULL, payload_type TEXT NOT NULL, path_hops INTEGER NOT NULL DEFAULT 0,
			observer_id TEXT, region TEXT, snr REAL, rssi REAL, received_at TEXT NOT NULL);
		CREATE INDEX idx_obs_hash ON observations(message_hash);
		CREATE INDEX idx_obs_received ON observations(received_at DESC);`); err != nil {
		t.Fatal(err)
	}
	type legacy struct {
		id                int64
		hash, raw, rt, pt string
		hops              int
		obs, region       any
		snr, rssi         any
		at                string
	}
	in := []legacy{
		{5, "H1", compactHead + compactPathA + compactBody, "Flood", "Advert", 2, "OBS-A", "YVR", 1.5, -90.0, "2026-12-01T00:00:00Z"},
		{9, "H1", strings.ToLower(compactHead + compactPathB + compactBody), "Flood", "Advert", 3, "OBS-B", nil, nil, nil, "2026-12-01T00:00:01Z"},
		{12, "H2", "OLD0", "Flood", "GroupText", 0, nil, nil, nil, nil, "2026-12-01T00:00:02Z"},
	}
	for _, r := range in {
		if _, err := db.Exec(`INSERT INTO observations VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			r.id, r.hash, r.raw, r.rt, r.pt, r.hops, r.obs, r.region, r.snr, r.rssi, r.at); err != nil {
			t.Fatal(err)
		}
	}
	// A deleted newest row: AUTOINCREMENT must never hand 13 out again.
	db.Exec(`INSERT INTO observations (id, message_hash, raw_hex, route_type, payload_type, received_at)
		VALUES (13, 'X', '00', 'Flood', 'Ack', '2026-12-01T00:00:03Z')`)
	db.Exec(`DELETE FROM observations WHERE id = 13`)
	db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if typ := objectType(st.db, "observations"); typ != "view" {
		t.Fatalf("observations is a %q after Open, want view", typ)
	}
	rows, err := st.db.Query(`SELECT id, message_hash, raw_hex, route_type, payload_type, path_hops,
		observer_id, region, snr, rssi, received_at FROM observations ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	i := 0
	for rows.Next() {
		var r legacy
		var obs, region sql.NullString
		var snr, rssi sql.NullFloat64
		if err := rows.Scan(&r.id, &r.hash, &r.raw, &r.rt, &r.pt, &r.hops, &obs, &region, &snr, &rssi, &r.at); err != nil {
			t.Fatal(err)
		}
		w := in[i]
		if r.id != w.id || r.hash != w.hash || !strings.EqualFold(r.raw, w.raw) || r.rt != w.rt || r.pt != w.pt ||
			r.hops != w.hops || r.at != w.at || obs.Valid != (w.obs != nil) || region.Valid != (w.region != nil) ||
			snr.Valid != (w.snr != nil) {
			t.Errorf("row %d: got %+v %v %v %v", i, r, obs, region, snr)
		}
		i++
	}
	rows.Close()
	if i != len(in) {
		t.Fatalf("got %d rows, want %d", i, len(in))
	}
	if n := st.obsCount.Load(); n != 3 {
		t.Errorf("count = %d, want 3", n)
	}
	var seq int64
	st.db.QueryRow(`SELECT seq FROM sqlite_sequence WHERE name = 'obs'`).Scan(&seq)
	if seq != 13 {
		t.Errorf("obs sequence = %d, want 13 (carried over)", seq)
	}
	var packets int
	st.db.QueryRow(`SELECT COUNT(*) FROM obs_packets`).Scan(&packets)
	if packets != 2 {
		t.Errorf("obs_packets = %d, want 2 (H1's two hearings share one)", packets)
	}
	if objectType(st.db, "observations_legacy") != "" {
		t.Error("legacy table left behind")
	}
}

func TestPruneCollectsUnusedPackets(t *testing.T) {
	st := testStore(t)
	add := func(hash, path, at string) {
		if err := insertCompactObs(st.db, obsRow{MessageHash: hash, RawHex: compactHead + path + hash + "00",
			RouteType: "Flood", PayloadType: "Advert", ReceivedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	add("A1", compactPathA, "2026-11-01T00:00:00Z")
	add("A1", compactPathB, "2026-11-01T00:00:01Z")
	add("B2", compactPathA, "2026-11-01T00:00:02Z")
	add("C3", compactPathA, "2026-12-01T00:00:00Z")
	st.RecountObservations()
	n, err := st.PruneObservationsBefore(context.Background(), "2026-11-15T00:00:00Z")
	if err != nil || n != 3 {
		t.Fatalf("pruned %d (%v), want 3", n, err)
	}
	var packets int
	st.db.QueryRow(`SELECT COUNT(*) FROM obs_packets`).Scan(&packets)
	if packets != 1 {
		t.Errorf("obs_packets = %d after prune, want 1 (C3 only)", packets)
	}
	var raw string
	st.db.QueryRow(`SELECT raw_hex FROM observations`).Scan(&raw)
	if raw != compactHead+compactPathA+"C300" {
		t.Errorf("surviving row reads back %s", raw)
	}
}

func TestRepointObserverKey(t *testing.T) {
	st := testStore(t)
	at := time.Now().UTC().Format(time.RFC3339Nano)
	for _, o := range []string{"old-name", "PUBKEY", "old-name"} {
		insertCompactObs(st.db, obsRow{MessageHash: "H", RawHex: compactHead + compactPathA + compactBody,
			RouteType: "Flood", PayloadType: "Advert", ObserverID: o, ReceivedAt: at})
	}
	if err := repointObserverKey(st.db, "old-name", "PUBKEY"); err != nil {
		t.Fatal(err)
	}
	var n int
	st.db.QueryRow(`SELECT COUNT(*) FROM observations WHERE observer_id = 'PUBKEY'`).Scan(&n)
	if n != 3 {
		t.Errorf("%d rows under PUBKEY, want 3", n)
	}
	// Plain rename when the new key has no rows yet.
	if err := repointObserverKey(st.db, "PUBKEY", "NEWKEY"); err != nil {
		t.Fatal(err)
	}
	st.db.QueryRow(`SELECT COUNT(*) FROM observations WHERE observer_id = 'NEWKEY'`).Scan(&n)
	if n != 3 {
		t.Errorf("%d rows under NEWKEY, want 3", n)
	}
}
