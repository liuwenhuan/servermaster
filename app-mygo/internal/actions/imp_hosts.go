package actions

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func init() { register(impHostActions) }

func impHostActions() []Action {
	return []Action{
		{
			Domain: "server", Op: "import_list",
			Summary: "Add many servers from a host list attachment (CSV, JSON or YAML; columns may be named in English or Chinese: name, host/ip, port, user, password, group, provider, country, city, note, tags …). The file is read on this machine and its content is never shown to you: dry_run=true returns only the column names, the suggested mapping and counts (no row values). The user sees a preview (passwords hidden) and approves before anything is added. A password column goes straight to the system keychain. Servers with the same host, port and user are duplicates: skipped, or updated with on_duplicate=update.",
			Params: []Param{
				{Name: "file", Type: FileRef, Keep: true, Required: true, Desc: "The host list file."},
				{Name: "mapping", Type: Object, Desc: "Field to column name, to correct the suggested mapping, e.g. {\"host\": \"Public IP\"}. Fields: alias, host, port, username, password, passphrase, key_path, group, provider, country, city, note, tags, auth_type."},
				{Name: "group", Type: String, Desc: "Put all imported servers into this group (created when new); overrides a group column. Default: the file's group column, else no group."},
				{Name: "on_duplicate", Type: Enum, Enum: []string{"skip", "update"}, Default: "skip", Desc: "What to do with a server that already exists (same host, port and user): skip it or update its fields."},
				{Name: "with_passwords", Type: Bool, Default: true, Desc: "Store the passwords and key passphrases of the file in the keychain. false ignores those columns."},
				{Name: "dry_run", Type: Bool, Default: false, Desc: "Only analyse the file and report columns, mapping and counts; changes nothing."},
			},
			Risk: risk.Medium,
			RiskOf: func(a Args) risk.Level {
				if a.Bool("dry_run") {
					return risk.Low
				}
				return risk.Medium
			},
			Describe: func(a Args) string {
				if a.Bool("dry_run") {
					return fmt.Sprintf(i18n.Tr("分析主机清单 %s（不导入）"), fileShown(a.Str("file")))
				}
				s := fmt.Sprintf(i18n.Tr("从主机清单 %s 批量添加服务器"), fileShown(a.Str("file")))
				if g := a.Str("group"); g != "" {
					s += fmt.Sprintf(i18n.Tr("，放进分组「%s」"), g)
				}
				return s
			},
			Prepare: impHostsPrepare,
			Covers:  []string{"SaveServer"},
			Run:     impHostsRun,
		},
	}
}

// ---- the plan

type impHostRow struct {
	line       int
	status     string // new update duplicate invalid
	note       string
	sv         store.Server
	cred       core.Credentials
	cells      []string
	hasPass    bool
	credChange bool
}

type impHostPlan struct {
	table    impTable
	fields   []string
	rows     []impHostRow
	passCol  bool
	group    string
	onDup    string
	withPass bool
	counts   struct{ total, add, update, dup, invalid, passwords int }
}

var impHostFieldOrder = []string{"alias", "host", "port", "username", "auth_type", "key_path", "password", "passphrase", "group", "provider", "country", "city", "tags", "note"}

func impAuth(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return "", true
	case "password", "pass", "pwd", "密码", "密码认证":
		return "password", true
	case "key", "pubkey", "publickey", "private key", "密钥", "密钥认证", "私钥", "公钥":
		return "key", true
	case "agent", "ssh-agent", "代理":
		return "agent", true
	}
	return "", false
}

func impSplitTags(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '|' || r == '、' || r == '，' || r == '；' })
}

// impHostKey is what makes two rows the same server.
func impHostKey(host string, port int, user string) string {
	if user == "" {
		user = "root"
	}
	if port == 0 {
		port = 22
	}
	return strings.ToLower(host) + "|" + strconv.Itoa(port) + "|" + user
}

func impValidHost(h string) bool {
	if h == "" || len(h) > 253 || strings.ContainsAny(h, " \t\r\n\x00/\\@'\"`$;&|<>") {
		return false
	}
	return true
}

