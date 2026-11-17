package store

// The cache of the host monitoring service (tables agent_*, see shared/schema.sql and spec/design/host-agent.md).
// The store only keeps and queries rows; what they mean (cursors, roll-ups, accounting) is the agent package's job.

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Retention of the cache.
const (
	AgentEventKeepDays   = 400
	AgentEventKeepMax    = 20000 // per host
	AgentSysKeepDays     = 14
	AgentSysHourKeepDays = 400
	AgentTrafficKeepDays = 400
	AgentRollupKeepDays  = 400
)

// AgentStateRow is a host's row of agent_state.
type AgentStateRow struct {
	ServerID      string
	Installed     bool
	Version, Fmt  int
	Scheduler     string
	InstallID     string
	InstalledAt   int64
	LastSample    int64
	LastSync      int64
	CursorTraffic int64
	CursorSys     int64
	CursorEvent   int64
	ConfHash      string
	LastOK        int64
	Err           string
	BasePeriod    string // YYYY-MM-DD of the billing period the service was installed in
	BaseRX        int64  // what the app had counted of that period before the service took over
	BaseTX        int64
}

// AgentState returns a host's state row; ok is false when the host was never asked.
func (s *Store) AgentState(ctx context.Context, serverID string) (AgentStateRow, bool, error) {
	var r AgentStateRow
	err := s.db.QueryRowContext(ctx, `SELECT server_id, installed, version, fmt, scheduler, install_id, installed_at, last_sample, last_sync,
		cursor_traffic, cursor_sys, cursor_event, conf_hash, last_ok, err, base_period, base_rx, base_tx FROM agent_state WHERE server_id = ?`, serverID).
		Scan(&r.ServerID, &r.Installed, &r.Version, &r.Fmt, &r.Scheduler, &r.InstallID, &r.InstalledAt, &r.LastSample, &r.LastSync,
			&r.CursorTraffic, &r.CursorSys, &r.CursorEvent, &r.ConfHash, &r.LastOK, &r.Err, &r.BasePeriod, &r.BaseRX, &r.BaseTX)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentStateRow{}, false, nil
	}
	return r, err == nil, err
}

// AgentStates returns the state rows of all hosts, keyed by server id.
func (s *Store) AgentStates(ctx context.Context) (map[string]AgentStateRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT server_id, installed, version, fmt, scheduler, install_id, installed_at, last_sample, last_sync,
		cursor_traffic, cursor_sys, cursor_event, conf_hash, last_ok, err, base_period, base_rx, base_tx FROM agent_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]AgentStateRow{}
	for rows.Next() {
		var r AgentStateRow
		if err := rows.Scan(&r.ServerID, &r.Installed, &r.Version, &r.Fmt, &r.Scheduler, &r.InstallID, &r.InstalledAt, &r.LastSample, &r.LastSync,
			&r.CursorTraffic, &r.CursorSys, &r.CursorEvent, &r.ConfHash, &r.LastOK, &r.Err, &r.BasePeriod, &r.BaseRX, &r.BaseTX); err != nil {
			return nil, err
		}
		out[r.ServerID] = r
	}
	return out, rows.Err()
}

// SaveAgentState inserts or replaces a state row.
func (s *Store) SaveAgentState(ctx context.Context, r AgentStateRow) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO agent_state(server_id, installed, version, fmt, scheduler, install_id, installed_at,
		last_sample, last_sync, cursor_traffic, cursor_sys, cursor_event, conf_hash, last_ok, err, base_period, base_rx, base_tx)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ServerID, r.Installed, r.Version, r.Fmt, r.Scheduler, r.InstallID, r.InstalledAt, r.LastSample, r.LastSync,
		r.CursorTraffic, r.CursorSys, r.CursorEvent, r.ConfHash, r.LastOK, r.Err, r.BasePeriod, r.BaseRX, r.BaseTX)
	return err
}

