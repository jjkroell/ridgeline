package api

import (
	"net/http"
	"time"

	"github.com/jjkroell/ridgeline/internal/analytics"
	"github.com/jjkroell/ridgeline/internal/store"
)

// SetRepeatTracker enables the repeating-packet report (see
// analytics.RepeatTracker).
func (s *Server) SetRepeatTracker(t *analytics.RepeatTracker) { s.repeats = t }

// repeatsReport is GET /api/admin/repeats.
type repeatsReport struct {
	// Ready is false until the tracker has loaded the last 24 h after a
	// restart; an empty list before then means "not known yet".
	Ready       bool               `json:"ready"`
	EvaluatedAt string             `json:"evaluatedAt,omitempty"`
	Repeats     []analytics.Repeat `json:"repeats"`
}

func (s *Server) adminRepeats(w http.ResponseWriter, _ *http.Request, _ store.User) {
	rep := repeatsReport{Repeats: []analytics.Repeat{}}
	if s.repeats != nil {
		list, at, ready := s.repeats.Repeats()
		rep.Ready = ready
		if !at.IsZero() {
			rep.EvaluatedAt = at.UTC().Format(time.RFC3339)
		}
		if list != nil {
			rep.Repeats = s.nameRepeatObservers(list)
		}
	}
	writeJSON(w, rep)
}

// nodeRepeats is the node page's view: this node's own adverts that are being
// re-sent with identical bytes. Nil when there are none.
func (s *Server) nodeRepeats(pubkey string) []analytics.Repeat {
	if s.repeats == nil {
		return nil
	}
	list := s.repeats.ForNode(pubkey)
	if len(list) == 0 {
		return nil
	}
	return s.nameRepeatObservers(list)
}

// nameRepeatObservers fills observer names the tracker did not see (rows from
// the startup backfill carry only the id).
func (s *Server) nameRepeatObservers(list []analytics.Repeat) []analytics.Repeat {
	obs, err := s.store.ListObservers()
	if err != nil {
		return list
	}
	names := make(map[string]string, len(obs))
	for _, o := range obs {
		names[o.ID] = o.Name
	}
	for i := range list {
		for j := range list[i].Observers {
			if n := names[list[i].Observers[j].ID]; n != "" {
				list[i].Observers[j].Name = n
			}
		}
	}
	return list
}
