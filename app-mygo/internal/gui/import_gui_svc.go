package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// The import flow of files dropped on the window (design 3.4, 3.6): a plan is made on this machine (nothing is
// changed), the user looks at it in the import window, and the commit goes through the same actions the assistant
// and MCP use (registry.Call), so risk and audit are the ones the actions declare.

// igFieldKeys are the fields of a host a list column can be mapped to, in the order the window shows them.
var igFieldKeys = []string{"alias", "host", "port", "username", "group", "provider", "note"}

func igFieldLabel(k string) string {
	switch k {
	case "alias":
		return tr("别名")
	case "host":
		return tr("地址")
	case "port":
		return tr("端口")
	case "username":
		return tr("用户")
	case "provider":
		return tr("服务商")
	case "group":
		return tr("分组")
	case "note":
		return tr("备注")
	}
	return k
}

// igItem is one line the user ticks: an SSH host, a bill entry.
type igItem struct {
	ID       string
	Label    string
	Sub      string
	On       bool
	Disabled bool     // cannot be chosen (exists already, …)
	Note     string   // why it is disabled, or a warning
	Choices  []string // bill entries matching several hosts: the user picks
	Pick     string   // the chosen one of Choices
	Value    string   // what was recognised (an amount, a date): shown so it can be checked
}

// igFinding is a lint line of a command.
type igFinding struct{ Level, Where, Message string }

// igPlan is what a file would do, as the window shows it.
type igPlan struct {
	Kind      fgImport
	Path      string
	Name      string
	Risk      risk.Level
	Encrypted bool     // backup: needs a password
	Facts     []string // summary lines
	// host list
	Cols      []string // columns of the file (never a secret one)
	Rows      [][]string
	Total     int
	Map       map[string]string // field key -> column name ("" = none)
	Dup       string            // "skip" or "update"
	Group     string
	Dupes     int
	Secrets   int      // columns left out of the preview because they hold passwords
	Fields    []string // the fields the preview rows hold, in that order (empty: Cols)
	Status    []igRowInfo
	PwCol     bool // the file has a password column: those go to the keychain, never shown
	Passwords int
	WithPw    bool
	// ssh config, bill
	Items []*igItem
	// backup
	RestoreSecrets bool
	// command
	CmdName  string
	Existing string
	Errors   int
	Warnings int
	Findings []igFinding
	Dry      []string // lines of the trial run
}

// igRowInfo is the state of a preview row.
type igRowInfo struct {
	Line         int
	Status, Note string
}

// igOpts are what the user changed in the window and the plan has to be made again with.
type igOpts struct {
	Password string
	Map      map[string]string
	Dup      string
	Group    string
	NoPw     bool // do not store the passwords of the file
}

// igResult is the summary after a commit.
type igResult struct {
	Added, Updated, Skipped, Failed int
	Reasons                         []string // why the failed ones failed
	Message                         string
}

// igService is what the import window needs; igActions is the real one, tests put a stand-in in App.igs.
type igService interface {
	Plan(ctx context.Context, kind fgImport, path string, o igOpts) (*igPlan, error)
	Commit(ctx context.Context, p *igPlan, o igOpts, password string) (igResult, error)
}

// errIGPassword says the backup password is missing or wrong (the window asks again).
var errIGPassword = errors.New("password")

