package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jjkroell/ridgeline/internal/store"
)

// channelsDiscovered returns the confirmed hashtag channels and the candidate
// counts. Public: a confirmed name is already decrypting on the live feed, so
// the list reveals nothing the /channels reader doesn't. Served from memory so
// it stays instant while a long query holds the single DB connection.
func (s *Server) channelsDiscovered(w http.ResponseWriter, _ *http.Request) {
	channels, pending, confirmed := s.store.CachedConfirmedChannels()
	if channels == nil {
		channels = []store.ChannelCandidate{}
	}
	writeJSON(w, map[string]any{
		"channels":  channels,
		"pending":   pending,
		"confirmed": confirmed,
	})
}

// channelsSOS returns who monitors #sos (accounts that switched it on, under
// each one's radio name), plus when the newest message with an emergency word was heard there
// (lastAlert, "" if none in the last 12 h) — the UI flags #sos from it on
// every page. Served from memory.
func (s *Server) channelsSOS(w http.ResponseWriter, _ *http.Request) {
	// Switched off by an admin: the channel name only, nothing to show.
	if !s.store.EmergencyEnabled() {
		writeJSON(w, map[string]any{
			"enabled": false, "retired": store.SOSRetired(time.Now()), "channel": "#" + store.SOSChannel,
			"monitors": []store.SOSMonitor{}, "lastAlert": "", "alerts": nil, "clearedAt": "",
		})
		return
	}
	writeJSON(w, map[string]any{
		"enabled":   true,
		"channel":   "#" + store.SOSChannel,
		"monitors":  s.store.SOSMonitors(),
		"lastAlert": s.store.SOSLastAlert(),
		"alerts":    s.store.SOSAlertSenders(time.Now()),
		"clearedAt": s.store.SOSAlertsClearedAt(),
	})
}

// adminResolveSOS clears the map ring on a #sos sender's node for everyone,
// e.g. once they're safe. A new alert from them rings again.
func (s *Server) adminResolveSOS(w http.ResponseWriter, r *http.Request, actor store.User) {
	if s.sosEnded(w) {
		return
	}
	var req struct {
		Sender string `json:"sender"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Sender) == "" {
		writeErr(w, http.StatusBadRequest, "sender required")
		return
	}
	if err := s.store.ResolveSOSAlert(req.Sender, actor.ID, time.Now()); err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("admin resolved sos alert", "actor", actor.ID, "sender", req.Sender)
	writeJSON(w, map[string]bool{"ok": true})
}

// adminChannels lists the discovery list for the admin panel: what's on it and
// what an admin has taken off.
func (s *Server) adminChannels(w http.ResponseWriter, _ *http.Request, _ store.User) {
	channels, _, _ := s.store.CachedConfirmedChannels()
	removed, err := s.store.RemovedChannels()
	if err != nil {
		s.fail(w, err)
		return
	}
	if removed == nil {
		removed = []store.ChannelCandidate{}
	}
	writeJSON(w, map[string]any{"channels": channels, "removed": removed})
}

// adminRemoveChannel takes a channel off the discovery list for everyone.
func (s *Server) adminRemoveChannel(w http.ResponseWriter, r *http.Request, actor store.User) {
	s.adminChangeChannel(w, r, actor, "channel_remove", s.store.RemoveChannel)
}

// adminRestoreChannel puts a removed channel back on the discovery list.
func (s *Server) adminRestoreChannel(w http.ResponseWriter, r *http.Request, actor store.User) {
	s.adminChangeChannel(w, r, actor, "channel_restore", s.store.RestoreChannel)
}

func (s *Server) adminChangeChannel(
	w http.ResponseWriter, r *http.Request, actor store.User, action string, change func(string) error,
) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" {
		writeErr(w, http.StatusBadRequest, "name required")
		return
	}
	if err := change(req.Name); err != nil {
		if errors.Is(err, store.ErrChannelNotRemovable) {
			writeErr(w, http.StatusBadRequest, "that channel can't be changed")
			return
		}
		s.fail(w, err)
		return
	}
	s.audit(actor, action, req.Name, "")
	writeJSON(w, map[string]bool{"ok": true})
}

// adminSetEmergency turns the emergency-channel integration (store.SOSChannel)
// on or off for everyone; see store.EmergencyEnabled.
func (s *Server) adminSetEmergency(w http.ResponseWriter, r *http.Request, actor store.User) {
	if s.sosEnded(w) {
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Enabled == nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	was := s.store.EmergencyEnabled()
	if err := s.store.SetEmergencyEnabled(*req.Enabled, actor.ID, time.Now()); err != nil {
		s.fail(w, err)
		return
	}
	// Turned on: find the last 12 h of alerts again (skipped while off), so the
	// flag and map rings are right at once. Short hourly batches, in the background.
	if *req.Enabled && !was {
		go func() {
			if err := s.store.LoadSOSAlert(context.Background(), time.Now()); err != nil {
				s.log.Warn("sos alert load", "err", err)
			}
		}()
	}
	s.log.Info("admin set emergency channel", "actor", actor.ID, "enabled", *req.Enabled, "channel", store.SOSChannel)
	writeJSON(w, map[string]bool{"enabled": *req.Enabled})
}

// adminSetSeason sets the live map's seasonal theme for everyone: one theme
// id (only one is ever on), "none", or "" to follow each theme's dates.
func (s *Server) adminSetSeason(w http.ResponseWriter, r *http.Request, actor store.User) {
	var req struct {
		Season string `json:"season"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	if err := s.store.SetSeason(req.Season, actor.ID, time.Now()); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid season")
		return
	}
	s.log.Info("admin set season", "actor", actor.ID, "season", req.Season)
	writeJSON(w, map[string]string{"season": req.Season})
}

// channelCandidateCreate records a submitted hashtag name to try and kicks an
// immediate discovery pass. The name is only a candidate — it is listed only if
// it later decrypts real traffic, so submitting a wrong name reveals nothing and
// confirms nothing. Open to anonymous callers (adding a channel to one's browser
// should feed the shared pool whether signed in or not) but IP-rate-limited.
func (s *Server) channelCandidateCreate(w http.ResponseWriter, r *http.Request) {
	if !s.channelLimiter.Allow(clientIP(r)) {
		writeErr(w, http.StatusTooManyRequests, "slow down")
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	name, err := s.store.AddChannelCandidate(req.Name, store.ChannelSourceUser, nil)
	if err != nil {
		s.fail(w, err)
		return
	}
	if name == "" {
		writeErr(w, http.StatusBadRequest, "not a usable hashtag channel name (max 31 bytes, no spaces)")
		return
	}
	// Try it now rather than at the next scheduled pass.
	if s.OnChannelCandidate != nil {
		s.OnChannelCandidate()
	}
	writeJSON(w, map[string]any{"ok": true, "name": name})
}
