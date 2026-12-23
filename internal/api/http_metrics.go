package api

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"sort"
	"sync"
	"time"
)

// RouteStat is one route's request count and total time, by status class.
type RouteStat struct {
	Route   string // the ServeMux pattern, e.g. "GET /api/nodes/{pubkey}"; "static" for the web UI
	Class   string // "2xx", "3xx", "4xx", "5xx"
	Count   int64
	Seconds float64
}

// httpStats counts requests per route pattern. The pattern set is fixed by
// Handler, so the map stays small.
type httpStats struct {
	mu sync.Mutex
	m  map[[2]string]*RouteStat
}

func (h *httpStats) add(route, class string, d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.m == nil {
		h.m = map[[2]string]*RouteStat{}
	}
	k := [2]string{route, class}
	st := h.m[k]
	if st == nil {
		if len(h.m) > 2000 {
			return
		}
		st = &RouteStat{Route: route, Class: class}
		h.m[k] = st
	}
	st.Count++
	st.Seconds += d.Seconds()
}

// HTTPStats returns a copy of the per-route counters, sorted.
func (s *Server) HTTPStats() []RouteStat {
	s.httpStats.mu.Lock()
	out := make([]RouteStat, 0, len(s.httpStats.m))
	for _, v := range s.httpStats.m {
		out = append(out, *v)
	}
	s.httpStats.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Route != out[j].Route {
			return out[i].Route < out[j].Route
		}
		return out[i].Class < out[j].Class
	})
	return out
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(c int) {
	if w.status == 0 {
		w.status = c
	}
	w.ResponseWriter.WriteHeader(c)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Hijack keeps the live WebSocket working (gorilla asserts http.Hijacker).
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		if w.status == 0 {
			w.status = http.StatusSwitchingProtocols
		}
		return h.Hijack()
	}
	return nil, nil, errors.New("hijack not supported")
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// countRequests wraps the mux: after it routes, r.Pattern names the route.
func (s *Server) countRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		route := r.Pattern
		switch {
		case route == "" || route == "/":
			route = "static"
		}
		code := sw.status
		if code == 0 {
			code = http.StatusOK
		}
		class := string(rune('0'+code/100)) + "xx"
		s.httpStats.add(route, class, time.Since(start))
	})
}
