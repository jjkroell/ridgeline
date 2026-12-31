package api

import (
	"encoding/json"
	"net/http"

	"github.com/jjkroell/ridgeline/internal/store"
)

// accountExpertTips turns the caller's expert tooltips on or off. Expert
// tooltips are a registered-user feature: the text itself ships with the site
// (it explains public computations, nothing private), the account only keeps
// the preference so it follows the user between browsers.
func (s *Server) accountExpertTips(w http.ResponseWriter, r *http.Request, user store.User) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Enabled == nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	if err := s.store.SetExpertTips(user.ID, *req.Enabled); err != nil {
		s.fail(w, err)
		return
	}
	s.returnUpdatedUser(w, user.ID)
}