// igSecretCol says a column holds passwords or keys: it is never shown, whatever the service sent.
func igSecretCol(name string) bool {
	l := strings.ToLower(name)
	for _, w := range []string{"pass", "pwd", "secret", "token", "private", "密码", "口令", "密钥", "私钥"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// igScrub drops secret columns from a plan (defence in depth: the service should not send them at all).
func igScrub(p *igPlan) {
	if len(p.Cols) == 0 {
		return
	}
	var keep []int
	var cols []string
	for i, c := range p.Cols {
		if igSecretCol(c) {
			p.Secrets++
			continue
		}
		keep = append(keep, i)
		cols = append(cols, c)
	}
	if len(keep) == len(p.Cols) {
		return
	}
	rows := make([][]string, len(p.Rows))
	for r, row := range p.Rows {
		for _, i := range keep {
			if i < len(row) {
				rows[r] = append(rows[r], row[i])
			} else {
				rows[r] = append(rows[r], "")
			}
		}
	}
	p.Cols, p.Rows = cols, rows
	for k, v := range p.Map {
		if igSecretCol(v) {
			p.Map[k] = ""
		}
	}
}

// --- the real service: registry actions ---

type igActions struct{ a *App }

func (s igActions) caller() actions.Caller {
	// The window is the approval: the user has looked at the plan and pressed the button.
	return actions.Caller{Source: "gui", Approve: func(context.Context, actions.Request) error { return nil }}
}

func (s igActions) call(ctx context.Context, name string, args map[string]any) (map[string]any, string, error) {
	raw, _ := json.Marshal(args)
	res, err := s.a.actionRegistry().Call(ctx, s.caller(), name, raw)
	if err != nil {
		return nil, "", err
	}
	m := map[string]any{}
	if res.Data != nil {
		b, _ := json.Marshal(res.Data)
		_ = json.Unmarshal(b, &m)
	}
	return m, res.Summary, nil
}

func igStr(m map[string]any, k string) string {
	switch v := m[k].(type) {
	case string:
		return v
	case float64:
		return fmt.Sprint(v)
	case bool:
		return fmt.Sprint(v)
	}
	return ""
}

func igInt(m map[string]any, k string) int {
	f, _ := m[k].(float64)
	return int(f)
}

func igList(m map[string]any, k string) []map[string]any {
	var out []map[string]any
	if l, ok := m[k].([]any); ok {
		for _, x := range l {
			if e, ok := x.(map[string]any); ok {
				out = append(out, e)
			}
		}
	}
	return out
}

func (s igActions) actionRisk(name string, args map[string]any) risk.Level {
	act, ok := s.a.actionRegistry().Get(name)
	if !ok {
		return risk.Medium
	}
	return act.Risk
}

func (s igActions) Plan(ctx context.Context, kind fgImport, path string, o igOpts) (*igPlan, error) {
	p := &igPlan{Kind: kind, Path: path, Name: fgEscName(baseName(path)), Dup: o.Dup, Group: o.Group, Map: o.Map}
	if p.Dup == "" {
		p.Dup = "skip"
	}
	switch kind {
	case fgImpSSH:
		m, _, err := s.call(ctx, "server.list_ssh_config", map[string]any{"path": path})
		if err != nil {
			return nil, err
		}
		p.Risk = s.actionRisk("server.import_ssh_config", nil)
		for _, h := range igList(m, "hosts") {
			it := &igItem{ID: igStr(h, "alias"), Label: igStr(h, "alias"), On: true}
			it.Sub = strings.TrimSpace(igStr(h, "user") + "@" + igStr(h, "hostname"))
			if h["exists"] == true {
				it.Disabled, it.On, it.Note = true, false, tr("已存在，会跳过")
			}
			p.Items = append(p.Items, it)
		}
		if len(p.Items) == 0 {
			return nil, errors.New(tr("这个文件里没有可导入的主机"))
		}
	case fgImpBackup:
		args := map[string]any{"path": path}
		if o.Password != "" {
			args["password"] = o.Password
		}
		m, _, err := s.call(ctx, "data.inspect", args)
		if err != nil {
			if strings.Contains(err.Error(), "password") || strings.Contains(err.Error(), "密码") {
				return nil, errIGPassword
			}
			return nil, err
		}
		p.Risk = s.actionRisk("data.import", nil)
		p.RestoreSecrets = true
		if m["encrypted"] == true && o.Password == "" {
			p.Encrypted = true
			return p, nil
		}
		for _, k := range []struct{ key, label string }{{"servers", tr("服务器")}, {"groups", tr("分组")}, {"templates", tr("自定义命令")}, {"models", tr("模型")}} {
			if n := igInt(m, k.key); n > 0 {
				p.Facts = append(p.Facts, fmt.Sprintf("%s %d", k.label, n))
			}
		}
		if n := igInt(m, "credentials"); n > 0 {
			p.Facts = append(p.Facts, fmt.Sprintf(tr("含 %d 项密码和密钥（写入系统钥匙串）"), n))
		}
	case fgImpCmd:
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		text := string(b)
		pv, lvl, err := s.preview(ctx, "template.create", map[string]any{"manifest_file": path})
		if err != nil {
			return nil, err
		}
		p.Risk = lvl
		if t := pv.Import.Template; t != nil {
			p.Errors, p.Warnings, p.CmdName, p.Existing = t.Errors, t.Warnings, t.ID, t.Existing
			if t.Effective != "" {
				p.Dry = append(p.Dry, fmt.Sprintf(tr("风险：%s"), t.Effective))
			}
		}
		if m, _, err := s.call(ctx, "template.validate", map[string]any{"manifest": text}); err == nil {
			for _, f := range igList(m, "findings") {
				p.Findings = append(p.Findings, igFinding{Level: igStr(f, "severity"), Where: igStr(f, "where"), Message: igStr(f, "message")})
			}
		}
	case fgImpHosts:
		args := map[string]any{"file": path, "on_duplicate": p.Dup}
		if len(o.Map) > 0 {
			args["mapping"] = igMapArg(o.Map)
		}
		if o.Group != "" {
			args["group"] = o.Group
		}
		if o.NoPw {
			args["with_passwords"] = false
		}
		pv, lvl, err := s.preview(ctx, "server.import_list", args)
		if err != nil {
			return nil, err
		}
		p.Risk = lvl
		im := pv.Import
		p.Total, p.Dupes, p.Fields, p.PwCol, p.Passwords, p.WithPw = im.Total, im.Duplicate, im.Fields, im.PasswordColumn, im.Passwords, !o.NoPw
		p.Map = map[string]string{}
		for _, c := range im.Columns {
			if !igSecretCol(c.Name) {
				p.Cols = append(p.Cols, c.Name)
			} else {
				p.Secrets++
			}
			if c.Field != "" && c.Field != "password" && c.Field != "passphrase" {
				p.Map[c.Field] = c.Name
			}
		}
		for _, r := range im.Rows {
			p.Rows = append(p.Rows, r.Cells)
			p.Status = append(p.Status, igRowInfo{Line: r.Line, Status: r.Status, Note: r.Note})
		}
		p.Facts = im.Issues
	case fgImpBill:
		pv, lvl, err := s.preview(ctx, "billing.import", map[string]any{"file": path})
		if err != nil {
			return nil, err
		}
		p.Risk = lvl
		pdf := strings.HasSuffix(strings.ToLower(path), ".pdf")
		for _, r := range pv.Import.Rows {
			it := &igItem{ID: fmt.Sprint(r.Line), Label: fmt.Sprintf(tr("第 %d 行"), r.Line), Value: strings.Join(r.Cells, " · "), Pick: r.Match, Note: r.Note}
			switch r.Status {
			case "new", "update":
				it.On = !pdf // what was read from a PDF is ticked by the user, item by item
				if r.Status == "update" {
					it.Note = firstNonEmpty(it.Note, tr("已有费用，会按设置跳过或替换"))
				}
			case "ambiguous":
				it.Choices, it.Pick = r.Candidates, ""
				it.Note = firstNonEmpty(it.Note, tr("匹配到多台主机，请选择"))
			case "unmatched":
				it.Disabled = true
				it.Note = firstNonEmpty(it.Note, tr("没有匹配到主机，不会写入"))
			default:
				it.Disabled = true
				it.Note = firstNonEmpty(it.Note, tr("无效的行"))
			}
			p.Items = append(p.Items, it)
		}
		if len(p.Items) == 0 {
			return nil, errors.New(tr("没有识别出账单项"))
		}
	default:
		return nil, errors.New(tr("这类文件不能导入"))
	}
	return p, nil
}

func igStrs(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func igRows(v any) [][]string {
	var out [][]string
	if l, ok := v.([]any); ok {
		for _, r := range l {
			out = append(out, igStrs(r))
		}
	}
	return out
}

func (s igActions) Commit(ctx context.Context, p *igPlan, o igOpts, password string) (igResult, error) {
	var res igResult
	switch p.Kind {
	case fgImpSSH:
		var pick []string
		for _, it := range p.Items {
			if it.On && !it.Disabled {
				pick = append(pick, it.ID)
			}
		}
		if len(pick) == 0 {
			return res, errors.New(tr("没有选中任何主机"))
		}
		args := map[string]any{"path": p.Path, "hosts": pick}
		if p.Group != "" {
			args["group"] = p.Group
		}
		m, _, err := s.call(ctx, "server.import_ssh_config", args)
		if err != nil {
			return res, err
		}
		res.Added, res.Skipped = len(igList(m, "added"))+len(igStrs(m["added"])), len(igList(m, "skipped"))+len(igStrs(m["skipped"]))
		res.Message = fmt.Sprintf(tr("导入 %d 台，跳过 %d 台"), res.Added, res.Skipped)
	case fgImpBackup:
		args := map[string]any{"path": p.Path, "restore_secrets": p.RestoreSecrets}
		if password != "" {
			args["password"] = password
		}
		_, sum, err := s.call(ctx, "data.import", args)
		if err != nil {
			return res, err
		}
		res.Added, res.Message = 1, sum
	case fgImpCmd:
		_, sum, err := s.call(ctx, "template.create", map[string]any{"manifest_file": p.Path})
		if err != nil {
			return res, err
		}
		res.Added, res.Message = 1, sum
	case fgImpHosts:
		args := map[string]any{"file": p.Path, "on_duplicate": p.Dup}
		if len(p.Map) > 0 {
			args["mapping"] = igMapArg(p.Map)
		}
		if p.Group != "" {
			args["group"] = p.Group
		}
		if o.NoPw {
			args["with_passwords"] = false
		}
		m, sum, err := s.call(ctx, "server.import_list", args)
		if err != nil {
			return res, err
		}
		res.Added, res.Updated, res.Skipped = igInt(m, "added"), igInt(m, "updated"), igInt(m, "skipped_duplicates")+igInt(m, "invalid")
		res.Failed, res.Reasons = igFailures(m)
		res.Message = sum
	case fgImpBill:
		assign, skip := map[string]any{}, []string{}
		picked := 0
		for _, it := range p.Items {
			switch {
			case it.Disabled:
			case !it.On:
				skip = append(skip, it.ID)
			case len(it.Choices) > 0 && it.Pick == "":
				return res, fmt.Errorf(tr("「%s」匹配到多台主机，请先选择"), it.Label)
			default:
				picked++
				if len(it.Choices) > 0 {
					assign[it.ID] = it.Pick
				}
			}
		}
		if picked == 0 {
			return res, errors.New(tr("没有勾选任何账单项"))
		}
		args := map[string]any{"file": p.Path, "skip": skip}
		if len(assign) > 0 {
			args["assign"] = assign
		}
		m, sum, err := s.call(ctx, "billing.import", args)
		if err != nil {
			return res, err
		}
		res.Added, res.Updated = len(igStrs(m["created"])), len(igStrs(m["replaced"]))
		res.Skipped = igInt(m, "not_written")
		res.Failed, res.Reasons = igFailures(m)
		res.Message = sum
	}
	return res, nil
}

func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// igMapArg is the mapping argument: field to column name, only what is set.
func igMapArg(m map[string]string) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// igFailures reads the failed rows of an import result.
func igFailures(m map[string]any) (int, []string) {
	var why []string
	for _, f := range igList(m, "failed") {
		why = append(why, fmt.Sprintf(tr("第 %d 行：%s"), igInt(f, "line"), igStr(f, "reason")))
	}
	return len(why), why
}

// preview runs the action up to its approval and keeps what it would show: nothing is changed. The caller's Allow
// sees the request first; refusing there ends the call without a run.
func (s igActions) preview(ctx context.Context, name string, args map[string]any) (*actions.Preview, risk.Level, error) {
	raw, _ := json.Marshal(args)
	var pv *actions.Preview
	lvl := risk.Medium
	c := actions.Caller{Source: "gui", Allow: func(r actions.Request) error {
		pv, lvl = r.Preview, r.Level
		return errors.New("plan only")
	}}
	_, err := s.a.actionRegistry().Call(ctx, c, name, raw)
	if pv == nil || pv.Import == nil {
		if err == nil {
			err = errors.New(tr("这类文件不能导入"))
		}
		return nil, lvl, err
	}
	return pv, lvl, nil
}
