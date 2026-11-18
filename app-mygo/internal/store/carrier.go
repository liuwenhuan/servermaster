package store

import (
	"context"
	"time"
)

// CarrierSample is one measurement from a server to a carrier's test target: the pings sent at a monitor sample.
type CarrierSample struct {
	ServerID string
	Carrier  string // ct | cu | cm
	TS       int64  // Unix seconds
	Target   string // the route target's name, e.g. 上海电信
	Sent     int
	Recv     int
	AvgMS    float64 // 0 when nothing came back
}

// LossPct is the share of the pings that got no answer, in percent.
func (c CarrierSample) LossPct() float64 {
	if c.Sent <= 0 {
		return 0
	}
	return float64(c.Sent-c.Recv) * 100 / float64(c.Sent)
}

// carrierKeep is how long the samples are kept.
const carrierKeep = 72 * time.Hour

// AddCarrierSample stores a measurement; one for the same server, carrier and second is replaced.
func (s *Store) AddCarrierSample(ctx context.Context, c CarrierSample) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO carrier_sample(server_id, carrier, ts, target, sent, recv, avg_ms) VALUES(?,?,?,?,?,?,?)`,
		c.ServerID, c.Carrier, c.TS, c.Target, c.Sent, c.Recv, c.AvgMS)
	return err
}

// CarrierSamples returns the newest n measurements of each carrier of a server, newest first within a carrier.
func (s *Store) CarrierSamples(ctx context.Context, serverID string, n int) ([]CarrierSample, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT carrier, ts, target, sent, recv, avg_ms FROM (
		SELECT carrier, ts, target, sent, recv, avg_ms, ROW_NUMBER() OVER (PARTITION BY carrier ORDER BY ts DESC) AS rn
		FROM carrier_sample WHERE server_id = ?) WHERE rn <= ? ORDER BY carrier, ts DESC`, serverID, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CarrierSample
	for rows.Next() {
		c := CarrierSample{ServerID: serverID}
		if err := rows.Scan(&c.Carrier, &c.TS, &c.Target, &c.Sent, &c.Recv, &c.AvgMS); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// PruneCarrierSamples deletes the measurements older than three days.
func (s *Store) PruneCarrierSamples(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM carrier_sample WHERE ts < ?`, now.Add(-carrierKeep).Unix())
	return err
}
