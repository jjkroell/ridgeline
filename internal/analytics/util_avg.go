package analytics

import "time"

// UtilAverager keeps channel-use samples (each the last hour's median-observer
// busy time, taken every few minutes) and averages those inside a window, so
// the mesh health score follows sustained airtime rather than a single busy
// hour: one evening peak at 13% used to cost ~33 points the moment it landed
// and give them back an hour later.
type UtilAverager struct {
	window  time.Duration
	samples []utilSample
}

type utilSample struct {
	at  time.Time
	pct float64
}

// NewUtilAverager averages over window.
func NewUtilAverager(window time.Duration) *UtilAverager { return &UtilAverager{window: window} }

// Add records a sample taken at t.
func (u *UtilAverager) Add(t time.Time, pct float64) {
	u.samples = append(u.samples, utilSample{t, pct})
}

// Mean returns the mean of the samples inside the window ending now, and the
// hours of airtime they span (each sample covers the hour before it, so the
// oldest sample's age plus one, capped at the window). 0 hours = no samples.
func (u *UtilAverager) Mean(now time.Time) (pct, hours float64) {
	keep := u.samples[:0]
	for _, s := range u.samples {
		if now.Sub(s.at) <= u.window {
			keep = append(keep, s)
		}
	}
	u.samples = keep
	if len(keep) == 0 {
		return 0, 0
	}
	sum := 0.0
	for _, s := range keep {
		sum += s.pct
	}
	return sum / float64(len(keep)), min(u.window.Hours(), now.Sub(keep[0].at).Hours()+1)
}