// buildImpHosts reads the table and decides for every row what would happen. It writes nothing.
func buildImpHosts(ctx context.Context, e *Env, name string, data []byte, a Args) (*impHostPlan, error) {
	t, err := parseImpTable(name, data)
	if err != nil {
		return nil, err
	}
	p := &impHostPlan{table: t, group: strings.TrimSpace(a.Str("group")), onDup: a.Str("on_duplicate"), withPass: true}
	if p.onDup == "" {
		p.onDup = "skip"
	}
	if a.Has("with_passwords") {
		p.withPass = a.Bool("with_passwords")
	}
	if p.group == core.Ungrouped {
		p.group = ""
	}
	p.fields = impMap(t.Header, hostSyn, impMappingArg(a), true)
	col := map[string]int{}
	for i, f := range p.fields {
		if f != "" {
			col[f] = i
		}
	}
	if _, ok := col["host"]; !ok {
		return nil, fmt.Errorf(i18n.Tr("找不到主机地址列（列名如 host、ip、主机、地址）。文件的列：%s"), strings.Join(t.Header, "、"))
	}
	_, p.passCol = col["password"]
	if _, ok := col["passphrase"]; ok {
		p.passCol = true
	}
	existing, err := e.Core.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	byKey := map[string]store.Server{}
	used := map[string]bool{}
	nextSort := 0
	for _, s := range existing {
		byKey[impHostKey(s.Host, s.Port, s.Username)] = s
		used[s.Alias] = true
		nextSort = max(nextSort, s.Sort+1)
	}
	all := append([]store.Server(nil), existing...)
	seen := map[string]bool{}
	for _, raw := range t.Rows {
		val := func(f string) string {
			if i, ok := col[f]; ok && i < len(raw.Cells) {
				return strings.TrimSpace(raw.Cells[i])
			}
			return ""
		}
		row := impHostRow{line: raw.Line}
		for _, f := range impHostFieldOrder {
			if _, ok := col[f]; !ok {
				continue
			}
			v := val(f)
			if (f == "password" || f == "passphrase") && v != "" {
				v = "***"
			}
			row.cells = append(row.cells, v)
		}
		bad := func(msg string) {
			row.status, row.note = "invalid", msg
			p.rows = append(p.rows, row)
		}
		host, portS := val("host"), val("port")
		if h, pt, err := net.SplitHostPort(host); err == nil && portS == "" { // 203.0.113.5:2222
			host, portS = h, pt
		}
		host = strings.Trim(host, "[]")
		if !impValidHost(host) {
			if host == "" {
				bad(i18n.Tr("缺少主机地址"))
			} else {
				bad(i18n.Tr("主机地址不合法"))
			}
			continue
		}
		args := Args{"host": host}
		if portS != "" {
			n, err := strconv.Atoi(portS)
			if err != nil || n < 1 || n > 65535 {
				bad(i18n.Tr("端口无效（应为 1-65535）"))
				continue
			}
			args["port"] = float64(n)
		}
		at, ok := impAuth(val("auth_type"))
		if !ok {
			bad(i18n.Tr("认证方式无法识别（应为 password/key/agent）"))
			continue
		}
		if at != "" {
			args["auth_type"] = at
		}
		for _, f := range []string{"username", "key_path", "provider", "country", "city", "note"} {
			if v := val(f); v != "" {
				args[f] = v
			}
		}
		if v := val("tags"); v != "" {
			ts := []any{}
			for _, x := range impSplitTags(v) {
				ts = append(ts, x)
			}
			args["tags"] = ts
		}
		switch {
		case p.group != "":
			args["group"] = p.group
		case val("group") != "":
			args["group"] = val("group")
		}
		if p.withPass {
			row.cred = core.Credentials{Password: val("password"), Passphrase: val("passphrase")}
			row.hasPass = row.cred.Password != "" || row.cred.Passphrase != ""
		}
		port, _ := args["port"].(float64)
		user, _ := args["username"].(string)
		key := impHostKey(host, int(port), user)
		if seen[key] {
			row.status, row.note = "duplicate", i18n.Tr("文件内重复，已忽略")
			p.rows = append(p.rows, row)
			continue
		}
		seen[key] = true
		if old, ok := byKey[key]; ok {
			if p.onDup != "update" {
				row.status, row.note = "duplicate", fmt.Sprintf(i18n.Tr("已有「%s」，跳过"), old.Alias)
				p.rows = append(p.rows, row)
				continue
			}
			sv := old
			delete(args, "host") // same address by definition; keep the stored spelling
			if err := applyServerFields(&sv, args, all); err != nil {
				bad(err.Error())
				continue
			}
			row.sv, row.status = sv, "update"
			row.note = fmt.Sprintf(i18n.Tr("更新「%s」"), old.Alias)
			row.credChange = row.hasPass
			p.rows = append(p.rows, row)
			continue
		}
		alias := val("alias")
		if alias == "" {
			alias = host
		}
		if used[alias] {
			base := alias
			for i := 2; used[alias]; i++ {
				alias = fmt.Sprintf("%s-%d", base, i)
			}
			row.note = fmt.Sprintf(i18n.Tr("别名已被占用，改为「%s」"), alias)
		}
		args["alias"] = alias
		sv := store.Server{Sort: nextSort}
		if err := applyServerFields(&sv, args, all); err != nil {
			bad(err.Error())
			continue
		}
		used[sv.Alias] = true
		nextSort++
		all = append(all, sv)
		row.sv, row.status = sv, "new"
		p.rows = append(p.rows, row)
	}
	for _, r := range p.rows {
		p.counts.total++
		switch r.status {
		case "new":
			p.counts.add++
		case "update":
			p.counts.update++
		case "duplicate":
			p.counts.dup++
		case "invalid":
			p.counts.invalid++
		}
		if r.hasPass && (r.status == "new" || r.status == "update") {
			p.counts.passwords++
		}
	}
	return p, nil
}