// ResetAgentCache forgets everything cached of a host's recordings (the state row is the caller's to rewrite).
func (s *Store) ResetAgentCache(ctx context.Context, serverID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range []string{"agent_traffic", "agent_sys", "agent_sys_hour", "agent_event", "agent_rollup"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE server_id = ?`, serverID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AgentTrafficRow is one (hour, interface) of traffic.
type AgentTrafficRow struct {
	Hour  int64
	Iface string
	RX    int64
	TX    int64
}

// PutAgentTraffic stores rows, replacing those of the same (hour, interface).
func (s *Store) PutAgentTraffic(ctx context.Context, serverID string, rows []AgentTrafficRow) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO agent_traffic(server_id, hour, iface, rx, tx) VALUES(?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, r := range rows {
		if _, err := st.ExecContext(ctx, serverID, r.Hour, r.Iface, r.RX, r.TX); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AgentTrafficSum adds up the traffic of the hours from <= hour < to (UTC seconds), all interfaces.
func (s *Store) AgentTrafficSum(ctx context.Context, serverID string, from, to int64) (rx, tx int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(rx),0), COALESCE(SUM(tx),0) FROM agent_traffic WHERE server_id = ? AND hour >= ? AND hour < ?`,
		serverID, from, to).Scan(&rx, &tx)
	return
}

// AgentTraffic lists the traffic rows of the hours from <= hour < to, oldest first.
func (s *Store) AgentTraffic(ctx context.Context, serverID string, from, to int64) ([]AgentTrafficRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT hour, iface, rx, tx FROM agent_traffic WHERE server_id = ? AND hour >= ? AND hour < ? ORDER BY hour, iface`, serverID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentTrafficRow
	for rows.Next() {
		var r AgentTrafficRow
		if err := rows.Scan(&r.Hour, &r.Iface, &r.RX, &r.TX); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AgentSysRow is one system sample.
type AgentSysRow struct {
	TS                   int64
	CPU, Load, Mem, Disk float64
}

// PutAgentSys stores samples (replacing those of the same time) and recomputes the hourly figures of the hours they
// fall in.
func (s *Store) PutAgentSys(ctx context.Context, serverID string, rows []AgentSysRow) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO agent_sys(server_id, ts, cpu, load1, mem, disk) VALUES(?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	hours := map[int64]bool{}
	for _, r := range rows {
		if _, err := st.ExecContext(ctx, serverID, r.TS, r.CPU, r.Load, r.Mem, r.Disk); err != nil {
			return err
		}
		hours[r.TS/3600*3600] = true
	}
	for h := range hours {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO agent_sys_hour(server_id, hour, cpu_avg, cpu_max, load_avg, mem_avg, disk)
			SELECT server_id, ?, AVG(cpu), MAX(cpu), AVG(load1), AVG(mem), MAX(disk) FROM agent_sys WHERE server_id = ? AND ts >= ? AND ts < ?
			GROUP BY server_id`, h, serverID, h, h+3600); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AgentSys lists the samples since a time (UTC seconds), oldest first.
