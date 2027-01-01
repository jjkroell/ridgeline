package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
	"github.com/jjkroell/ridgeline/internal/store"
)

func TestNodeTelemetryIngest(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "tel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const pk = "00000000000000000000000000000000000000000000000000000000000000CD"
	if err := st.Record(store.Observation{
		Packet:     &meshcore.Packet{MessageHash: "adv1", Advert: &meshcore.Advert{PublicKey: pk, HasName: true, Name: "Bench RPT", SignatureValid: true}},
		RawHex:     "00",
		ObserverID: "obs-1",
		ReceivedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", "")
	srv.SetNodeTelemetryToken("s3cret")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	post := func(tok string, body any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", ts.URL+"/api/node-telemetry", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}
	reading := map[string]any{"publicKey": pk, "batteryMv": 4012, "uptimeSecs": 3600, "noiseFloor": -112, "packetsRecv": 50}

	if code, _ := post("", reading); code != 404 {
		t.Fatalf("no token: got %d, want 404", code)
	}
	if code, _ := post("wrong", reading); code != 404 {
		t.Fatalf("wrong token: got %d, want 404", code)
	}
	if code, _ := post("s3cret", map[string]any{"publicKey": "ABCD"}); code != 400 {
		t.Fatalf("short key: got %d, want 400", code)
	}
	unknown := map[string]any{"publicKey": "11000000000000000000000000000000000000000000000000000000000000CD", "batteryMv": 4000}
	if code, m := post("s3cret", unknown); code != 200 || m["stored"] != false {
		t.Fatalf("unknown node: %d %v, want stored=false", code, m)
	}
	if code, m := post("s3cret", reading); code != 200 || m["stored"] != true {
		t.Fatalf("first reading: %d %v", code, m)
	}
	if _, m := post("s3cret", reading); m["stored"] != false {
		t.Fatalf("second reading inside 5 min was stored: %v", m)
	}

	resp, err := http.Get(ts.URL + "/api/nodes/" + pk + "/telemetry")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var rep NodeTelemetryReport
	json.NewDecoder(resp.Body).Decode(&rep)
	if len(rep.Points) != 1 || rep.Points[0].BatteryMV == nil || *rep.Points[0].BatteryMV != 4012 ||
		rep.Summary.BatteryMv == nil || *rep.Summary.BatteryMv != 4012 {
		t.Fatalf("read back: %+v", rep)
	}

	// Disabled without a token configured.
	srv.SetNodeTelemetryToken("")
	if code, _ := post("", reading); code != 404 {
		t.Fatalf("disabled: got %d, want 404", code)
	}
}
