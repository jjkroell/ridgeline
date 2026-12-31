// Package metrics serves Ridgeline's health in the Prometheus text format.
//
// Everything here comes from memory: atomics, small maps and snapshots the
// daemon already keeps. A scrape never queries the database (heavy reads on
// the live database have starved ingest before).
package metrics

import (
	"bufio"
	"fmt"
	"math"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jjkroell/ridgeline/internal/analytics"
	"github.com/jjkroell/ridgeline/internal/api"
	"github.com/jjkroell/ridgeline/internal/ingest"
	"github.com/jjkroell/ridgeline/internal/store"
)

// Counts is fed one call per stored observation (from the daemon's
// OnObservation hook) and keeps running totals.
type Counts struct {
	mu        sync.Mutex
	byType    map[string]int64
	byRoute   map[string]int64
	bytes     int64
	observers map[string]*obsStat // by observer id
}

type obsStat struct {
	name string
	n    int64
	last time.Time
}

const maxObservers = 500

func NewCounts() *Counts {
	return &Counts{byType: map[string]int64{}, byRoute: map[string]int64{}, observers: map[string]*obsStat{}}
}

// Observe counts one stored observation.
func (c *Counts) Observe(o store.Observation) {
	typ, route := "unknown", "unknown"
	if o.Packet != nil {
		typ, route = o.Packet.PayloadType.String(), o.Packet.RouteType.String()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byType[typ]++
	c.byRoute[route]++
	c.bytes += int64(len(o.RawHex) / 2)
	if o.ObserverID == "" {
		return
	}
	st := c.observers[o.ObserverID]
	if st == nil {
		if len(c.observers) >= maxObservers {
			return
		}
		st = &obsStat{}
		c.observers[o.ObserverID] = st
	}
	st.n++
	st.last = o.ReceivedAt
	if o.ObserverName != "" {
		st.name = o.ObserverName
	}
}

// Source is everything a scrape reads.
type Source struct {
	Counts    *Counts
	Ingestors []*ingest.Ingestor
	Store     *store.Store
	API       *api.Server
	Health    *analytics.HealthMonitor
	Version   string
	Started   time.Time
}

func (m *Source) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path != "/metrics" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	b := bufio.NewWriter(w)
	defer b.Flush()
	m.write(&out{w: b, seen: map[string]bool{}})
}

type out struct {
	w    *bufio.Writer
	seen map[string]bool
}

