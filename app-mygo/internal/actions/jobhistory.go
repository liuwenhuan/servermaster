package actions

// The execution history of a host (spec/design/cmd-history.md): what ran there through the command panel or the
// assistant, and how it ended. Read-only; titles, commands and output come masked from core.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func init() { register(jobHistoryActions) }

// jobDetailOutput is how much of a server's stored output ops.job_detail returns (the end of it).
const jobDetailOutput = 8 << 10

func jobHistoryActions() []Action {
	return []Action{
		{
			Domain: "ops", Op: "job_history",
			Summary: "List the command runs on one server (newest first): run id, time, title (template name or first line of the command), source (user or assistant), this server's status, exit code and seconds, and how many servers the run had. Read one with ops.job_detail.",
			Params: []Param{
				{Name: "server", Type: String, Required: true, Desc: "Server alias."},
				{Name: "limit", Type: Int, Default: 20, Desc: "Most runs to list (1-100)."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("读取 %s 的指令执行历史"), a.Str("server"))
			},
			Covers: []string{"JobHistory"},
			Run:    jobHistory,
		},
		{
			Domain: "ops", Op: "job_detail",
			Summary: "Read one command run from the history: the command or template with its arguments, and every server's status, exit code, seconds and output (the last 8 KB of what was kept). `server` limits it to one server.",
			Params: []Param{
				{Name: "job", Type: String, Required: true, Desc: "Run id from ops.job_history."},
				{Name: "server", Type: String, Desc: "Server alias: only this server's share."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("查看执行记录 %s"), a.Str("job"))
			},
			Covers: []string{"JobDetail"},
			Run:    jobDetail,
		},
	}
}

func jobHistory(ctx context.Context, e *Env, a Args) (Result, error) {
	targets, err := opsServers(ctx, e, []string{a.Str("server")}, false)
	if err != nil {
		return Result{}, err
	}
	limit := a.Int("limit")
	if limit <= 0 {
		limit = 20
	}
	list, err := e.Core.JobHistory(ctx, targets[0].ID, min(limit, 100))
	if err != nil {
		return Result{}, err
	}
	type row struct {
		ID       string  `json:"id"`
		Time     string  `json:"time"`
		Title    string  `json:"title"`
		Kind     string  `json:"kind"`
		Source   string  `json:"source"`
		Status   string  `json:"status"`
		ExitCode *int    `json:"exit_code,omitempty"`
		Seconds  float64 `json:"seconds,omitempty"`
		Servers  int     `json:"servers"`
	}
	out := make([]row, 0, len(list))
	for _, j := range list {
		r := row{ID: j.ID, Time: time.Unix(j.CreatedAt, 0).Format(time.RFC3339), Title: j.Title, Kind: j.Kind, Source: j.Source,
			Status: jobStatus(j), Servers: j.Servers}
		if j.OK+j.Failed > 0 {
			code := j.ExitCode
			r.ExitCode = &code
		}
		if j.Started > 0 && j.Ended >= j.Started {
			r.Seconds = float64(j.Ended - j.Started)
		}
		out = append(out, r)
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("%d 条记录"), len(out)), Data: out}, nil
}

// jobStatus is the server's status in a listed job.
func jobStatus(j store.ServerJobs) string {
	switch {
	case j.Pending() > 0:
		return "running"
	case j.Failed > 0:
		return "failed"
	case j.Cancelled > 0:
		return "cancelled"
	case j.OK > 0:
		return "ok"
	case j.Skipped > 0:
		return "skipped"
	}
	return "unknown"
}

func jobDetail(ctx context.Context, e *Env, a Args) (Result, error) {
	only := ""
	if al := a.Str("server"); al != "" {
		targets, err := opsServers(ctx, e, []string{al}, false)
		if err != nil {
			return Result{}, err
		}
		only = targets[0].ID
	}
	j, runs, err := e.Core.JobDetail(ctx, a.Str("job"))
	if errors.Is(err, store.ErrNotFound) {
		return Result{}, fail("not_found", ErrBadArgs, "no run %q in the history (ids come from ops.job_history)", a.Str("job"))
	}
	if err != nil {
		return Result{}, err
	}
	type run struct {
		Server   string  `json:"server"`
		Status   string  `json:"status"`
		ExitCode *int    `json:"exit_code,omitempty"`
		Seconds  float64 `json:"seconds,omitempty"`
		Output   string  `json:"output"`
	}
	data := map[string]any{"id": j.ID, "time": time.Unix(j.CreatedAt, 0).Format(time.RFC3339), "title": j.Title, "kind": j.Kind, "source": j.Source}
	if j.Command != "" {
		data["command"] = j.Command
	}
	if j.TemplateID != "" {
		data["template"], data["params"] = j.TemplateID, j.Params
	}
	out := []run{}
	for _, r := range runs {
		if only != "" && r.ServerID != only {
			continue
		}
		name := r.Alias
		if name == "" {
			name = r.ServerID
		}
		o := r.Output
		if len(o) > jobDetailOutput {
			o = "…" + strings.ToValidUTF8(o[len(o)-jobDetailOutput:], "")
		}
		x := run{Server: name, Status: r.Status, ExitCode: r.ExitCode, Output: o}
		if r.StartedAt > 0 && r.EndedAt >= r.StartedAt {
			x.Seconds = float64(r.EndedAt - r.StartedAt)
		}
		out = append(out, x)
	}
	data["runs"] = out
	return Result{Summary: fmt.Sprintf(i18n.Tr("%s · %d 台"), j.Title, len(out)), Data: data}, nil
}
