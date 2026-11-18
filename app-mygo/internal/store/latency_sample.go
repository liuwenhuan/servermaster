package store

import (
	"context"
	"time"
)

// LatencySample is one measurement from this machine to a server: a few TCP connects to its SSH port at a monitor sample.
type LatencySample struct {
	ServerID string
	TS       int64 // Unix seconds
	Sent     int
	Recv     int
	AvgMS    float64 // 0 when nothing came back
}

// LossPct is the share of the connects that got no answer, in percent.
func (l LatencySample) LossPct() float64 {
	if l.Sent <= 0 {
		return 0
	}
	return float64(l.Sent-l.Recv) * 100 / float64(l.Sent)
}

// latencyKeep is how long the samples are kept.
const latencyKeep = 72 * time.Hour

// AddLatencySample stores a measurement; one for the same server and second is replaced.
func (s *Store) AddLatencySample(ctx context.Context, l LatencySample) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO latency_sample(server_id, ts, sent, recv, avg_ms) VALUES(?,?,?,?,?)`,
		l.ServerID, l.TS, l.Sent, l.Recv, l.AvgMS)
	return err
}

// LatencySamples returns the newest n measurements of a server, newest first.
func (s *Store) LatencySamples(ctx context.Context, serverID string, n int) ([]LatencySample, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ts, sent, recv, avg_ms FROM latency_sample WHERE server_id = ? ORDER BY ts DESC LIMIT ?`, serverID, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LatencySample
	for rows.Next() {
		l := LatencySample{ServerID: serverID}
		if err := rows.Scan(&l.TS, &l.Sent, &l.Recv, &l.AvgMS); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// PruneLatencySamples deletes the measurements older than three days.
func (s *Store) PruneLatencySamples(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM latency_sample WHERE ts < ?`, now.Add(-latencyKeep).Unix())
	return err
}
