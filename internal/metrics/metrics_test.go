package metrics

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/meshcore"
	"github.com/jjkroell/ridgeline/internal/store"
)

func TestMetricsPage(t *testing.T) {
	c := NewCounts()
	now := time.Now()
	c.Observe(store.Observation{Packet: &meshcore.Packet{PayloadType: meshcore.PayloadAdvert}, RawHex: "AABBCC",
		ObserverID: "obs1", ObserverName: `KOD "deck"`, ReceivedAt: now})
	c.Observe(store.Observation{RawHex: "AA", ObserverID: "obs1", ReceivedAt: now})
	src := &Source{Counts: c, Version: "test", Started: now}

	rec := httptest.NewRecorder()
	src.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`ridgeline_observations_total{type="Advert"} 1`,
		`ridgeline_observations_total{type="unknown"} 1`,
		`ridgeline_observation_bytes_total 4`,
		`ridgeline_observer_observations_total{observer="obs1",name="KOD \"deck\""} 2`,
		`ridgeline_observers_active 1`,
		"# TYPE ridgeline_observations_total counter",
		"ridgeline_go_goroutines ",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
	if strings.Count(body, "# TYPE ridgeline_observations_total ") != 1 {
		t.Error("TYPE repeated")
	}
	rec = httptest.NewRecorder()
	src.ServeHTTP(rec, httptest.NewRequest("POST", "/metrics", nil))
	if rec.Code != 405 {
		t.Errorf("POST gave %d", rec.Code)
	}
}

func TestObserverCap(t *testing.T) {
	c := NewCounts()
	for i := 0; i < maxObservers+50; i++ {
		c.Observe(store.Observation{ObserverID: string(rune('a'+i%26)) + time.Duration(i).String()})
	}
	if len(c.observers) != maxObservers {
		t.Fatalf("%d observers kept", len(c.observers))
	}
}
