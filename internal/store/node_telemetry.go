package store

import (
	"strings"
	"time"
)

// node_telemetry holds device status a REPEATER (or room server) returned when
// a bot logged in to it and asked: battery, uptime, noise floor, airtime and
// packet counters. Observers report the same figures about themselves over
// MQTT (observer_telemetry); a plain repeater has no MQTT link, so a bot posts
// what it read over the radio to POST /api/node-telemetry instead.
const nodeTelemetrySchema = `
CREATE TABLE IF NOT EXISTS node_telemetry (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	pubkey       TEXT NOT NULL,
	recorded_at  TEXT NOT NULL,
	battery_mv   INTEGER,
	uptime_secs  INTEGER,
	noise_floor  REAL,
	last_rssi    REAL,
	last_snr     REAL,
	tx_air_secs  REAL,
	rx_air_secs  REAL,
	packets_recv INTEGER,
	packets_sent INTEGER,
	queue_len    INTEGER
);
CREATE INDEX IF NOT EXISTS idx_node_tel_key_time ON node_telemetry(pubkey, recorded_at);
`

// nodeTelemetryMinInterval keeps at most one sample per node per interval, so a
// bot stuck in a retry loop cannot flood the table.
const nodeTelemetryMinInterval = 5 * time.Minute

// NodeTelemetryPoint is one status reading of a repeater. The shared fields
// keep the observer TelemetryPoint shape so the same trend summary applies.
type NodeTelemetryPoint struct {
	TelemetryPoint
	LastRSSI    *float64 `json:"lastRssi,omitempty"`
	LastSNR     *float64 `json:"lastSnr,omitempty"`
	PacketsRecv *int64   `json:"packetsRecv,omitempty"`
	PacketsSent *int64   `json:"packetsSent,omitempty"`
}

// RecordNodeTelemetry stores a reading for an existing node. ok is false when
// the node is unknown (nothing stored) or a sample landed within the rate floor.
func (s *Store) RecordNodeTelemetry(pubkey string, at time.Time, p NodeTelemetryPoint) (ok bool, err error) {
	key := strings.ToUpper(pubkey)
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM nodes WHERE pubkey = ?`, key).Scan(&n); err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	var lastAt string
	s.db.QueryRow(`SELECT recorded_at FROM node_telemetry WHERE pubkey = ? ORDER BY id DESC LIMIT 1`, key).Scan(&lastAt)
	if prev, e := time.Parse(time.RFC3339, lastAt); e == nil && at.Sub(prev) < nodeTelemetryMinInterval {
		return false, nil
	}
	_, err = s.db.Exec(`INSERT INTO node_telemetry
		(pubkey, recorded_at, battery_mv, uptime_secs, noise_floor, last_rssi, last_snr,
		 tx_air_secs, rx_air_secs, packets_recv, packets_sent, queue_len)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		key, at.UTC().Format(time.RFC3339), p.BatteryMV, p.UptimeSecs, p.NoiseFloor, p.LastRSSI, p.LastSNR,
		p.TxAirSecs, p.RxAirSecs, p.PacketsRecv, p.PacketsSent, p.QueueLen)
	return err == nil, err
}

// NodeTelemetry returns a node's readings at or after sinceISO, oldest first.
func (s *Store) NodeTelemetry(pubkey, sinceISO string) ([]NodeTelemetryPoint, error) {
	rows, err := s.db.Query(`SELECT recorded_at, battery_mv, uptime_secs, noise_floor, last_rssi, last_snr,
		       tx_air_secs, rx_air_secs, packets_recv, packets_sent, queue_len
		FROM node_telemetry WHERE pubkey = ? AND recorded_at >= ?
		ORDER BY recorded_at ASC LIMIT 5000`, strings.ToUpper(pubkey), sinceISO)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NodeTelemetryPoint{}
	for rows.Next() {
		var p NodeTelemetryPoint
		if err := rows.Scan(&p.RecordedAt, &p.BatteryMV, &p.UptimeSecs, &p.NoiseFloor, &p.LastRSSI, &p.LastSNR,
			&p.TxAirSecs, &p.RxAirSecs, &p.PacketsRecv, &p.PacketsSent, &p.QueueLen); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PruneNodeTelemetry deletes readings recorded before beforeISO.
func (s *Store) PruneNodeTelemetry(beforeISO string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM node_telemetry WHERE recorded_at < ?`, beforeISO)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
