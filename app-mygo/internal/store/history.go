package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Job is one execution (a batch run or an assistant action).
type Job struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"` // template | command | test
	Title      string         `json:"title"`
	TemplateID string         `json:"template_id"`
	Command    string         `json:"command"`
	Params     map[string]any `json:"params"`
	Source     string         `json:"source"` // user | assistant
	CreatedAt  int64          `json:"created_at"`
}

// JobRun is one server's share of a job.
type JobRun struct {
	ID        int64  `json:"id"`
	JobID     string `json:"job_id"`
	ServerID  string `json:"server_id"`
	Alias     string `json:"alias"`  // filled when reading
	Status    string `json:"status"` // queued | running | ok | failed | skipped | cancelled
	ExitCode  *int   `json:"exit_code"`
	StartedAt int64  `json:"started_at"`
	EndedAt   int64  `json:"ended_at"`
	Output    string `json:"output"`
}

// JobSummary is a list row: the job and its counts per status.
type JobSummary struct {
	Job
	Total, OK, Failed, Skipped, Cancelled int
}

// SaveJob inserts or replaces a job header.
func (s *Store) SaveJob(ctx context.Context, j Job) error {
	if j.CreatedAt == 0 {
		j.CreatedAt = time.Now().Unix()
	}
	if j.Params == nil {
		j.Params = map[string]any{}
	}
	p, _ := json.Marshal(j.Params)
	_, err := s.db.ExecContext(ctx, `INSERT INTO job(id, kind, title, template_id, command, params, source, created_at) VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, title=excluded.title, template_id=excluded.template_id,
		command=excluded.command, params=excluded.params, source=excluded.source`,
		j.ID, j.Kind, j.Title, nullable(j.TemplateID), nullable(j.Command), string(p), j.Source, j.CreatedAt)
	return err
}

// SaveJobRun inserts a run (ID == 0) or updates it, and returns its id.
func (s *Store) SaveJobRun(ctx context.Context, r JobRun) (int64, error) {
	var code, st, en any
	if r.ExitCode != nil {
		code = *r.ExitCode
	}
	if r.StartedAt != 0 {
		st = r.StartedAt
	}
	if r.EndedAt != 0 {
		en = r.EndedAt
	}
	if r.ID == 0 {
		res, err := s.db.ExecContext(ctx, `INSERT INTO job_run(job_id, server_id, status, exit_code, started_at, ended_at, output) VALUES(?,?,?,?,?,?,?)`,
			r.JobID, r.ServerID, r.Status, code, st, en, r.Output)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	_, err := s.db.ExecContext(ctx, `UPDATE job_run SET status=?, exit_code=?, started_at=?, ended_at=?, output=? WHERE id=?`,
		r.Status, code, st, en, r.Output, r.ID)
	return r.ID, err
}

// ListJobs returns jobs newest first with per-status counts.
func (s *Store) ListJobs(ctx context.Context, limit, offset int) ([]JobSummary, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT j.id, j.kind, j.title, COALESCE(j.template_id,''), COALESCE(j.command,''), j.params, j.source, j.created_at,
		COUNT(r.id), COALESCE(SUM(r.status='ok'),0), COALESCE(SUM(r.status='failed'),0), COALESCE(SUM(r.status='skipped'),0), COALESCE(SUM(r.status='cancelled'),0)
		FROM job j LEFT JOIN job_run r ON r.job_id = j.id GROUP BY j.id ORDER BY j.created_at DESC, j.rowid DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JobSummary
	for rows.Next() {
		var js JobSummary
		var params string
		if err := rows.Scan(&js.ID, &js.Kind, &js.Title, &js.TemplateID, &js.Command, &params, &js.Source, &js.CreatedAt,
			&js.Total, &js.OK, &js.Failed, &js.Skipped, &js.Cancelled); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(params), &js.Params)
		out = append(out, js)
	}
	return out, rows.Err()
}

