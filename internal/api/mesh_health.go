package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/jjkroell/ridgeline/internal/analytics"
	"github.com/jjkroell/ridgeline/internal/store"
)

// SetHealthMonitor enables the mesh health meter (see analytics.EvaluateHealth).
func (s *Server) SetHealthMonitor(m *analytics.HealthMonitor) { s.meshHealthMon = m }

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
// whether it has an owner on Ridgeline.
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
	writeJSON(w, h)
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
