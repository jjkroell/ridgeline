package store

import (
	"crypto/ed25519"
	"encoding/binary"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
)

// signedFloodAdvert builds a signature-valid flood advert from a fixed test key,
// stamped ts, with the given path-length byte (0x00 = 1-byte hashes, 0x80 =
// 3-byte, no hops). A different ts gives a different message hash, as on air.
func signedFloodAdvert(t *testing.T, ts uint32, pathLen byte) (*meshcore.Packet, string) {
	t.Helper()
	priv := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	pub := priv.Public().(ed25519.PublicKey)
	appData := append([]byte{0x82}, []byte("TX-TEST")...)
	tsb := make([]byte, 4)
	binary.LittleEndian.PutUint32(tsb, ts)
	sig := ed25519.Sign(priv, append(append(append([]byte{}, pub...), tsb...), appData...))
	payload := append(append(append(append([]byte{}, pub...), tsb...), sig...), appData...)
	raw := "11" + hex.EncodeToString([]byte{pathLen}) + hex.EncodeToString(payload)
	p, err := meshcore.DecodeHex(raw)
	if err != nil || p.Advert == nil || !p.Advert.SignatureValid {
		t.Fatalf("build advert: %v", err)
	}
	return p, raw
}

func advertTxCount(t *testing.T, st *Store, pubkey string) int {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT advert_tx_count FROM nodes WHERE pubkey = ?`, pubkey).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestAdvertTxCountsRapidAdverts: seven adverts sent ~30 s apart, each heard as
// several copies trickling in over ~10 s, are seven transmissions. Counting by
// time alone (90 s since the node's last copy) merged them into one, because
// every trailing copy kept the window open (KOD-P1, 2026-12-26).
func TestAdvertTxCountsRapidAdverts(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "tx.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	base := time.Now().UTC().Add(-time.Hour)
	var pubkey string
	for i := 0; i < 7; i++ {
		p, raw := signedFloodAdvert(t, 1_790_000_000+uint32(i*30), 0x80)
		pubkey = p.Advert.PublicKey
		for c := 0; c < 5; c++ {
			if err := st.Record(Observation{Packet: p, RawHex: raw, ObserverID: "obs" + string(rune('a'+c)),
				ReceivedAt: base.Add(time.Duration(i*30+c*2) * time.Second)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := advertTxCount(t, st, pubkey); got != 7 {
		t.Fatalf("advert_tx_count = %d, want 7", got)
	}
}

// TestAdvertTxCountsLateCopiesAndReplay: copies of one advert trailing by up to
// a minute stay one transmission; the same bytes heard again long after (a
// replay) count as another.
func TestAdvertTxCountsLateCopiesAndReplay(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "tx2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	p, raw := signedFloodAdvert(t, 1_790_000_000, 0x80)
	base := time.Now().UTC().Add(-time.Hour)
	rec := func(obs string, at time.Duration) {
		if err := st.Record(Observation{Packet: p, RawHex: raw, ObserverID: obs, ReceivedAt: base.Add(at)}); err != nil {
			t.Fatal(err)
		}
	}
	rec("a", 0)
	rec("b", 40*time.Second)
	rec("c", 80*time.Second) // 40 s after the previous copy: same transmission
	if got := advertTxCount(t, st, p.Advert.PublicKey); got != 1 {
		t.Fatalf("after trailing copies: advert_tx_count = %d, want 1", got)
	}
	rec("d", 20*time.Minute) // same hash, long after: a replay
	if got := advertTxCount(t, st, p.Advert.PublicKey); got != 2 {
		t.Fatalf("after replay: advert_tx_count = %d, want 2", got)
	}
}

// TestAdvertHashProbeUsesIndex pins the per-advert "last copy of this hash"
// probe in Record to idx_obs_hash: it runs on every advert copy on the single
// connection, so a table scan here would stall ingest site-wide.
func TestAdvertHashProbeUsesIndex(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "ix.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.db.Query(`EXPLAIN QUERY PLAN SELECT COALESCE(MAX(received_at),'') FROM obs WHERE message_hash = ?`, "AB")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if !strings.Contains(plan, "idx_obs_hash") {
		t.Fatalf("probe does not use idx_obs_hash:\n%s", plan)
	}
}
