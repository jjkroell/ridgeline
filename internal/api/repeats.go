package api

import (
	"encoding/json"
	"net/http"
	"strings"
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
	// FloodRequests: senders making far too many flood requests.
	FloodRequests []analytics.FloodRequester `json:"floodRequests"`
}

func (s *Server) adminRepeats(w http.ResponseWriter, _ *http.Request, _ store.User) {
	rep := repeatsReport{Repeats: []analytics.Repeat{}, FloodRequests: []analytics.FloodRequester{}}
	if s.repeats != nil {
		list, at, ready := s.repeats.Repeats()
		rep.Ready = ready
		if !at.IsZero() {
			rep.EvaluatedAt = at.UTC().Format(time.RFC3339)
		}
		if list != nil {
			rep.Repeats = s.matchRepeatKeys(s.nameRepeatObservers(list))
			// Marked fixed on the mesh health meter and quiet since: say so.
			fixed := s.store.HealthFixed(time.Now())
			for i := range rep.Repeats {
				r := &rep.Repeats[i]
				if at, ok := fixed[strings.ToUpper(r.NodeKey)]; ok && r.NodeKey != "" && !r.LastSeen.After(at) {
					r.FixedAt = at.UTC().Format(time.RFC3339)
				}
			}
		}
		now := time.Now()
		fixed := s.store.HealthFixed(now)
		for _, f := range s.repeats.FloodRequesters() {
			if at, ok := fixed[strings.ToUpper(f.SourceHash)]; ok && f.BandSince(now, at) == "" {
				f.FixedAt = at.UTC().Format(time.RFC3339)
			}
			f.SourceNodes = senderMatches(s.keyMatches(f.SourceHash))
			for i := range f.Dests {
				f.Dests[i].DestNodes = s.keyMatches(f.Dests[i].Hash)
			}
			rep.FloodRequests = append(rep.FloodRequests, f)
		}
	}
	writeJSON(w, rep)
}

// matchRepeatKeys names the nodes a direct message's one-byte source and
// destination hashes could be (admin only: a byte matches 1 in 256 keys, so
// this is a shortlist, not an identification).
func (s *Server) matchRepeatKeys(list []analytics.Repeat) []analytics.Repeat {
	for i := range list {
		list[i].SourceNodes = s.keyMatches(list[i].SourceHash)
		list[i].DestNodes = s.keyMatches(list[i].DestHash)
	}
	return list
}

// senderMatches drops repeaters from a request sender's shortlist: requests
// come from companions (logins, status and telemetry asks), never a repeater.
func senderMatches(list []analytics.KeyMatch) []analytics.KeyMatch {
	out := list[:0]
	for _, m := range list {
		if m.Role != "Repeater" {
			out = append(out, m)
		}
	}
	return out
}

// keyMatches lists the known nodes whose key starts with prefix (at most 8).
func (s *Server) keyMatches(prefix string) []analytics.KeyMatch {
	if prefix == "" {
		return nil
	}
	rows, err := s.store.NodesByKeyPrefix(prefix, 8)
	if err != nil {
		return nil
	}
	var out []analytics.KeyMatch
	for _, r := range rows {
		out = append(out, analytics.KeyMatch{PublicKey: r.PublicKey, Name: r.Name, Role: r.Role, LastSeen: r.LastSeen})
	}
	return out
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
		if list[i].NodeKey != "" {
			if _, owned, err := s.store.NodeOwner(list[i].NodeKey); err == nil {
				list[i].Claimed = owned
			}
		}
		for j := range list[i].Observers {
			if n := names[list[i].Observers[j].ID]; n != "" {
				list[i].Observers[j].Name = n
			}
		}
	}
	return list
}

// mapNotice is one marker for the maps: the node, where it is, and what the
// tracker currently knows about it (nil once it has gone 24 h unheard — the
// marker stays until an admin takes it off, saying so).
type mapNotice struct {
	store.NodeNotice
	Name      string            `json:"name"`
	Role      string            `json:"role,omitempty"`
	Latitude  *float64          `json:"latitude,omitempty"`
	Longitude *float64          `json:"longitude,omitempty"`
	Repeat    *analytics.Repeat `json:"repeat,omitempty"`
}

