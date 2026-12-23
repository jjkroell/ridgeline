package ingest

import (
	"net/url"
	"time"
)

// Metrics is a snapshot of one broker connection, read from memory only.
type Metrics struct {
	Broker                     string // host:port only, never credentials
	Connected                  bool
	Received                   int64 // messages received from the broker
	Refused                    int64 // dropped because the queue was full
	Handled                    int64 // taken off the queue and handled
	Queued                     int
	QueuedBytes                int64
	Downtime                   time.Duration // total time disconnected
	LastMessage                time.Time
	LastWait                   time.Duration // how long the last handled message waited in the queue
	HeldObservers, HeldPackets int
}

// Metrics reports this ingestor's counters. Cheap: atomics and one small lock.
func (in *Ingestor) Metrics() Metrics {
	m := Metrics{
		Broker:      brokerHost(in.cfg.Broker),
		Connected:   in.connected.Load(),
		Received:    in.received.Load(),
		Refused:     in.refused.Load(),
		Handled:     in.handled.Load(),
		Queued:      len(in.queue),
		QueuedBytes: in.queuedBytes.Load(),
		Downtime:    time.Duration(in.downtime.Load()),
		LastWait:    time.Duration(in.lastWaitNs.Load()),
	}
	if t := in.lastMsg.Load(); t > 0 {
		m.LastMessage = time.Unix(0, t)
	}
	m.HeldObservers, m.HeldPackets = in.HeldCount()
	return m
}

func brokerHost(b string) string {
	if u, err := url.Parse(b); err == nil && u.Host != "" {
		return u.Host
	}
	return "unknown"
}
