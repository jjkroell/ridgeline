package analytics

import (
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
	"github.com/jjkroell/ridgeline/internal/store"
)

// BackfillAdvertTx recomputes advert_tx_count for every node from the full stored
// advert history, grouped like the live ingest counter: copies of one advert
// share its message hash, and copies of a hash within advertTxGap of the
// previous copy are one transmission. Intended to run once, right after the column is added.
// Returns the number of nodes seeded and the total transmissions counted.
func BackfillAdvertTx(st *store.Store) (nodeCount, txTotal int, err error) {
	raws, err := st.AdvertObservationsChrono() // oldest first
	if err != nil {
		return 0, 0, err
	}
	counts := map[string]int{}
	last := map[string]time.Time{}
	for _, o := range raws {
		p, derr := meshcore.DecodeHex(o.RawHex)
		if derr != nil || p.Advert == nil || p.Advert.PublicKey == "" {
			continue
		}
		t, terr := time.Parse(time.RFC3339Nano, o.ReceivedAt)
		if terr != nil {
			continue
		}
		hk := p.Advert.PublicKey + "|" + p.MessageHash
		if prev, seen := last[hk]; !seen || t.Sub(prev) > advertTxGap {
			counts[p.Advert.PublicKey]++
		}
		last[hk] = t
	}
	for _, c := range counts {
		txTotal += c
	}
	if err := st.SetAdvertTxCounts(counts); err != nil {
		return 0, 0, err
	}
	return len(counts), txTotal, nil
}
