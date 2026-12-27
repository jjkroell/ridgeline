package store

import (
	"path/filepath"
	"testing"
	"time"
)

func nodeFirstSeen(t *testing.T, st *Store, pubkey string) string {
	t.Helper()
	var fs string
	if err := st.db.QueryRow(`SELECT first_seen FROM nodes WHERE pubkey = ?`, pubkey).Scan(&fs); err != nil {
		t.Fatal(err)
	}
	return fs
}

// TestFirstSeenSurvivesRetention: a node pruned for going silent keeps its
// original first-seen date when its next advert brings it back; before the
// ledger the returning node read as first seen "now".
func TestFirstSeenSurvivesRetention(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "fs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	p1, raw1 := signedFloodAdvert(t, 1_790_000_000, 0x80)
	pk := p1.Advert.PublicKey
	first := time.Now().UTC().Add(-60 * 24 * time.Hour)
	if err := st.Record(Observation{Packet: p1, RawHex: raw1, ObserverID: "a", ReceivedAt: first}); err != nil {
		t.Fatal(err)
	}
	want := nodeFirstSeen(t, st, pk)

	if _, err := st.PurgeTargets(nil, nil, []string{pk}); err != nil { // retention
		t.Fatal(err)
	}
	p2, raw2 := signedFloodAdvert(t, 1_795_000_000, 0x80)
	if err := st.Record(Observation{Packet: p2, RawHex: raw2, ObserverID: "a", ReceivedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if got := nodeFirstSeen(t, st, pk); got != want {
		t.Fatalf("first_seen after return = %s, want original %s", got, want)
	}
}

// TestFirstSeenForgottenOnScrub: a deliberate scrub forgets the node entirely,
// so if it is heard again it starts fresh.
func TestFirstSeenForgottenOnScrub(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "fs2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	p1, raw1 := signedFloodAdvert(t, 1_790_000_000, 0x80)
	pk := p1.Advert.PublicKey
	if err := st.Record(Observation{Packet: p1, RawHex: raw1, ObserverID: "a",
		ReceivedAt: time.Now().UTC().Add(-60 * 24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ScrubNodes(nil, nil, []string{pk}); err != nil {
		t.Fatal(err)
	}
	var n int
	st.db.QueryRow(`SELECT COUNT(*) FROM node_first_seen WHERE pubkey = ?`, pk).Scan(&n)
	if n != 0 {
		t.Fatalf("ledger still holds a scrubbed node")
	}
	now := time.Now().UTC()
	p2, raw2 := signedFloodAdvert(t, 1_795_000_000, 0x80)
	if err := st.Record(Observation{Packet: p2, RawHex: raw2, ObserverID: "a", ReceivedAt: now}); err != nil {
		t.Fatal(err)
	}
	if got := nodeFirstSeen(t, st, pk); got != now.Format(time.RFC3339Nano) {
		t.Fatalf("first_seen after scrub + return = %s, want %s", got, now.Format(time.RFC3339Nano))
	}
}

// TestFirstSeenSeededFromClaim: on open, a node whose first_seen was already
// reset by retention is moved back to its earliest claim, since a claim can only
// be made on a node that existed.
func TestFirstSeenSeededFromClaim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fs3.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p, raw := signedFloodAdvert(t, 1_790_000_000, 0x80)
	pk := p.Advert.PublicKey
	if err := st.Record(Observation{Packet: p, RawHex: raw, ObserverID: "a", ReceivedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	u, err := st.CreateUser("a@example.com", "x", "A")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateVerifiedClaim(pk, u.ID); err != nil {
		t.Fatal(err)
	}
	claimAt := time.Now().UTC().Add(-90 * 24 * time.Hour).Format(time.RFC3339Nano)
	st.db.Exec(`UPDATE node_claims SET created_at = ? WHERE node_pubkey = ?`, claimAt, pk)
	st.Close()

	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got := nodeFirstSeen(t, st, pk); got != claimAt {
		t.Fatalf("first_seen = %s, want claim date %s", got, claimAt)
	}
}