// cellFields are the fields of the cells of a row, in order.
func (p *impHostPlan) cellFields() []string {
	have := map[string]bool{}
	for _, f := range p.fields {
		have[f] = true
	}
	var out []string
	for _, f := range impHostFieldOrder {
		if have[f] {
			out = append(out, f)
		}
	}
	return out
}

// previewImport is the card of a host list. Nothing secret is in it.
func (p *impHostPlan) previewImport() *PreviewImport {
	pi := &PreviewImport{
		Columns: impColumns(p.table.Header, p.fields), Fields: p.cellFields(), Total: p.counts.total, New: p.counts.add, Update: p.counts.update,
		Duplicate: p.counts.dup, Invalid: p.counts.invalid, Group: p.group, OnDuplicate: p.onDup,
		PasswordColumn: p.passCol && p.withPass, Passwords: p.counts.passwords,
	}
	for i, r := range p.rows {
		if i < impPreviewRows {
			pi.Rows = append(pi.Rows, ImpRow{Line: r.line, Cells: r.cells, Status: r.status, Note: r.note})
		}
		if r.status == "invalid" && len(pi.Issues) < 20 {
			pi.Issues = append(pi.Issues, fmt.Sprintf(i18n.Tr("第 %d 行：%s"), r.line, r.note))
		}
	}
	pi.Issues = append(pi.Issues, p.table.Issues...)
	if p.passCol && !p.withPass {
		pi.Notes = append(pi.Notes, i18n.Tr("文件里的密码列被忽略"))
	}
	if p.counts.passwords > 0 {
		pi.Notes = append(pi.Notes, fmt.Sprintf(i18n.Tr("%d 台带密码或口令，将存入系统钥匙串（不显示）"), p.counts.passwords))
	}
	return pi
}

// ---- reading what the call names

// impSource reads the file a call names: from the attachment (id), or from the path an outside caller gave.
func impSource(ctx context.Context, e *Env, ref string) (files.Attachment, *files.Set, []byte, error) {
	att, set, err := callFrom(ctx).attachment(e, ref)
	if err != nil {
		return att, nil, nil, err
	}
	if att.Kind == files.KindDir {
		return att, set, nil, fail("bad_args", ErrBadArgs, "%s is a folder, not a file", att.Name)
	}
	var data []byte
	if att.Generated {
		data, err = set.Content(att.ID)
	} else {
		data, err = readImpFile(att.Path)
	}
	if err != nil {
		return att, set, nil, fail("bad_args", ErrBadArgs, "%v", err)
	}
	return att, set, data, nil
}

// impFileInfo is the file line of an import card: name, size and hash, never content.
func impFileInfo(att files.Attachment) PreviewFile {
	return PreviewFile{ID: att.ID, Name: att.Name, Size: att.Size, SHA256: att.SHA256, Sha12: att.Short(), Kind: string(att.Kind), Generated: att.Generated}
}

// impVerify is the check after the approval: the file is still the one that was shown.
func impVerify(set *files.Set, att files.Attachment) func() error {
	b, err := set.Bind(att.ID)
	return func() error {
		if err != nil {
			return err
		}
		return set.Verify(att.ID, b)
	}
}

// ---- the action

func impHostsPrepare(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	if a.Bool("dry_run") {
		return nil, nil
	}
	att, set, data, err := impSource(ctx, e, a.Str("file"))
	if err != nil {
		return nil, err
	}
	plan, err := buildImpHosts(ctx, e, att.Name, data, a)
	if err != nil {
		return nil, fail("bad_args", ErrBadArgs, "%v", err)
	}
	if plan.counts.add+plan.counts.update == 0 {
		return nil, fail("bad_args", ErrBadArgs, "%s", fmt.Sprintf(i18n.Tr("没有可导入的行：%d 行无效，%d 行重复"), plan.counts.invalid, plan.counts.dup))
	}
	pi := plan.previewImport()
	lvl := risk.Medium
	for _, r := range plan.rows {
		if r.status == "update" && r.credChange {
			lvl = risk.High // a stored credential is replaced
			pi.Notes = append(pi.Notes, i18n.Tr("会覆盖已有服务器的密码或口令"))
			break
		}
	}
	desc := fmt.Sprintf(i18n.Tr("从「%s」（%s）导入服务器：新增 %d 台，更新 %d 台，跳过 %d 台，无效 %d 行"), att.Name, att.Short(), plan.counts.add, plan.counts.update, plan.counts.dup, plan.counts.invalid)
	if plan.group != "" {
		desc += fmt.Sprintf(i18n.Tr("，放进分组「%s」"), plan.group)
	}
	if plan.counts.passwords > 0 {
		desc += fmt.Sprintf(i18n.Tr("；%d 台的密码存入钥匙串"), plan.counts.passwords)
	}
	return &Prepared{Level: lvl, Verify: impVerify(set, att), Preview: &Preview{
		Kind: "import_hosts", Describe: desc, Files: []PreviewFile{impFileInfo(att)}, Import: pi, External: externalSource(callFrom(ctx).caller),
	}}, nil
}

