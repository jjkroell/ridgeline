package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jjkroell/ridgeline/internal/analytics"
	"github.com/jjkroell/ridgeline/internal/store"
)

// SetHealthMonitor enables the mesh health meter (see analytics.EvaluateHealth).
func (s *Server) SetHealthMonitor(m *analytics.HealthMonitor) { s.meshHealthMon = m }

// SetHealthKick gives the server a way to have mesh health re-evaluated at
// once (after an admin marks a device fixed) instead of on the next minute.
func (s *Server) SetHealthKick(kick func()) { s.healthKick = kick }

// meshHealthOf returns the latest evaluation, with each device's naming
// confirmation filled in. ok is false before the first evaluation.
func (s *Server) meshHealthOf() (analytics.MeshHealth, bool) {
	if s.meshHealthMon == nil {
		return analytics.MeshHealth{}, false
	}
	h, ok := s.meshHealthMon.Get()
	for i := range h.Devices {
		h.Devices[i].Named = s.store.HealthNamed(h.Devices[i].PublicKey)
	}
	return h, ok
}

// meshHealth is GET /api/mesh-health, public. A device is named only once an
// admin has confirmed it (POST /api/admin/mesh-health/name); the rest are
// listed by role and cause alone. Memory only.
func (s *Server) meshHealth(w http.ResponseWriter, _ *http.Request) {
	h, ok := s.meshHealthOf()
	if !ok {
		writeJSON(w, analytics.MeshHealth{Factors: []analytics.HealthFactor{}, Devices: []analytics.HealthDevice{}})
		return
	}
	for i := range h.Devices {
		d := &h.Devices[i]
		if !d.Named || s.store.IsNodeBlocked(d.PublicKey) {
			d.PublicKey, d.Name, d.Named = "", "", false
		}
		d.Claimed = false
	}
	writeJSON(w, h)
}

// adminMeshHealth is GET /api/admin/mesh-health: every device named, with
// whether it has an owner on Ridgeline, plus the devices marked fixed lately.
func (s *Server) adminMeshHealth(w http.ResponseWriter, _ *http.Request, _ store.User) {
	h, ok := s.meshHealthOf()
	if !ok {
		h = analytics.MeshHealth{Factors: []analytics.HealthFactor{}, Devices: []analytics.HealthDevice{}}
	}
	for i := range h.Devices {
		if _, owned, err := s.store.NodeOwner(h.Devices[i].PublicKey); err == nil {
			h.Devices[i].Claimed = owned
		}
	}
	type fixed struct {
		PublicKey string    `json:"publicKey"`
		Name      string    `json:"name"`
		Role      string    `json:"role"`
		FixedAt   time.Time `json:"fixedAt"`
	}
	out := struct {
		analytics.MeshHealth
		Fixed []fixed `json:"fixed"`
	}{MeshHealth: h, Fixed: []fixed{}}
	if marks := s.store.HealthFixed(time.Now()); len(marks) > 0 {
		byKey := map[string]*store.Node{}
		if nodes, err := s.cachedNodes(); err == nil {
			for i := range nodes {
				byKey[strings.ToUpper(nodes[i].PublicKey)] = &nodes[i]
			}
		}
		for pk, at := range marks {
			f := fixed{PublicKey: pk, FixedAt: at}
			if n := byKey[pk]; n != nil {
				f.Name, f.Role = n.Name, n.Role
			}
			out.Fixed = append(out.Fixed, f)
		}
	}
	sort.Slice(out.Fixed, func(i, j int) bool { return out.Fixed[i].FixedAt.After(out.Fixed[j].FixedAt) })
	writeJSON(w, out)
}

// adminSetHealthFixed is POST /api/admin/mesh-health/fixed {pubkey, on}: the
// owner has fixed the device, so what it did before now no longer counts
// against the mesh. It is listed again if the trouble comes back. on=false
// undoes the mark.
func (s *Server) adminSetHealthFixed(w http.ResponseWriter, r *http.Request, actor store.User) {
	var req struct {
		PubKey string `json:"pubkey"`
		On     *bool  `json:"on"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.On == nil || !isHexKey(req.PubKey) || len(req.PubKey) != 64 {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	pk := strings.ToUpper(req.PubKey)
	if err := s.store.SetHealthFixed(pk, *req.On, actor.ID, time.Now()); err != nil {
		s.fail(w, err)
		return
	}
	if s.healthKick != nil {
		s.healthKick()
	}
	writeJSON(w, map[string]bool{"fixed": *req.On})
}

// adminSetHealthNamed is POST /api/admin/mesh-health/name {pubkey, on, name?}:
// confirm that a device may be named on the public meter, or withdraw that.
// name is only for the admin log's wording.
func (s *Server) adminSetHealthNamed(w http.ResponseWriter, r *http.Request, actor store.User) {
	var req struct {
		PubKey string `json:"pubkey"`
		On     *bool  `json:"on"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.On == nil || !isHexKey(req.PubKey) || len(req.PubKey) != 64 {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	pk := strings.ToUpper(req.PubKey)
	if *req.On {
		if ok, err := s.store.NodeExists(pk); err != nil {
			s.fail(w, err)
			return
		} else if !ok {
			writeErr(w, http.StatusNotFound, "no such node")
			return
		}
	}
	if err := s.store.SetHealthNamed(pk, *req.On, actor.ID, time.Now()); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string]bool{"named": *req.On})
}