// notices is GET /api/notices, polled by every open map. Memory only: the
// notices and node list are cached and the tracker is in memory.
func (s *Server) notices(w http.ResponseWriter, _ *http.Request) {
	out := []mapNotice{}
	list := s.store.NodeNotices()
	if len(list) == 0 {
		writeJSON(w, out)
		return
	}
	nodes, err := s.cachedNodes()
	if err != nil {
		s.fail(w, err)
		return
	}
	byKey := make(map[string]*store.Node, len(nodes))
	for i := range nodes {
		byKey[strings.ToUpper(nodes[i].PublicKey)] = &nodes[i]
	}
	for _, n := range list {
		node := byKey[n.PublicKey]
		if node == nil || s.store.IsNodeBlocked(n.PublicKey) {
			continue // scrubbed or quarantined since: nothing to put a marker on
		}
		mn := mapNotice{NodeNotice: n, Name: node.Name, Role: node.Role}
		if node.HasLocation {
			mn.Latitude, mn.Longitude = node.Latitude, node.Longitude
		}
		if n.Kind == store.NodeNoticeRepeating {
			mn.Repeat = s.pickRepeat(s.nodeRepeats(n.PublicKey), n.Hash)
		}
		out = append(out, mn)
	}
	writeJSON(w, out)
}

// pickRepeat prefers the packet the notice was set for, else the node's
// worst current one (a reboot loop's advert can change if the node changes).
func (s *Server) pickRepeat(list []analytics.Repeat, hash string) *analytics.Repeat {
	for i := range list {
		if list[i].Hash == hash {
			return &list[i]
		}
	}
	if len(list) > 0 {
		return &list[0]
	}
	return nil
}

// adminSetNotice is POST /api/admin/notices: {pubkey, on, hash?, name?}.
// name is only for the admin log's wording.
func (s *Server) adminSetNotice(w http.ResponseWriter, r *http.Request, actor store.User) {
	var req struct {
		PubKey string `json:"pubkey"`
		On     *bool  `json:"on"`
		Hash   string `json:"hash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.On == nil || !isHexKey(req.PubKey) {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	pk := strings.ToUpper(req.PubKey)
	prev, had := s.store.NodeNoticeFor(pk)
	if !*req.On {
		if err := s.store.ClearNodeNotice(pk); err != nil {
			s.fail(w, err)
			return
		}
		if had {
			s.notifyOwnerOfNotice(pk, false, s.pickRepeat(s.nodeRepeats(pk), prev.Hash))
		}
		writeJSON(w, map[string]bool{"on": false})
		return
	}
	if ok, err := s.store.NodeExists(pk); err != nil {
		s.fail(w, err)
		return
	} else if !ok {
		writeErr(w, http.StatusNotFound, "no such node")
		return
	}
	if len(req.Hash) > 16 || (req.Hash != "" && !isHexKey(req.Hash)) {
		writeErr(w, http.StatusBadRequest, "bad hash")
		return
	}
	n, err := s.store.SetNodeNotice(pk, store.NodeNoticeRepeating, req.Hash, actor.ID, time.Now())
	if err != nil {
		s.fail(w, err)
		return
	}
	if !had {
		s.notifyOwnerOfNotice(pk, true, s.pickRepeat(s.nodeRepeats(pk), n.Hash))
	}
	writeJSON(w, n)
}

// isHexKey: non-empty, hex only, no longer than a public key.
func isHexKey(v string) bool {
	if v == "" || len(v) > 64 {
		return false
	}
	for _, c := range v {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// noticeHides is GET /api/account/notice-hides: the nodes whose map notice the
// signed-in user has hidden on their own maps.
func (s *Server) noticeHides(w http.ResponseWriter, _ *http.Request, u store.User) {
	list, err := s.store.HiddenNotices(u.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string][]string{"hidden": list})
}

// setNoticeHide is POST /api/account/notice-hides {pubkey, hidden}. Only a node
// that has a notice can be hidden, so the table can't be filled with keys.
func (s *Server) setNoticeHide(w http.ResponseWriter, r *http.Request, u store.User) {
	var req struct {
		PubKey string `json:"pubkey"`
		Hidden *bool  `json:"hidden"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Hidden == nil || !isHexKey(req.PubKey) {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	if _, ok := s.store.NodeNoticeFor(req.PubKey); *req.Hidden && !ok {
		writeErr(w, http.StatusNotFound, "no marker on that node")
		return
	}
	if err := s.store.SetNoticeHidden(u.ID, req.PubKey, *req.Hidden, time.Now()); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string]bool{"hidden": *req.Hidden})
}