func impHostsRun(ctx context.Context, e *Env, a Args) (Result, error) {
	att, _, data, err := impSource(ctx, e, a.Str("file"))
	if err != nil {
		return Result{}, err
	}
	plan, err := buildImpHosts(ctx, e, att.Name, data, a)
	if err != nil {
		return Result{}, fail("bad_args", ErrBadArgs, "%v", err)
	}
	if a.Bool("dry_run") {
		return impHostsDryRun(plan), nil
	}
	var added, updated []string
	type failure struct {
		Line   int    `json:"line"`
		Reason string `json:"reason"`
	}
	var failed []failure
	ids := map[string]bool{}
	if all, err := e.Core.Store.Servers(ctx); err == nil {
		for _, s := range all {
			ids[s.ID] = true
		}
	}
	passwords := 0
	for _, r := range plan.rows {
		if r.status != "new" && r.status != "update" {
			continue
		}
		sv := r.sv
		if r.status == "new" {
			sv.ID = core.NewID(sv.Alias)
			for ids[sv.ID] {
				sv.ID = core.NewID(sv.Alias)
			}
			ids[sv.ID] = true
		}
		if _, err := e.Core.SaveServer(ctx, sv, r.cred); err != nil {
			failed = append(failed, failure{r.line, impScrub(err.Error(), r.cred)})
			continue
		}
		if r.hasPass {
			passwords++
		}
		if r.status == "new" {
			added = append(added, sv.Alias)
		} else {
			updated = append(updated, sv.Alias)
		}
	}
	if len(added)+len(updated) > 0 {
		reloadHost(ctx, e)
	}
	data2 := map[string]any{
		"added": len(added), "updated": len(updated), "skipped_duplicates": plan.counts.dup, "invalid": plan.counts.invalid,
		"failed": failed, "passwords_saved": passwords, "added_aliases": impFirst(added, 50), "updated_aliases": impFirst(updated, 50),
	}
	sum := fmt.Sprintf(i18n.Tr("新增 %d 台，更新 %d 台，跳过 %d 台重复，%d 行无效，%d 台失败"), len(added), len(updated), plan.counts.dup, plan.counts.invalid, len(failed))
	if passwords > 0 {
		sum += fmt.Sprintf(i18n.Tr("；%d 台的密码已存入钥匙串"), passwords)
	}
	return Result{Summary: sum, Data: data2}, nil
}

func impFirst(l []string, n int) []string {
	if l == nil {
		return []string{}
	}
	if len(l) > n {
		return l[:n]
	}
	return l
}

// impScrub removes a credential from an error text (a keychain error should not carry one, but it costs nothing).
func impScrub(s string, c core.Credentials) string {
	for _, v := range []string{c.Password, c.Passphrase, c.PrivateKey} {
		if len(v) >= 4 {
			s = strings.ReplaceAll(s, v, "***")
		}
	}
	return s
}

// impHostsDryRun is what the model gets: structure and counts, no value of any row.
func impHostsDryRun(p *impHostPlan) Result {
	mapping := map[string]string{}
	var ignored []string
	for i, f := range p.fields {
		if f == "" {
			ignored = append(ignored, p.table.Header[i])
			continue
		}
		mapping[f] = p.table.Header[i]
	}
	type issue struct {
		Line   int    `json:"line"`
		Reason string `json:"reason"`
	}
	var issues []issue
	for _, r := range p.rows {
		if r.status == "invalid" && len(issues) < 20 {
			issues = append(issues, issue{r.line, r.note})
		}
	}
	d := map[string]any{
		"format": p.table.Format, "columns": p.table.Header, "mapping": mapping, "ignored_columns": nonNil(ignored), "rows": p.counts.total,
		"would_add": p.counts.add, "would_update": p.counts.update, "duplicates": p.counts.dup, "invalid": p.counts.invalid,
		"invalid_rows": issues, "password_column": p.passCol, "group": p.group, "on_duplicate": p.onDup,
		"next": "call again without dry_run (the user then sees the preview and approves); pass mapping to correct a column",
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("%d 行：可新增 %d，可更新 %d，重复 %d，无效 %d"), p.counts.total, p.counts.add, p.counts.update, p.counts.dup, p.counts.invalid), Data: d}
}
