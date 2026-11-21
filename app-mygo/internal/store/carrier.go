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
// The cards call it while the view builds, so it only seeks the primary key (server_id, carrier, ts): first the
// carriers the server has, then the newest n of each. Ranking all of a server's samples (three days of them) instead
// took tens of milliseconds a server and stalled the frames of a scrolling list.
func (s *Store) CarrierSamples(ctx context.Context, serverID string, n int) ([]CarrierSample, error) {
	if n <= 0 {
		return nil, nil
	}
	kinds, err := s.carrierKinds(ctx, serverID)
	if err != nil {
		return nil, err
	}
	var out []CarrierSample
	for _, carrier := range kinds {
		if out, err = s.appendNewestCarrier(ctx, out, serverID, carrier, n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// carrierKindsSQL lists a server's carriers in order, one key seek each (a skip scan of the primary key).
const carrierKindsSQL = `WITH RECURSIVE k(carrier) AS (
	SELECT min(carrier) FROM carrier_sample WHERE server_id = ?1
	UNION ALL
	SELECT (SELECT min(carrier) FROM carrier_sample WHERE server_id = ?1 AND carrier > k.carrier) FROM k WHERE k.carrier IS NOT NULL
) SELECT carrier FROM k WHERE carrier IS NOT NULL`

// carrierNewestSQL reads a carrier's newest samples backwards along the primary key.
const carrierNewestSQL = `SELECT ts, target, sent, recv, avg_ms FROM carrier_sample
	WHERE server_id = ? AND carrier = ? ORDER BY ts DESC LIMIT ?`

func (s *Store) carrierKinds(ctx context.Context, serverID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, carrierKindsSQL, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var kinds []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		kinds = append(kinds, k)
	}
	return kinds, rows.Err()
}

func (s *Store) appendNewestCarrier(ctx context.Context, out []CarrierSample, serverID, carrier string, n int) ([]CarrierSample, error) {
	rows, err := s.db.QueryContext(ctx, carrierNewestSQL, serverID, carrier, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		c := CarrierSample{ServerID: serverID, Carrier: carrier}
		if err := rows.Scan(&c.TS, &c.Target, &c.Sent, &c.Recv, &c.AvgMS); err != nil {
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