// ListJobsFor returns, newest first, the jobs that ran on any of the servers, with the counts and the time span of
// those servers' runs only (Started is the earliest start, Ended the latest end, 0 when none). Servers is how many
// servers the whole job had.
func (s *Store) ListJobsFor(ctx context.Context, serverIDs []string, limit, offset int) ([]ServerJobs, error) {
	if len(serverIDs) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	in := strings.Repeat("?,", len(serverIDs))
	in = in[:len(in)-1]
	args := make([]any, 0, len(serverIDs)+2)
	for _, id := range serverIDs {
		args = append(args, id)
	}
	args = append(args, limit, offset)
	rows, err := s.db.QueryContext(ctx, `SELECT j.id, j.kind, j.title, COALESCE(j.template_id,''), COALESCE(j.command,''), j.params, j.source, j.created_at,
		COUNT(r.id), COALESCE(SUM(r.status='ok'),0), COALESCE(SUM(r.status='failed'),0), COALESCE(SUM(r.status='skipped'),0), COALESCE(SUM(r.status='cancelled'),0),
		COALESCE(MIN(r.started_at),0), COALESCE(MAX(r.ended_at),0), COALESCE(MAX(r.exit_code),0),
		(SELECT COUNT(*) FROM job_run a WHERE a.job_id = j.id)
		FROM job j JOIN job_run r ON r.job_id = j.id AND r.server_id IN (`+in+`)
		GROUP BY j.id ORDER BY j.created_at DESC, j.rowid DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ServerJobs
	for rows.Next() {
		var js ServerJobs
		var params string
		if err := rows.Scan(&js.ID, &js.Kind, &js.Title, &js.TemplateID, &js.Command, &params, &js.Source, &js.CreatedAt,
			&js.Total, &js.OK, &js.Failed, &js.Skipped, &js.Cancelled, &js.Started, &js.Ended, &js.ExitCode, &js.Servers); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(params), &js.Params)
		out = append(out, js)
	}
	return out, rows.Err()
}

// ServerJobs is a row of ListJobsFor.
type ServerJobs struct {
	JobSummary
	Started, Ended int64 // span of the listed servers' runs (unix seconds)
	ExitCode       int   // the highest exit code among them
	Servers        int   // servers in the whole job
}

// Pending is how many of the listed runs have not finished (queued or running).
func (j ServerJobs) Pending() int { return j.Total - j.OK - j.Failed - j.Skipped - j.Cancelled }

// TrimJobs keeps the newest `keep` jobs and deletes the ones created before the cutoff (unix seconds).
func (s *Store) TrimJobs(ctx context.Context, keep int, before int64) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM job WHERE created_at < ?`, before); err != nil {
		return err
	}
	if keep <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM job WHERE id NOT IN (SELECT id FROM job ORDER BY created_at DESC, rowid DESC LIMIT ?)`, keep)
	return err
}

// GetJob returns a job with its runs in server order of insertion.
func (s *Store) GetJob(ctx context.Context, id string) (Job, []JobRun, error) {
	var j Job
	var params string
	err := s.db.QueryRowContext(ctx, `SELECT id, kind, title, COALESCE(template_id,''), COALESCE(command,''), params, source, created_at FROM job WHERE id = ?`, id).
		Scan(&j.ID, &j.Kind, &j.Title, &j.TemplateID, &j.Command, &params, &j.Source, &j.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return j, nil, ErrNotFound
	}
	if err != nil {
		return j, nil, err
	}
	_ = json.Unmarshal([]byte(params), &j.Params)
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.job_id, r.server_id, COALESCE(sv.alias,''), r.status, r.exit_code,
		COALESCE(r.started_at,0), COALESCE(r.ended_at,0), r.output FROM job_run r LEFT JOIN server sv ON sv.id = r.server_id WHERE r.job_id = ? ORDER BY r.id`, id)
	if err != nil {
		return j, nil, err
	}
	defer rows.Close()
	var runs []JobRun
	for rows.Next() {
		var r JobRun
		var code sql.NullInt64
		if err := rows.Scan(&r.ID, &r.JobID, &r.ServerID, &r.Alias, &r.Status, &code, &r.StartedAt, &r.EndedAt, &r.Output); err != nil {
			return j, nil, err
		}
		if code.Valid {
			c := int(code.Int64)
			r.ExitCode = &c
		}
		runs = append(runs, r)
	}
	return j, runs, rows.Err()
}

