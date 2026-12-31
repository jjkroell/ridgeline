package api

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jjkroell/ridgeline/internal/analytics"
	"github.com/jjkroell/ridgeline/internal/store"
)

// SetNodeTelemetryToken installs the bearer token bots use to post repeater
// status readings. Empty disables POST /api/node-telemetry (it answers 404).
func (s *Server) SetNodeTelemetryToken(tok string) { s.nodeTelemetryToken = tok }

var fullKeyRe = regexp.MustCompile(`^[0-9A-Fa-f]{64}$`)

// postNodeTelemetry stores one status reading a bot got from a repeater by
// logging in to it over the radio. A caller without the token gets 404, like
// the firmware agent endpoints: the path stays invisible from outside.
func (s *Server) postNodeTelemetry(w http.ResponseWriter, r *http.Request) {
	want := s.nodeTelemetryToken
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if want == "" || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		http.NotFound(w, r)
		return
	}
	var req struct {
		PublicKey   string   `json:"publicKey"`
		BatteryMV   *int     `json:"batteryMv"`
		UptimeSecs  *int64   `json:"uptimeSecs"`
		NoiseFloor  *float64 `json:"noiseFloor"`
		LastRSSI    *float64 `json:"lastRssi"`
		LastSNR     *float64 `json:"lastSnr"`
		TxAirSecs   *float64 `json:"txAirSecs"`
		RxAirSecs   *float64 `json:"rxAirSecs"`
		PacketsRecv *int64   `json:"packetsRecv"`
		PacketsSent *int64   `json:"packetsSent"`
		QueueLen    *int     `json:"queueLen"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !fullKeyRe.MatchString(req.PublicKey) {
		writeErr(w, http.StatusBadRequest, "need a JSON body with the repeater's full 64-hex publicKey")
		return
	}
	// Drop readings outside what a MeshCore board can report, rather than
	// charting a corrupt value.
	if req.BatteryMV != nil && (*req.BatteryMV < 0 || *req.BatteryMV > 30000) {
		req.BatteryMV = nil
	}
	if req.NoiseFloor != nil && (*req.NoiseFloor < -160 || *req.NoiseFloor > 0) {
		req.NoiseFloor = nil
	}
	p := store.NodeTelemetryPoint{
		TelemetryPoint: store.TelemetryPoint{
			BatteryMV: req.BatteryMV, UptimeSecs: req.UptimeSecs, NoiseFloor: req.NoiseFloor,
			TxAirSecs: req.TxAirSecs, RxAirSecs: req.RxAirSecs, QueueLen: req.QueueLen,
		},
		LastRSSI: req.LastRSSI, LastSNR: req.LastSNR, PacketsRecv: req.PacketsRecv, PacketsSent: req.PacketsSent,
	}
	ok, err := s.store.RecordNodeTelemetry(req.PublicKey, time.Now(), p)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, map[string]bool{"stored": ok})
}

// NodeTelemetryReport is GET /api/nodes/{key}/telemetry: the readings plus the
// same battery/noise/reboot summary the observer page uses.
type NodeTelemetryReport struct {
	Points  []store.NodeTelemetryPoint `json:"points"`
	Summary analytics.TelemetrySummary `json:"summary"`
}

func (s *Server) nodeTelemetry(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !fullKeyRe.MatchString(key) {
		writeErr(w, http.StatusBadRequest, "need a full 64-hex key")
		return
	}
	sinceSec := queryInt(r, "since", 7*86400, 3600, 90*86400)
	cutoff := time.Now().Add(-time.Duration(sinceSec) * time.Second).UTC().Format(time.RFC3339)
	points, err := s.store.NodeTelemetry(key, cutoff)
	if err != nil {
		s.fail(w, err)
		return
	}
	base := make([]store.TelemetryPoint, len(points))
	for i, p := range points {
		base[i] = p.TelemetryPoint
	}
	writeJSON(w, NodeTelemetryReport{Points: points, Summary: analytics.SummarizeTelemetry(base)})
}
