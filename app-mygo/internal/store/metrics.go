package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// TestResult is one stored network/performance test run (table test_result).
type TestResult struct {
	ID       int64  `json:"id"`
	ServerID string `json:"server_id"`
	Kind     string `json:"kind"` // latency | route | speed | bench
	TS       int64  `json:"ts"`   // Unix seconds
	JSON     string `json:"json"`
}

// AddTestResult stores a test result and returns its id.
func (s *Store) AddTestResult(ctx context.Context, serverID, kind string, ts int64, js []byte) (int64, error) {
	r, err := s.db.ExecContext(ctx, `INSERT INTO test_result(server_id, kind, ts, json) VALUES(?,?,?,?)`, serverID, kind, ts, string(js))
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// TestResults lists a server's results of one kind (all kinds when kind is empty), newest first. limit <= 0 means 50.
func (s *Store) TestResults(ctx context.Context, serverID, kind string, limit int) ([]TestResult, error) {
	if limit <= 0 {
		limit = 50
	}
	q := `SELECT id, server_id, kind, ts, json FROM test_result WHERE server_id = ?`
	args := []any{serverID}
	if kind != "" {
		q += ` AND kind = ?`
		args = append(args, kind)
	}
	q += ` ORDER BY ts DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TestResult
	for rows.Next() {
		var r TestResult
		if err := rows.Scan(&r.ID, &r.ServerID, &r.Kind, &r.TS, &r.JSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PruneTestResults keeps only the newest keep results of a server and kind.
func (s *Store) PruneTestResults(ctx context.Context, serverID, kind string, keep int) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM test_result WHERE server_id = ? AND kind = ? AND id NOT IN
		(SELECT id FROM test_result WHERE server_id = ? AND kind = ? ORDER BY ts DESC, id DESC LIMIT ?)`, serverID, kind, serverID, kind, keep)
	return err
}

// DeleteTestResult removes one result.
func (s *Store) DeleteTestResult(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM test_result WHERE id = ?`, id)
	return err
}

// Billing returns one server's billing row; ok is false when there is none.
func (s *Store) Billing(ctx context.Context, serverID string) (b Billing, ok bool, err error) {
	var rd string
	err = s.db.QueryRowContext(ctx, `SELECT server_id, price, currency, cycle_months, next_due, auto_renew, remind_days,
		COALESCE(traffic_quota,0), traffic_mode, billing_day FROM billing WHERE server_id = ?`, serverID).
		Scan(&b.ServerID, &b.Price, &b.Currency, &b.CycleMonths, &b.NextDue, &b.AutoRenew, &rd, &b.TrafficQuota, &b.TrafficMode, &b.BillingDay)
	if errors.Is(err, sql.ErrNoRows) {
		return Billing{}, false, nil
	}
	if err != nil {
		return Billing{}, false, err
	}
	json.Unmarshal([]byte(rd), &b.RemindDays)
	return b, true, nil
}

// DeleteBilling removes a server's billing row.
func (s *Store) DeleteBilling(ctx context.Context, serverID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM billing WHERE server_id = ?`, serverID)
	return err
}

// TrafficCounter is the last network counter reading of one interface (table traffic_counter).
type TrafficCounter struct {
	Iface  string `json:"iface"`
	BootID string `json:"boot_id"`
	RX     int64  `json:"rx"`
	TX     int64  `json:"tx"`
	TS     int64  `json:"ts"`
}

// TrafficCounters returns a server's stored counters keyed by interface name.
func (s *Store) TrafficCounters(ctx context.Context, serverID string) (map[string]TrafficCounter, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT iface, boot_id, last_rx, last_tx, ts FROM traffic_counter WHERE server_id = ?`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]TrafficCounter{}
	for rows.Next() {
		var c TrafficCounter
		if err := rows.Scan(&c.Iface, &c.BootID, &c.RX, &c.TX, &c.TS); err != nil {
			return nil, err
		}
		out[c.Iface] = c
	}
	return out, rows.Err()
}

// TrafficMonth is the accumulated traffic of one billing period (table traffic_month).
type TrafficMonth struct {
	ServerID     string `json:"server_id"`
	PeriodStart  string `json:"period_start"` // YYYY-MM-DD
	RX           int64  `json:"rx_bytes"`
	TX           int64  `json:"tx_bytes"`
	Source       string `json:"source"`        // counters | vnstat | manual
	CalibratedAt int64  `json:"calibrated_at"` // Unix seconds of the last vnstat/manual overwrite, 0 if none
}

// RecordTraffic atomically stores the new counter readings and adds (drx, dtx) to the period row.
// The period row is created (source "counters") when missing; an existing row keeps its source.
func (s *Store) RecordTraffic(ctx context.Context, serverID string, counters []TrafficCounter, period string, drx, dtx int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range counters {
		if _, err := tx.ExecContext(ctx, `INSERT INTO traffic_counter(server_id, iface, boot_id, last_rx, last_tx, ts) VALUES(?,?,?,?,?,?)
			ON CONFLICT(server_id, iface) DO UPDATE SET boot_id=excluded.boot_id, last_rx=excluded.last_rx, last_tx=excluded.last_tx, ts=excluded.ts`,
			serverID, c.Iface, c.BootID, c.RX, c.TX, c.TS); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO traffic_month(server_id, period_start, rx_bytes, tx_bytes, source) VALUES(?,?,?,?, 'counters')
		ON CONFLICT(server_id, period_start) DO UPDATE SET rx_bytes = rx_bytes + excluded.rx_bytes, tx_bytes = tx_bytes + excluded.tx_bytes`,
		serverID, period, drx, dtx); err != nil {
		return err
	}
	return tx.Commit()
}

// SetTrafficMonth overwrites a period row (vnstat reading or manual calibration) and stamps calibrated_at.
func (s *Store) SetTrafficMonth(ctx context.Context, m TrafficMonth) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO traffic_month(server_id, period_start, rx_bytes, tx_bytes, source, calibrated_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(server_id, period_start) DO UPDATE SET rx_bytes=excluded.rx_bytes, tx_bytes=excluded.tx_bytes,
		source=excluded.source, calibrated_at=excluded.calibrated_at`, m.ServerID, m.PeriodStart, m.RX, m.TX, m.Source, m.CalibratedAt)
	return err
}

// TrafficMonth returns one period row; ok is false when none exists.
func (s *Store) TrafficMonth(ctx context.Context, serverID, period string) (TrafficMonth, bool, error) {
	var m TrafficMonth
	err := s.db.QueryRowContext(ctx, `SELECT server_id, period_start, rx_bytes, tx_bytes, source, COALESCE(calibrated_at,0)
		FROM traffic_month WHERE server_id = ? AND period_start = ?`, serverID, period).
		Scan(&m.ServerID, &m.PeriodStart, &m.RX, &m.TX, &m.Source, &m.CalibratedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return TrafficMonth{}, false, nil
	}
	return m, err == nil, err
}

// TrafficMonths lists a server's period rows, newest period first. limit <= 0 means 12.
func (s *Store) TrafficMonths(ctx context.Context, serverID string, limit int) ([]TrafficMonth, error) {
	if limit <= 0 {
		limit = 12
	}
	rows, err := s.db.QueryContext(ctx, `SELECT server_id, period_start, rx_bytes, tx_bytes, source, COALESCE(calibrated_at,0)
		FROM traffic_month WHERE server_id = ? ORDER BY period_start DESC LIMIT ?`, serverID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrafficMonth
	for rows.Next() {
		var m TrafficMonth
		if err := rows.Scan(&m.ServerID, &m.PeriodStart, &m.RX, &m.TX, &m.Source, &m.CalibratedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
