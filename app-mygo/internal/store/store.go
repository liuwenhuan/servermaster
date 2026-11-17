// Package store is the local SQLite database (shared/schema.sql). It never holds credentials;
// Server.SecretRef points into the OS keychain.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/vpsmaster/app-mygo/internal/appdir"
	"github.com/vpsmaster/shared"
	_ "modernc.org/sqlite"
)

// Store wraps the database handle.
type Store struct {
	db   *sql.DB
	path string
}

// Path is the database file.
func (s *Store) Path() string { return s.path }

// Open opens (creating if needed) the database at path and applies the schema.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	if path == ":memory:" {
		db.SetMaxOpenConns(1) // each connection would get its own empty in-memory database
	}
	if _, err := db.Exec(string(shared.Read("schema.sql"))); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return &Store{db: db, path: path}, nil
}

// migrate brings a database created by an older version up to the current schema. CREATE TABLE IF NOT EXISTS leaves
// an existing table as it was, so columns added later are added here.
func migrate(db *sql.DB) error {
	have := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM pragma_table_info('server')`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		have[n] = true
	}
	rows.Close()
	if !have["proxy_id"] {
		if _, err := db.Exec(`ALTER TABLE server ADD COLUMN proxy_id TEXT`); err != nil {
			return err
		}
	}
	return nil
}

// DefaultPath is ~/.local/share/servermaster/servermaster.db (or the OS equivalent).
func DefaultPath() string {
	return filepath.Join(appdir.DataDir(), appdir.DBFile)
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Server is one managed server.
type Server struct {
	ID         string   `json:"id"`
	Alias      string   `json:"alias"`
	Group      string   `json:"group"`
	Tags       []string `json:"tags"`
	OSFamily   string   `json:"os_family"`
	Host       string   `json:"host"`
	Port       int      `json:"port"`
	Username   string   `json:"username"`
	AuthType   string   `json:"auth_type"`
	KeyPath    string   `json:"key_path"`
	SecretRef  string   `json:"secret_ref"`
	JumpID     string   `json:"jump_id"`
	ProxyID    string   `json:"proxy_id"` // app proxy (netproxy) the SSH connection goes through; exclusive with JumpID
	HostKeyFP  string   `json:"hostkey_fp"`
	Country    string   `json:"country"`
	City       string   `json:"city"`
	Provider   string   `json:"provider"`
	ConsoleURL string   `json:"console_url"`
	RenewURL   string   `json:"renew_url"`
	Note       string   `json:"note"`
	Sort       int      `json:"sort"`
	CreatedAt  int64    `json:"created_at"`
}

const serverCols = `s.id, s.alias, COALESCE(g.name,''), s.tags, s.os_family, s.host, s.port, s.username, s.auth_type,
  COALESCE(s.key_path,''), COALESCE(s.secret_ref,''), COALESCE(s.jump_server_id,''), COALESCE(s.proxy_id,''), COALESCE(s.hostkey_fp,''),
  COALESCE(s.country,''), COALESCE(s.city,''), COALESCE(s.provider,''), COALESCE(s.console_url,''), COALESCE(s.renew_url,''),
  s.note, s.sort, s.created_at`

func scanServer(row interface{ Scan(...any) error }) (Server, error) {
	var sv Server
	var tags string
	err := row.Scan(&sv.ID, &sv.Alias, &sv.Group, &tags, &sv.OSFamily, &sv.Host, &sv.Port, &sv.Username, &sv.AuthType,
		&sv.KeyPath, &sv.SecretRef, &sv.JumpID, &sv.ProxyID, &sv.HostKeyFP, &sv.Country, &sv.City, &sv.Provider, &sv.ConsoleURL, &sv.RenewURL,
		&sv.Note, &sv.Sort, &sv.CreatedAt)
	if err == nil {
		err = json.Unmarshal([]byte(tags), &sv.Tags)
	}
	return sv, err
}

// Servers lists servers ordered by group order, then server order, then alias.
func (s *Store) Servers(ctx context.Context) ([]Server, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+serverCols+` FROM server s LEFT JOIN server_group g ON g.id = s.group_id
		ORDER BY COALESCE(g.sort, 1e9), g.name, s.sort, s.alias`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Server
	for rows.Next() {
		sv, err := scanServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sv)
	}
	return out, rows.Err()
}

// ErrNotFound is returned for a missing row.
var ErrNotFound = errors.New("not found")

// Server returns one server.
func (s *Store) Server(ctx context.Context, id string) (Server, error) {
	sv, err := scanServer(s.db.QueryRowContext(ctx, `SELECT `+serverCols+` FROM server s LEFT JOIN server_group g ON g.id = s.group_id WHERE s.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return sv, ErrNotFound
	}
	return sv, err
}