func (s *Store) AgentSys(ctx context.Context, serverID string, since int64) ([]AgentSysRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ts, cpu, load1, mem, disk FROM agent_sys WHERE server_id = ? AND ts >= ? ORDER BY ts`, serverID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentSysRow
	for rows.Next() {
		var r AgentSysRow
		if err := rows.Scan(&r.TS, &r.CPU, &r.Load, &r.Mem, &r.Disk); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AgentSysHourRow is the figures of one hour (derived from the samples).
type AgentSysHourRow struct {
	Hour                    int64
	CPUAvg, CPUMax, LoadAvg float64
	MemAvg, Disk            float64
}

// AgentSysHours lists the hourly figures of the hours from <= hour < to, oldest first.
func (s *Store) AgentSysHours(ctx context.Context, serverID string, from, to int64) ([]AgentSysHourRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT hour, cpu_avg, cpu_max, load_avg, mem_avg, disk FROM agent_sys_hour WHERE server_id = ? AND hour >= ? AND hour < ? ORDER BY hour`,
		serverID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentSysHourRow
	for rows.Next() {
		var r AgentSysHourRow
		if err := rows.Scan(&r.Hour, &r.CPUAvg, &r.CPUMax, &r.LoadAvg, &r.MemAvg, &r.Disk); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AgentEventRow is one event of a host's log.
type AgentEventRow struct {
	TS      int64
	Kind    string
	Target  string
	Level   string
	Summary string
	Detail  string // JSON
}

// AddAgentEvents stores events and returns those that were new (an event is the same as one stored when time, kind and
// target are).
func (s *Store) AddAgentEvents(ctx context.Context, serverID string, rows []AgentEventRow) ([]AgentEventRow, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	st, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO agent_event(server_id, ts, kind, target, level, summary, detail) VALUES(?,?,?,?,?,?,?)`)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	var fresh []AgentEventRow
	for _, r := range rows {
		res, err := st.ExecContext(ctx, serverID, r.TS, r.Kind, r.Target, r.Level, r.Summary, r.Detail)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			fresh = append(fresh, r)
		}
	}
	return fresh, tx.Commit()
}

// AgentEventQuery selects events: Since <= ts < Until (zero = unbounded), any of Kinds and Levels (empty = all), every
// one of Words (case-insensitive) in the target, the summary or the detail, newest first.
type AgentEventQuery struct {
	Since, Until  int64
	Kinds, Levels []string
	Words         []string
	Limit, Offset int // Limit <= 0: no limit
}

func likeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// AgentEvents returns the events matching q (newest first, the page asked for) and how many match in all.
func (s *Store) AgentEvents(ctx context.Context, serverID string, q AgentEventQuery) ([]AgentEventRow, int, error) {
	where := `server_id = ?`
	args := []any{serverID}
	if q.Since > 0 {
		where += ` AND ts >= ?`
		args = append(args, q.Since)
	}
	if q.Until > 0 {
		where += ` AND ts < ?`
		args = append(args, q.Until)
	}
	in := func(col string, vals []string) {
		if len(vals) == 0 {
			return
		}
		where += ` AND ` + col + ` IN (?` + strings.Repeat(`,?`, len(vals)-1) + `)`
		for _, v := range vals {
			args = append(args, v)
		}
	}
	in("kind", q.Kinds)
	in("level", q.Levels)
	for _, w := range q.Words {
		w = strings.TrimSpace(w)
		if w == "" {
			continue
		}
		p := "%" + likeEscape(strings.ToLower(w)) + "%"
		where += ` AND (LOWER(target) LIKE ? ESCAPE '\' OR LOWER(summary) LIKE ? ESCAPE '\' OR LOWER(detail) LIKE ? ESCAPE '\')`
		args = append(args, p, p, p)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_event WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	qs := `SELECT ts, kind, target, level, summary, detail FROM agent_event WHERE ` + where + ` ORDER BY ts DESC, rowid DESC`
	if q.Limit > 0 {
		qs += ` LIMIT ? OFFSET ?`
		args = append(args, q.Limit, max(q.Offset, 0))
	}
	rows, err := s.db.QueryContext(ctx, qs, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []AgentEventRow
	for rows.Next() {
		var r AgentEventRow
		if err := rows.Scan(&r.TS, &r.Kind, &r.Target, &r.Level, &r.Summary, &r.Detail); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// AgentEventsOf lists the events of some kinds with from <= ts < to (to 0 = unbounded), oldest first.
func (s *Store) AgentEventsOf(ctx context.Context, serverID string, kinds []string, from, to int64) ([]AgentEventRow, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	args := []any{serverID, from}
	q := `SELECT ts, kind, target, level, summary, detail FROM agent_event WHERE server_id = ? AND ts >= ? AND kind IN (?` + strings.Repeat(`,?`, len(kinds)-1) + `)`
	for _, k := range kinds {
		args = append(args, k)
	}
	if to > 0 {
		q += ` AND ts < ?`
		args = append(args, to)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY ts, rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentEventRow
	for rows.Next() {
		var r AgentEventRow
		if err := rows.Scan(&r.TS, &r.Kind, &r.Target, &r.Level, &r.Summary, &r.Detail); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AgentEventCounts counts events by kind with from <= ts < to.
func (s *Store) AgentEventCounts(ctx context.Context, serverID string, from, to int64) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, COUNT(*) FROM agent_event WHERE server_id = ? AND ts >= ? AND ts < ? GROUP BY kind`, serverID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// AgentRollupRow sums up one UTC day.
type AgentRollupRow struct {
	Day          string // YYYY-MM-DD
	OnlineSec    int64  // seconds the service was recording
	OutageCount  int64
	OutageSec    int64
	RouteChanges int64
	Alerts       int64
	Boots        int64
}

// PutAgentRollup stores day rows, replacing those of the same day.
func (s *Store) PutAgentRollup(ctx context.Context, serverID string, rows []AgentRollupRow) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO agent_rollup(server_id, day, online_sec, outage_count, outage_sec, route_changes, alerts, boots)
			VALUES(?,?,?,?,?,?,?,?)`, serverID, r.Day, r.OnlineSec, r.OutageCount, r.OutageSec, r.RouteChanges, r.Alerts, r.Boots); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AgentRollups lists the day rows from a day (YYYY-MM-DD, "" = all) on, oldest first.
func (s *Store) AgentRollups(ctx context.Context, serverID, fromDay string) ([]AgentRollupRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT day, online_sec, outage_count, outage_sec, route_changes, alerts, boots FROM agent_rollup
		WHERE server_id = ? AND day >= ? ORDER BY day`, serverID, fromDay)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentRollupRow
	for rows.Next() {
		var r AgentRollupRow
		if err := rows.Scan(&r.Day, &r.OnlineSec, &r.OutageCount, &r.OutageSec, &r.RouteChanges, &r.Alerts, &r.Boots); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PruneAgent applies the retention of the cache to one host: events 400 days and at most 20000, 5-minute samples 14
// days, hourly figures, traffic and roll-ups 400 days.
func (s *Store) PruneAgent(ctx context.Context, serverID string, now time.Time) error {
	day := int64(24 * 3600)
	cut := func(days int) int64 { return now.Unix() - int64(days)*day }
	steps := []struct {
		q    string
		args []any
	}{
		{`DELETE FROM agent_event WHERE server_id = ? AND ts < ?`, []any{serverID, cut(AgentEventKeepDays)}},
		{`DELETE FROM agent_event WHERE server_id = ? AND rowid NOT IN (SELECT rowid FROM agent_event WHERE server_id = ? ORDER BY ts DESC, rowid DESC LIMIT ?)`,
			[]any{serverID, serverID, AgentEventKeepMax}},
		{`DELETE FROM agent_sys WHERE server_id = ? AND ts < ?`, []any{serverID, cut(AgentSysKeepDays)}},
		{`DELETE FROM agent_sys_hour WHERE server_id = ? AND hour < ?`, []any{serverID, cut(AgentSysHourKeepDays)}},
		{`DELETE FROM agent_traffic WHERE server_id = ? AND hour < ?`, []any{serverID, cut(AgentTrafficKeepDays)}},
		{`DELETE FROM agent_rollup WHERE server_id = ? AND day < ?`, []any{serverID, time.Unix(cut(AgentRollupKeepDays), 0).UTC().Format("2006-01-02")}},
	}
	for _, st := range steps {
		if _, err := s.db.ExecContext(ctx, st.q, st.args...); err != nil {
			return err
		}
	}
	return nil
}
