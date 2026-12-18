package store

import (
	"os"
	"testing"
)

func TestDBBytesMatchesFiles(t *testing.T) {
	st := testStore(t)
	got := st.DBBytes()
	var want int64
	for _, f := range []string{st.path, st.path + "-wal"} {
		if info, err := os.Stat(f); err == nil {
			want += info.Size()
		}
	}
	if got <= 0 || got != want {
		t.Fatalf("DBBytes = %d, want %d (>0)", got, want)
	}
	stats, err := st.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.DBBytes != got {
		t.Fatalf("Stats.DBBytes = %d, want %d", stats.DBBytes, got)
	}
}