// Groups lists group names in display order.
func (s *Store) Groups(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM server_group ORDER BY sort, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) groupID(ctx context.Context, tx *sql.Tx, name string) (any, error) {
	if name == "" {
		return nil, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO server_group(name, sort) VALUES(?, (SELECT COALESCE(MAX(sort),0)+1 FROM server_group))`, name); err != nil {
		return nil, err
	}
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM server_group WHERE name = ?`, name).Scan(&id)
	return id, err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// SaveServer inserts or updates a server (by ID). CreatedAt is set on insert when zero.
func (s *Store) SaveServer(ctx context.Context, sv Server) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	gid, err := s.groupID(ctx, tx, sv.Group)
	if err != nil {
		return err
	}
	if sv.CreatedAt == 0 {
		sv.CreatedAt = time.Now().Unix()
	}
	if sv.Tags == nil {
		sv.Tags = []string{}
	}
	tags, _ := json.Marshal(sv.Tags)
	if sv.Port == 0 {
		sv.Port = 22
	}
	if sv.OSFamily == "" {
		sv.OSFamily = "linux"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO server(id, alias, group_id, tags, os_family, host, port, username, auth_type, key_path,
		secret_ref, jump_server_id, proxy_id, hostkey_fp, country, city, provider, console_url, renew_url, note, sort, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET alias=excluded.alias, group_id=excluded.group_id, tags=excluded.tags, os_family=excluded.os_family,
		host=excluded.host, port=excluded.port, username=excluded.username, auth_type=excluded.auth_type, key_path=excluded.key_path,
		secret_ref=excluded.secret_ref, jump_server_id=excluded.jump_server_id, proxy_id=excluded.proxy_id, hostkey_fp=excluded.hostkey_fp, country=excluded.country,
		city=excluded.city, provider=excluded.provider, console_url=excluded.console_url, renew_url=excluded.renew_url, note=excluded.note,
		sort=excluded.sort`,
		sv.ID, sv.Alias, gid, string(tags), sv.OSFamily, sv.Host, sv.Port, sv.Username, sv.AuthType, nullable(sv.KeyPath),
		nullable(sv.SecretRef), nullable(sv.JumpID), nullable(sv.ProxyID), nullable(sv.HostKeyFP), nullable(sv.Country), nullable(sv.City), nullable(sv.Provider),
		nullable(sv.ConsoleURL), nullable(sv.RenewURL), sv.Note, sv.Sort, sv.CreatedAt)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ServersUsingProxy lists the servers whose SSH connection goes through the proxy.
func (s *Store) ServersUsingProxy(ctx context.Context, proxyID string) ([]Server, error) {
	all, err := s.Servers(ctx)
	if err != nil {
		return nil, err
	}
	var out []Server
	for _, sv := range all {
		if proxyID != "" && sv.ProxyID == proxyID {
			out = append(out, sv)
		}
	}
	return out, nil
}

// ClearProxyRef makes the servers that used the proxy connect directly again and returns how many there were.
func (s *Store) ClearProxyRef(ctx context.Context, proxyID string) (int, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE server SET proxy_id = NULL WHERE proxy_id = ?`, proxyID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// DeleteServer removes a server and everything that belongs to it.
func (s *Store) DeleteServer(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM server WHERE id = ?`, id)
	return err
}

// SetHostKey stores a trusted host key fingerprint.
func (s *Store) SetHostKey(ctx context.Context, id, fp string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE server SET hostkey_fp = ? WHERE id = ?`, fp, id)
	return err
}

// SaveSysinfo stores the raw sysinfo JSON.
func (s *Store) SaveSysinfo(ctx context.Context, id string, js []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sysinfo(server_id, json, updated_at) VALUES(?,?,?)
		ON CONFLICT(server_id) DO UPDATE SET json=excluded.json, updated_at=excluded.updated_at`, id, string(js), time.Now().Unix())
	return err
}

// Sysinfo returns the stored sysinfo JSON and when it was taken.
func (s *Store) Sysinfo(ctx context.Context, id string) ([]byte, time.Time, error) {
	var js string
	var ts int64
	err := s.db.QueryRowContext(ctx, `SELECT json, updated_at FROM sysinfo WHERE server_id = ?`, id).Scan(&js, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, ErrNotFound
	}
	return []byte(js), time.Unix(ts, 0), err
}

// Sample is one computed metric point.
type Sample struct {
	TS        int64
	CPU       *float64
	MemUsed   int64
	MemTotal  int64
	DiskUsed  int64
	DiskTotal int64
	Load1     float64
	RXBps     *float64
	TXBps     *float64
}

// AddSample stores a metric point.
func (s *Store) AddSample(ctx context.Context, id string, p Sample) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO metric_sample(server_id, ts, cpu, mem_used, mem_total, disk_used, disk_total, load1, net_rx_bps, net_tx_bps)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, id, p.TS, p.CPU, p.MemUsed, p.MemTotal, p.DiskUsed, p.DiskTotal, p.Load1, p.RXBps, p.TXBps)
	return err
}

// Samples returns points since a time, oldest first.
func (s *Store) Samples(ctx context.Context, id string, since int64) ([]Sample, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ts, cpu, COALESCE(mem_used,0), COALESCE(mem_total,0), COALESCE(disk_used,0), COALESCE(disk_total,0),
		COALESCE(load1,0), net_rx_bps, net_tx_bps FROM metric_sample WHERE server_id = ? AND ts >= ? ORDER BY ts`, id, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Sample
	for rows.Next() {
		var p Sample
		if err := rows.Scan(&p.TS, &p.CPU, &p.MemUsed, &p.MemTotal, &p.DiskUsed, &p.DiskTotal, &p.Load1, &p.RXBps, &p.TXBps); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PruneSamples deletes raw points older than the cutoff.
func (s *Store) PruneSamples(ctx context.Context, before int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM metric_sample WHERE ts < ?`, before)
	return err
}

// Billing is a server's cost and renewal data.
type Billing struct {
	ServerID     string  `json:"server_id"`
	Price        float64 `json:"price"`
	Currency     string  `json:"currency"`
	CycleMonths  int     `json:"cycle_months"`
	NextDue      string  `json:"next_due"`
	AutoRenew    bool    `json:"auto_renew"`
	RemindDays   []int   `json:"remind_days"`
	TrafficQuota int64   `json:"traffic_quota"`
	TrafficMode  string  `json:"traffic_mode"`
	BillingDay   int     `json:"billing_day"`
}

// SaveBilling upserts billing data.
func (s *Store) SaveBilling(ctx context.Context, b Billing) error {
	if b.RemindDays == nil {
		b.RemindDays = []int{7, 3, 1}
	}
	if b.TrafficMode == "" {
		b.TrafficMode = "both"
	}
	if b.BillingDay == 0 {
		b.BillingDay = 1
	}
	rd, _ := json.Marshal(b.RemindDays)
	var quota any
	if b.TrafficQuota > 0 {
		quota = b.TrafficQuota
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO billing(server_id, price, currency, cycle_months, next_due, auto_renew, remind_days, traffic_quota, traffic_mode, billing_day)
		VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(server_id) DO UPDATE SET price=excluded.price, currency=excluded.currency,
		cycle_months=excluded.cycle_months, next_due=excluded.next_due, auto_renew=excluded.auto_renew, remind_days=excluded.remind_days,
		traffic_quota=excluded.traffic_quota, traffic_mode=excluded.traffic_mode, billing_day=excluded.billing_day`,
		b.ServerID, b.Price, b.Currency, b.CycleMonths, b.NextDue, b.AutoRenew, string(rd), quota, b.TrafficMode, b.BillingDay)
	return err
}

// AllBilling returns billing rows keyed by server id.
func (s *Store) AllBilling(ctx context.Context) (map[string]Billing, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT server_id, price, currency, cycle_months, next_due, auto_renew, remind_days,
		COALESCE(traffic_quota,0), traffic_mode, billing_day FROM billing`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Billing{}
	for rows.Next() {
		var b Billing
		var rd string
		if err := rows.Scan(&b.ServerID, &b.Price, &b.Currency, &b.CycleMonths, &b.NextDue, &b.AutoRenew, &rd, &b.TrafficQuota, &b.TrafficMode, &b.BillingDay); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(rd), &b.RemindDays)
		out[b.ServerID] = b
	}
	return out, rows.Err()
}

// Setting reads a setting, returning def when unset.
func (s *Store) Setting(ctx context.Context, key, def string) string {
	var v string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM setting WHERE key = ?`, key).Scan(&v); err != nil {
		return def
	}
	return v
}

// SetSetting writes a setting.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO setting(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// SetServerOrder gives the servers the sort position of their place in ids (the order they show in within a group).
func (s *Store) SetServerOrder(ctx context.Context, ids []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE server SET sort = ? WHERE id = ?`, i, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