func (o *out) put(name, typ, help, labels string, v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	if !o.seen[name] {
		o.seen[name] = true
		fmt.Fprintf(o.w, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
	}
	if labels != "" {
		labels = "{" + labels + "}"
	}
	fmt.Fprintf(o.w, "%s%s %s\n", name, labels, strconv.FormatFloat(v, 'g', -1, 64))
}

var esc = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// L builds a label list from key, value pairs.
func L(kv ...string) string {
	var b strings.Builder
	for i := 0; i+1 < len(kv); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(kv[i] + `="` + esc.Replace(kv[i+1]) + `"`)
	}
	return b.String()
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func (m *Source) write(o *out) {
	now := time.Now()
	o.put("ridgeline_build_info", "gauge", "Ridgeline version.", L("version", m.Version), 1)
	o.put("ridgeline_start_time_seconds", "gauge", "When the daemon started (Unix time).", "", float64(m.Started.Unix()))

	// Ingest, per broker.
	for _, in := range m.Ingestors {
		im := in.Metrics()
		l := L("broker", im.Broker)
		o.put("ridgeline_mqtt_connected", "gauge", "1 when connected to the broker.", l, b2f(im.Connected))
		o.put("ridgeline_mqtt_messages_received_total", "counter", "Messages received from the broker.", l, float64(im.Received))
		o.put("ridgeline_mqtt_messages_refused_total", "counter", "Messages dropped because the ingest queue was full.", l, float64(im.Refused))
		o.put("ridgeline_mqtt_messages_handled_total", "counter", "Messages taken off the queue and handled.", l, float64(im.Handled))
		o.put("ridgeline_ingest_queue_messages", "gauge", "Messages waiting in the ingest queue.", l, float64(im.Queued))
		o.put("ridgeline_ingest_queue_bytes", "gauge", "Bytes waiting in the ingest queue.", l, float64(im.QueuedBytes))
		o.put("ridgeline_ingest_last_wait_seconds", "gauge", "How long the last handled message waited in the queue.", l, im.LastWait.Seconds())
		o.put("ridgeline_mqtt_downtime_seconds_total", "counter", "Time spent disconnected from the broker.", l, im.Downtime.Seconds())
		if !im.LastMessage.IsZero() {
			o.put("ridgeline_mqtt_last_message_age_seconds", "gauge", "Seconds since the last message from the broker.", l, now.Sub(im.LastMessage).Seconds())
		}
		o.put("ridgeline_ingest_held_packets", "gauge", "Packets held while their observer's radio preset is unknown.", l, float64(im.HeldPackets))
		o.put("ridgeline_ingest_held_observers", "gauge", "Observers with packets held for a radio preset.", l, float64(im.HeldObservers))
	}

	// Stored observations.
	if c := m.Counts; c != nil {
		c.mu.Lock()
		keys := func(mp map[string]int64) []string {
			k := make([]string, 0, len(mp))
			for x := range mp {
				k = append(k, x)
			}
			sort.Strings(k)
			return k
		}
		for _, k := range keys(c.byType) {
			o.put("ridgeline_observations_total", "counter", "Observations stored since start, by payload type.", L("type", k), float64(c.byType[k]))
		}
		for _, k := range keys(c.byRoute) {
			o.put("ridgeline_observations_by_route_total", "counter", "Observations stored since start, by route type.", L("route", k), float64(c.byRoute[k]))
		}
		o.put("ridgeline_observation_bytes_total", "counter", "Packet bytes in stored observations since start.", "", float64(c.bytes))
		ids := make([]string, 0, len(c.observers))
		for id := range c.observers {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		active := 0
		for _, id := range ids {
			st := c.observers[id]
			l := L("observer", id, "name", st.name)
			o.put("ridgeline_observer_observations_total", "counter", "Observations stored from each observer since start.", l, float64(st.n))
			o.put("ridgeline_observer_last_seen_age_seconds", "gauge", "Seconds since each observer's last stored observation.", l, now.Sub(st.last).Seconds())
			if now.Sub(st.last) < 10*time.Minute {
				active++
			}
		}
		c.mu.Unlock()
		o.put("ridgeline_observers_active", "gauge", "Observers with an observation stored in the last 10 minutes.", "", float64(active))
	}

	// Database writes (timed in store.Record; no queries here).
	if m.Store != nil {
		n, total, longest := m.Store.WriteStats()
		o.put("ridgeline_db_writes_total", "counter", "Observations written to the database since start.", "", float64(n))
		o.put("ridgeline_db_write_seconds_total", "counter", "Total time spent writing observations (lock wait included).", "", total.Seconds())
		o.put("ridgeline_db_write_longest_seconds", "gauge", "Longest single observation write since the previous scrape.", "", longest.Seconds())
		o.put("ridgeline_db_observations", "gauge", "Rows in the observations table (kept in memory).", "", float64(m.Store.ObservationCount()))
	}

	// Mesh health (the cached evaluation).
	if m.Health != nil {
		if h, ok := m.Health.Get(); ok {
			o.put("ridgeline_mesh_health_ready", "gauge", "1 once the mesh health evaluation has its data.", "", b2f(h.Ready))
			if h.Ready {
				o.put("ridgeline_mesh_health_score", "gauge", "Mesh health score (0-100).", "", float64(h.Score))
				if h.UtilKnown {
					o.put("ridgeline_mesh_channel_use_percent", "gauge", "Median observer's busy channel time over the last hour.", "", h.UtilHourPct)
					o.put("ridgeline_mesh_channel_use_avg_percent", "gauge", "Median observer's busy channel time, averaged over the score's window (3 h).", "", h.UtilPct)
				}
				o.put("ridgeline_mesh_wasted_percent", "gauge", "Channel time the listed devices cost in the last hour.", "", h.WastePct)
				o.put("ridgeline_mesh_devices", "gauge", "Devices listed by mesh health, by band.", L("band", "red"), float64(h.Red))
				o.put("ridgeline_mesh_devices", "gauge", "Devices listed by mesh health, by band.", L("band", "amber"), float64(h.Amber))
			}
		}
	}

	// HTTP.
	if m.API != nil {
		for _, rs := range m.API.HTTPStats() {
			l := L("route", rs.Route, "code", rs.Class)
			o.put("ridgeline_http_requests_total", "counter", "HTTP requests by route and status class.", l, float64(rs.Count))
			o.put("ridgeline_http_request_seconds_total", "counter", "Total time serving HTTP requests by route and status class.", l, rs.Seconds)
		}
	}

	// Go runtime.
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	o.put("ridgeline_go_goroutines", "gauge", "Goroutines.", "", float64(runtime.NumGoroutine()))
	o.put("ridgeline_go_heap_bytes", "gauge", "Heap in use.", "", float64(ms.HeapAlloc))
	o.put("ridgeline_go_sys_bytes", "gauge", "Memory obtained from the system.", "", float64(ms.Sys))
	o.put("ridgeline_go_gc_total", "counter", "Garbage collections.", "", float64(ms.NumGC))
	o.put("ridgeline_go_gc_pause_seconds_total", "counter", "Total garbage-collection pause time.", "", float64(ms.PauseTotalNs)/1e9)
}