// DeleteJob removes a job and its runs.
func (s *Store) DeleteJob(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM job WHERE id = ?`, id)
	return err
}

// PruneJobs deletes jobs created before the cutoff.
func (s *Store) PruneJobs(ctx context.Context, before int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM job WHERE created_at < ?`, before)
	return err
}

// TemplateRow is a template as stored; Params and Scripts are JSON. The templates package converts it.
type TemplateRow struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Group     string `json:"group"`
	Risk      string `json:"risk"`
	Params    string `json:"params"`
	Scripts   string `json:"scripts"`
	Builtin   bool   `json:"builtin"`
	UpdatedAt int64  `json:"updated_at"`
}

// Templates lists stored templates (user ones; built-ins live in shared/templates).
func (s *Store) Templates(ctx context.Context) ([]TemplateRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, grp, risk, params, scripts, builtin, updated_at FROM template ORDER BY grp, name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TemplateRow
	for rows.Next() {
		var t TemplateRow
		if err := rows.Scan(&t.ID, &t.Name, &t.Group, &t.Risk, &t.Params, &t.Scripts, &t.Builtin, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveTemplate upserts a template row.
func (s *Store) SaveTemplate(ctx context.Context, t TemplateRow) error {
	if t.Params == "" {
		t.Params = "[]"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO template(id, name, grp, risk, params, scripts, builtin, updated_at) VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, grp=excluded.grp, risk=excluded.risk, params=excluded.params,
		scripts=excluded.scripts, builtin=excluded.builtin, updated_at=excluded.updated_at`,
		t.ID, t.Name, t.Group, t.Risk, t.Params, t.Scripts, t.Builtin, time.Now().Unix())
	return err
}

// DeleteTemplate removes a stored template.
func (s *Store) DeleteTemplate(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM template WHERE id = ?`, id)
	return err
}

// Provider is a language-model endpoint. The API key is in the keychain under SecretRef, never here.
type Provider struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"` // openai | anthropic
	Name      string `json:"name"`
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	SecretRef string `json:"secret_ref"`
	Trusted   bool   `json:"trusted"` // local model: skip L1/L2 redaction
	Sort      int    `json:"sort"`
}

const settingDefaultProvider = "llm.default_provider"

// Providers lists providers in display order.
func (s *Store) Providers(ctx context.Context) ([]Provider, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, name, base_url, model, COALESCE(secret_ref,''), trusted, sort FROM llm_provider ORDER BY sort, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Provider
	for rows.Next() {
		var p Provider
		if err := rows.Scan(&p.ID, &p.Kind, &p.Name, &p.BaseURL, &p.Model, &p.SecretRef, &p.Trusted, &p.Sort); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Provider returns one provider.
func (s *Store) Provider(ctx context.Context, id string) (Provider, error) {
	var p Provider
	err := s.db.QueryRowContext(ctx, `SELECT id, kind, name, base_url, model, COALESCE(secret_ref,''), trusted, sort FROM llm_provider WHERE id = ?`, id).
		Scan(&p.ID, &p.Kind, &p.Name, &p.BaseURL, &p.Model, &p.SecretRef, &p.Trusted, &p.Sort)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// SaveProvider upserts a provider.
func (s *Store) SaveProvider(ctx context.Context, p Provider) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO llm_provider(id, kind, name, base_url, model, secret_ref, trusted, sort) VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, name=excluded.name, base_url=excluded.base_url, model=excluded.model,
		secret_ref=excluded.secret_ref, trusted=excluded.trusted, sort=excluded.sort`,
		p.ID, p.Kind, p.Name, p.BaseURL, p.Model, nullable(p.SecretRef), p.Trusted, p.Sort)
	return err
}

// DeleteProvider removes a provider and clears the default if it was the default.
func (s *Store) DeleteProvider(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM llm_provider WHERE id = ?`, id); err != nil {
		return err
	}
	if s.Setting(ctx, settingDefaultProvider, "") == id {
		_, err := s.db.ExecContext(ctx, `DELETE FROM setting WHERE key = ?`, settingDefaultProvider)
		return err
	}
	return nil
}

// SetDefaultProvider marks the provider used by new assistant sessions.
func (s *Store) SetDefaultProvider(ctx context.Context, id string) error {
	if _, err := s.Provider(ctx, id); err != nil {
		return err
	}
	return s.SetSetting(ctx, settingDefaultProvider, id)
}

// DefaultProviderID returns the default provider id, or the first provider when none is marked, or "".
func (s *Store) DefaultProviderID(ctx context.Context) string {
	if id := s.Setting(ctx, settingDefaultProvider, ""); id != "" {
		if _, err := s.Provider(ctx, id); err == nil {
			return id
		}
	}
	list, err := s.Providers(ctx)
	if err != nil || len(list) == 0 {
		return ""
	}
	return list[0].ID
}

// ChatMessage is one audited message exactly as it was sent to (or received from) the model.
type ChatMessage struct {
	ID       int64  `json:"id"`
	Role     string `json:"role"` // system | user | assistant | tool
	Content  string `json:"content"`
	ToolJSON string `json:"tool_json"`
	TS       int64  `json:"ts"`
}

// CreateChatSession registers a session; scope is a server id or "" for all/selection.
func (s *Store) CreateChatSession(ctx context.Context, id, scope, providerID string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO chat_session(id, scope, provider_id, created_at) VALUES(?,?,?,?)`,
		id, nullable(scope), nullable(providerID), time.Now().Unix())
	return err
}

// AddChatMessage appends an audit row.
func (s *Store) AddChatMessage(ctx context.Context, session, role, content, toolJSON string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO chat_message(session_id, role, content, tool_json, ts) VALUES(?,?,?,?,?)`,
		session, role, content, nullable(toolJSON), time.Now().Unix())
	return err
}

// ChatMessages returns a session's audit rows in order.
func (s *Store) ChatMessages(ctx context.Context, session string) ([]ChatMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, role, content, COALESCE(tool_json,''), ts FROM chat_message WHERE session_id = ? ORDER BY id`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatMessage
	for rows.Next() {
		var m ChatMessage
		if err := rows.Scan(&m.ID, &m.Role, &m.Content, &m.ToolJSON, &m.TS); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SaveRedactEntry stores one (already encrypted) placeholder mapping of a session.
func (s *Store) SaveRedactEntry(ctx context.Context, session, placeholder, kind string, enc []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO redact_map(session_id, placeholder, kind, value_enc) VALUES(?,?,?,?)`, session, placeholder, kind, enc)
	return err
}

// RedactEntries returns a session's encrypted mappings, placeholder -> ciphertext.
func (s *Store) RedactEntries(ctx context.Context, session string) (map[string][]byte, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT placeholder, value_enc FROM redact_map WHERE session_id = ?`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]byte{}
	for rows.Next() {
		var ph string
		var b []byte
		if err := rows.Scan(&ph, &b); err != nil {
			return nil, err
		}
		out[ph] = b
	}
	return out, rows.Err()
}

// DeleteChatSession removes a session with its messages and mappings.
func (s *Store) DeleteChatSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM chat_session WHERE id = ?`, id)
	return err
}
