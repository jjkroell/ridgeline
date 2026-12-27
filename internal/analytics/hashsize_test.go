package analytics

import (
	"crypto/ed25519"
	"encoding/binary"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
	"github.com/jjkroell/ridgeline/internal/store"
)

func TestConfidentMode(t *testing.T) {
	cases := []struct {
		name   string
		votes  map[int]int
		want   int
		wantOK bool
	}{
		{"clear majority", map[int]int{1: 5, 3: 1}, 1, true},
		{"single corrupt outlier loses", map[int]int{3: 9, 1: 1}, 3, true},
		{"lone vote not trusted", map[int]int{2: 1}, 0, false},
		{"two-way tie has no majority", map[int]int{1: 3, 3: 3}, 0, false},
		{"empty", map[int]int{}, 0, false},
		{"two equal but one dominates total", map[int]int{1: 3, 2: 2}, 1, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := confidentMode(c.votes)
			if got != c.want || ok != c.wantOK {
				t.Fatalf("confidentMode(%v) = (%d,%v), want (%d,%v)", c.votes, got, ok, c.want, c.wantOK)
			}
		})
	}
}

// TestConsensusHashSizes records several genuine adverts plus one with a
// corrupted path-length byte (reporting a different size) for the same node, and
// verifies the vote recovers the true size and ignores the outlier.
func TestConsensusHashSizes(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	adv, err := meshcore.DecodeHex(advertFixture)
	if err != nil || adv.Advert == nil {
		t.Fatalf("decode advert: %v", err)
	}
	pubkey := adv.Advert.PublicKey
	if adv.PathHashSize != 1 {
		t.Fatalf("fixture PathHashSize = %d, want 1", adv.PathHashSize)
	}

	// Same packet with the path-length byte flipped 0x00 -> 0x80 (bits7:6 = 2 =>
	// hash size 3, hop count still 0): a corrupt advert for the SAME node that
	// votes the wrong size, while the pubkey and payload are unchanged.
	corruptHex := "1180" + advertFixture[4:]
	corrupt, err := meshcore.DecodeHex(corruptHex)
	if err != nil || corrupt.Advert == nil {
		t.Fatalf("decode corrupt advert: %v", err)
	}
	if corrupt.PathHashSize != 3 || corrupt.Advert.PublicKey != pubkey {
		t.Fatalf("corrupt PathHashSize=%d pubkey=%q, want 3 / %q", corrupt.PathHashSize, corrupt.Advert.PublicKey, pubkey)
	}

	now := time.Now().UTC()
	rec := func(p *meshcore.Packet, hex, obs string, ago time.Duration) {
		if err := st.Record(store.Observation{
			Packet: p, RawHex: hex, ObserverID: obs, Region: "R1",
			ReceivedAt: now.Add(-ago),
		}); err != nil {
			t.Fatal(err)
		}
	}
	rec(adv, advertFixture, "obs-A", 30*time.Minute)
	rec(adv, advertFixture, "obs-B", 20*time.Minute)
	rec(adv, advertFixture, "obs-C", 10*time.Minute)
	rec(corrupt, corruptHex, "obs-D", 5*time.Minute) // the corrupt outlier

	cutoff := now.Add(-time.Hour).Format(time.RFC3339Nano)
	consensus, err := ConsensusHashSizes(st, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if got := consensus[pubkey]; got != 1 {
		t.Fatalf("consensus hash size = %d, want 1 (corrupt 3 outvoted)", got)
	}
}

// TestConsensusHashSizesPerTransmission proves the vote counts one vote per
// transmission, not per received copy: a single corrupt transmission heard by
// many observers (a reflood burst) must NOT outweigh fewer genuine
// transmissions. Counting raw copies here would be 12 corrupt vs 2 genuine and
// pick the wrong size.
func TestConsensusHashSizesPerTransmission(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hsx.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	adv, _ := meshcore.DecodeHex(advertFixture)
	pubkey := adv.Advert.PublicKey
	corruptHex := "1180" + advertFixture[4:]
	corrupt, _ := meshcore.DecodeHex(corruptHex)

	now := time.Now().UTC()
	rec := func(p *meshcore.Packet, hex, obs string, ago time.Duration) {
		if err := st.Record(store.Observation{
			Packet: p, RawHex: hex, ObserverID: obs, Region: "R1",
			ReceivedAt: now.Add(-ago),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Two genuine transmissions, days apart (one observer each) → 2 votes for 1.
	rec(adv, advertFixture, "obs-A", 5*24*time.Hour)
	rec(adv, advertFixture, "obs-B", 2*24*time.Hour)
	// One corrupt transmission heard by 12 observers within seconds (a reflood
	// burst) → a single vote for 3, not twelve.
	for i := 0; i < 12; i++ {
		rec(corrupt, corruptHex, "obsC"+string(rune('a'+i)), time.Hour+time.Duration(i)*time.Second)
	}

	cutoff := now.Add(-7 * 24 * time.Hour).Format(time.RFC3339Nano)
	consensus, err := ConsensusHashSizes(st, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if got := consensus[pubkey]; got != 1 {
		t.Fatalf("consensus hash size = %d, want 1 (one corrupt burst must not outvote two genuine transmissions)", got)
	}
}

// TestConsensusHashSizesIgnoresZeroHop reproduces a real 3-byte-node bug: a node
// configured 3-byte floods its size at ~47h intervals (few transmissions), but
// emits frequent zero-hop adverts that always decode as size 1. Each zero-hop
// advert lands minutes apart, so it would form its own vote and bury the genuine
// flood transmissions — the consensus must ignore zero-hop adverts entirely.
func TestConsensusHashSizesIgnoresZeroHop(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hzh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Flood advert with hash size 3 (path-length byte 0x80, route bits = Flood).
	floodHex := "1180" + advertFixture[4:]
	flood, err := meshcore.DecodeHex(floodHex)
	if err != nil || flood.Advert == nil {
		t.Fatalf("decode flood advert: %v", err)
	}
	pubkey := flood.Advert.PublicKey
	if !flood.RouteType.IsFlood() || flood.PathHashSize != 3 {
		t.Fatalf("flood fixture route=%v size=%d, want Flood/3", flood.RouteType, flood.PathHashSize)
	}

	// Zero-hop advert: same node, route bits flipped to Direct (header 0x12),
	// path-length byte 0x00 → always decodes as size 1.
	zeroHopHex := "1200" + advertFixture[4:]
	zeroHop, err := meshcore.DecodeHex(zeroHopHex)
	if err != nil || zeroHop.Advert == nil {
		t.Fatalf("decode zero-hop advert: %v", err)
	}
	if zeroHop.RouteType != meshcore.RouteDirect || zeroHop.PathHashSize != 1 || zeroHop.Advert.PublicKey != pubkey {
		t.Fatalf("zero-hop route=%v size=%d pubkey=%q, want Direct/1/%q",
			zeroHop.RouteType, zeroHop.PathHashSize, zeroHop.Advert.PublicKey, pubkey)
	}

	now := time.Now().UTC()
	rec := func(p *meshcore.Packet, hex, obs string, ago time.Duration) {
		if err := st.Record(store.Observation{
			Packet: p, RawHex: hex, ObserverID: obs, Region: "R1",
			ReceivedAt: now.Add(-ago),
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Two genuine flood transmissions (size 3), days apart → 2 votes for 3.
	rec(flood, floodHex, "obs-A", 5*24*time.Hour)
	rec(flood, floodHex, "obs-B", 2*24*time.Hour)
	// Ten zero-hop adverts (size 1), each a separate transmission minutes apart →
	// would be 10 votes for 1 if counted, swamping the two flood votes.
	for i := 0; i < 10; i++ {
		rec(zeroHop, zeroHopHex, "obs-Z", time.Hour+time.Duration(i)*10*time.Minute)
	}

	cutoff := now.Add(-7 * 24 * time.Hour).Format(time.RFC3339Nano)
	consensus, err := ConsensusHashSizes(st, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if got := consensus[pubkey]; got != 3 {
		t.Fatalf("consensus hash size = %d, want 3 (zero-hop size-1 adverts must be ignored)", got)
	}
}

// TestConsensusHashSizesRapidAdverts reproduces KOD-P1 (2026-12-26): a new node's
// first flood advert went out at 1-byte, the owner switched it to 3-byte, then
// sent six more flood adverts within five minutes. Each advert is its own
// transmission (its own message hash), so the vote is 6-1 for size 3. Grouping
// by time alone made all seven one transmission, one vote, and no verdict.
func TestConsensusHashSizesRapidAdverts(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hsr.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	base := time.Now().UTC().Add(-time.Hour)
	var pubkey string
	for i := 0; i < 7; i++ {
		pathLen := byte(0x80)
		if i == 0 {
			pathLen = 0x00
		}
		p, raw := signedFloodAdvertTS(t, 1_790_000_000+uint32(i*40), pathLen)
		pubkey = p.Advert.PublicKey
		for c := 0; c < 4; c++ {
			if err := st.Record(store.Observation{Packet: p, RawHex: raw, ObserverID: "obs" + string(rune('a'+c)),
				ReceivedAt: base.Add(time.Duration(i*40+c*5) * time.Second)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	consensus, err := ConsensusHashSizes(st, base.Add(-time.Minute).Format(time.RFC3339Nano))
	if err != nil {
		t.Fatal(err)
	}
	if got := consensus[pubkey]; got != 3 {
		t.Fatalf("consensus hash size = %d, want 3", got)
	}
}

// signedFloodAdvertTS builds a signature-valid flood advert stamped ts with the
// given path-length byte (0x00 = 1-byte hashes, 0x80 = 3-byte, no hops).
func signedFloodAdvertTS(t *testing.T, ts uint32, pathLen byte) (*meshcore.Packet, string) {
	t.Helper()
	priv := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	pub := priv.Public().(ed25519.PublicKey)
	appData := append([]byte{0x82}, []byte("HS-TEST")...)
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
