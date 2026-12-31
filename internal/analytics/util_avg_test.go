package analytics

import (
	"math"
	"testing"
	"time"
)

func TestUtilAverager(t *testing.T) {
	u := NewUtilAverager(3 * time.Hour)
	t0 := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	if _, h := u.Mean(t0); h != 0 {
		t.Fatalf("empty averager spans %v hours, want 0", h)
	}
	// 3 h of quiet 4% samples, then one 13% evening spike.
	for i := 0; i < 36; i++ {
		u.Add(t0.Add(time.Duration(i)*5*time.Minute), 4)
	}
	now := t0.Add(36 * 5 * time.Minute)
	u.Add(now, 13)
	pct, hours := u.Mean(now)
	if pct > 4.5 {
		t.Errorf("one spike moved the 3 h average to %.2f%%, want it under 4.5%%", pct)
	}
	if hours != 3 {
		t.Errorf("span = %.2f h, want 3 (capped at the window)", hours)
	}
	// Samples older than the window drop out.
	later := now.Add(3*time.Hour + time.Minute)
	u.Add(later, 8)
	if pct, _ := u.Mean(later); math.Abs(pct-8) > 1e-9 {
		t.Errorf("after the window passed, mean = %.2f, want 8 (only the new sample)", pct)
	}
}
