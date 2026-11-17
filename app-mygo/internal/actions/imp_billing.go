package actions

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/duedate"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func init() { register(impBillingActions) }

func impBillingActions() []Action {
	return []Action{
		{
			Domain: "billing", Op: "import",
			Summary: "Write the billing data (price, currency, cycle, due date) of many servers from a provider bill attachment: CSV, JSON or YAML with columns such as provider, host/IP or name, amount, currency, cycle, due date (English or Chinese), or a PDF bill (text is extracted; best effort, give server). The file is read on this machine and its rows are never shown to you: dry_run=true returns only columns, mapping and counts. Rows are matched to existing servers by IP or alias; ambiguous and unmatched rows are listed and not written (fix with assign: line number to server alias, or skip). The user checks every recognised value in the preview before anything is written. Existing billing rows are kept unless on_existing=update.",
			Params: []Param{
				{Name: "file", Type: FileRef, Keep: true, Required: true, Desc: "The bill file (CSV, JSON, YAML or PDF)."},
				{Name: "mapping", Type: Object, Desc: "Field to column name, to correct the suggested mapping, e.g. {\"amount\": \"Total\"}. Fields: ref_ip, ref_name, ref_any, provider, amount, currency, cycle, due, auto_renew."},
				{Name: "assign", Type: Object, Desc: "Line number (as a string) to server alias: puts an ambiguous or unmatched row on that server."},
				{Name: "skip", Type: Strings, Desc: "Line numbers (as strings) that must not be imported."},
				{Name: "on_existing", Type: Enum, Enum: []string{"skip", "update"}, Default: "skip", Desc: "What to do with a server that already has billing data: keep it, or replace price, currency, cycle and due date."},
				{Name: "server", Type: String, Desc: "Alias of the server the bill is for; for a PDF, or a file without a host column."},
				{Name: "default_currency", Type: String, Desc: "Currency code for rows that do not state one (default: the base currency)."},
				{Name: "dry_run", Type: Bool, Default: false, Desc: "Only analyse the file; changes nothing."},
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
					return fmt.Sprintf(i18n.Tr("分析账单 %s（不写入）"), fileShown(a.Str("file")))
				}
				return fmt.Sprintf(i18n.Tr("从账单 %s 写入服务器费用信息"), fileShown(a.Str("file")))
			},
			Prepare: impBillingPrepare,
			Covers:  []string{"BillingSave"},
			Run:     impBillingRun,
		},
	}
}

// ---- reading values

var impCurrencyNames = map[string]string{
	"$": "USD", "us$": "USD", "usd": "USD", "美元": "USD", "美金": "USD", "刀": "USD", "dollar": "USD", "dollars": "USD",
	"¥": "CNY", "￥": "CNY", "cny": "CNY", "rmb": "CNY", "元": "CNY", "人民币": "CNY", "圆": "CNY", "块": "CNY", "cn¥": "CNY", "yuan": "CNY",
	"€": "EUR", "eur": "EUR", "欧元": "EUR", "euro": "EUR",
	"£": "GBP", "gbp": "GBP", "英镑": "GBP",
	"hk$": "HKD", "hkd": "HKD", "港币": "HKD", "港元": "HKD",
	"jpy": "JPY", "日元": "JPY", "円": "JPY",
	"twd": "TWD", "nt$": "TWD", "台币": "TWD", "新台币": "TWD",
	"rub": "RUB", "卢布": "RUB", "sgd": "SGD", "s$": "SGD", "新币": "SGD", "aud": "AUD", "a$": "AUD", "cad": "CAD", "c$": "CAD",
	"krw": "KRW", "₩": "KRW", "inr": "INR", "₹": "INR", "chf": "CHF", "thb": "THB", "myr": "MYR", "brl": "BRL", "try": "TRY", "usdt": "USDT",
}

// impCurrency reads a currency written as a code, a symbol or a name ("" when it is none of them).
func impCurrency(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if c, ok := impCurrencyNames[s]; ok {
		return c
	}
	if len(s) == 3 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz") == "" {
		return strings.ToUpper(s) // any other three-letter code: the billing checks it has a rate
	}
	return ""
}

var impAmountRx = regexp.MustCompile(`^([^\d\-.,]{0,6}?)\s*(\d[\d.,\s]*\d|\d)\s*([^\d\s.,]{0,6})$`)

// impAmount reads "¥1,299.00", "$5", "5 USD", "USD 5.00", "5,00 €", "1.299,00" into a number and the currency it names.
func impAmount(s string) (val float64, cur string, ok bool) {
	s = strings.TrimSpace(s)
	m := impAmountRx.FindStringSubmatch(s)
	if m == nil {
		return 0, "", false
	}
	num := strings.ReplaceAll(strings.ReplaceAll(m[2], " ", ""), " ", "")
	li, lc := strings.LastIndex(num, "."), strings.LastIndex(num, ",")
	switch {
	case li >= 0 && lc >= 0:
		if lc > li { // 1.299,00
			num = strings.ReplaceAll(strings.ReplaceAll(num, ".", ""), ",", ".")
		} else { // 1,299.00
			num = strings.ReplaceAll(num, ",", "")
		}
	case lc >= 0:
		if after := len(num) - lc - 1; strings.Count(num, ",") == 1 && after >= 1 && after <= 2 { // 5,00
			num = strings.Replace(num, ",", ".", 1)
		} else {
			num = strings.ReplaceAll(num, ",", "")
		}
	case strings.Count(num, ".") > 1:
		num = strings.ReplaceAll(num, ".", "")
	}
	v, err := strconv.ParseFloat(num, 64)
	if err != nil || v < 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, "", false
	}
	for _, t := range []string{m[1], m[3]} {
		if t = strings.TrimSpace(t); t != "" {
			c := impCurrency(t)
			if c == "" {
				return 0, "", false
			}
			cur = c
		}
	}
	return v, cur, true
}

var impCycleRx = regexp.MustCompile(`^(\d+)(个月|月|months?|mos?|m)$`)
var impCycleYearRx = regexp.MustCompile(`^(\d+)(年|years?|yrs?|y)$`)

// impCycle reads a billing cycle in months: 月付 / monthly / 12 / 年付 / 3年 … (0 is a one-off price).
func impCycle(s string) (int, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.NewReplacer(" ", "", "-", "", "_", "", "每", "", "按", "", "一", "1", "二", "2", "两", "2", "三", "3", "四", "4", "五", "5", "六", "6", "七", "7", "八", "8", "九", "9", "十", "10").Replace(s)
	switch s {
	case "月付", "月", "monthly", "month", "mo", "m", "1月", "月度", "月费":
		return 1, true
	case "季付", "季度", "季", "quarterly", "quarter", "季度付", "季费":
		return 3, true
	case "半年付", "半年", "semiannual", "semiannually", "halfyearly", "halfyear", "6月", "半年度":
		return 6, true
	case "年付", "年", "yearly", "annual", "annually", "year", "y", "年度", "年费":
		return 12, true
	case "一次性", "1次性", "onetime", "once", "lifetime", "永久", "1次", "买断", "oneoff", "0":
		return 0, true
	case "biennial", "biennially":
		return 24, true
	case "triennial", "triennially":
		return 36, true
	}
	if m := impCycleRx.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n, n > 0 && n <= 120
	}
	if m := impCycleYearRx.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n * 12, n > 0 && n <= 10
	}
	if n, err := strconv.Atoi(s); err == nil { // a bare number is a number of months
		return n, n >= 0 && n <= 120
	}
	return 0, false
}

func impYes(s string) (val, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "是", "yes", "y", "true", "1", "on", "开", "自动", "auto":
		return true, true
	case "否", "no", "n", "false", "0", "off", "关", "手动", "manual":
		return false, true
	}
	return false, false
}

// ---- the plan

type impBillRow struct {
	line       int
	status     string // new update skip invalid ambiguous unmatched
	note       string
	ref        string
	cells      []string
	server     store.Server
	candidates []string
	bill       store.Billing
	overwrite  bool // replaces an existing billing row
}

type impBillPlan struct {
	format string
	table  impTable
	fields []string
	rows   []impBillRow
	pdf    bool
	notes  []string
	onEx   string
	counts struct{ total, add, update, skip, invalid, amb, unmatched int }
}

var impBillFieldOrder = []string{"server", "provider", "amount", "currency", "cycle", "due", "auto_renew"}

func buildImpBilling(ctx context.Context, e *Env, name string, data []byte, a Args) (*impBillPlan, error) {
	servers, err := e.Core.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	p := &impBillPlan{onEx: a.Str("on_existing")}
	if p.onEx == "" {
		p.onEx = "skip"
	}
	var t impTable
	if impIsPDF(data) {
		text, err := impPDFText(data)
		if err != nil {
			return nil, err
		}
		if t, err = impPDFTable(text, servers, a.Str("server")); err != nil {
			return nil, err
		}
		p.pdf = true
		p.notes = append(p.notes, i18n.Tr("账单是 PDF，金额、周期、到期日是从文字里识别的，请逐项核对"))
	} else if t, err = parseImpTable(name, data); err != nil {
		return nil, err
	}
	p.table, p.format = t, t.Format
	p.fields = impMap(t.Header, billSyn, impMappingArg(a), false)
	col := map[string]int{}
	for i, f := range p.fields {
		if f != "" {
			col[f] = i
		}
	}
	if _, ok := col["amount"]; !ok {
		return nil, fmt.Errorf(i18n.Tr("找不到金额列（列名如 amount、price、金额、价格）。文件的列：%s"), strings.Join(t.Header, "、"))
	}
	_, hasRef := col["ref_ip"]
	_, hasName := col["ref_name"]
	_, hasAny := col["ref_any"]
	if !hasRef && !hasName && !hasAny && a.Str("server") == "" {
		return nil, fmt.Errorf(i18n.Tr("找不到主机列（列名如 IP、主机名、名称），请指定 server 参数。文件的列：%s"), strings.Join(t.Header, "、"))
	}
	base := e.Core.BillingConfig(ctx).Base
	defCur := strings.ToUpper(strings.TrimSpace(a.Str("default_currency")))
	assign := map[int]string{}
	for k, v := range a.Obj("assign") {
		n, err := strconv.Atoi(strings.TrimSpace(k))
		if s, ok := v.(string); ok && err == nil {
			assign[n] = s
		}
	}
	skip := map[int]bool{}
	for _, s := range a.Strings("skip") {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			skip[n] = true
		}
	}
	var fixed *store.Server
	if s := strings.TrimSpace(a.Str("server")); s != "" {
		sv, _, err := findServer(ctx, e, s)
		if err != nil {
			return nil, err
		}
		fixed = &sv
	}
	taken := map[string]int{} // server id -> the row that claimed it
	for _, raw := range t.Rows {
		val := func(f string) string {
			if i, ok := col[f]; ok && i < len(raw.Cells) {
				return strings.TrimSpace(raw.Cells[i])
			}
			return ""
		}
		row := impBillRow{line: raw.Line}
		var notes []string
		finish := func(status, note string) {
			row.status = status
			if note != "" {
				notes = append(notes, note)
			}
			row.note = strings.Join(notes, "；")
			p.rows = append(p.rows, row)
		}
		// the cells shown in the card: what was understood, not what was written
		amt, cur, ok := impAmount(val("amount"))
		cell := func(f string) string { return val(f) }
		row.ref = firstNonBlank(val("ref_any"), val("ref_ip"), val("ref_name"))
		if fixed != nil && row.ref == "" {
			row.ref = fixed.Alias
		}
		row.cells = []string{row.ref, cell("provider"), val("amount"), "", val("cycle"), val("due"), val("auto_renew")}
		if skip[raw.Line] {
			finish("skip", i18n.Tr("按你的选择跳过"))
			continue
		}
		if !ok {
			finish("invalid", i18n.Tr("金额无法识别"))
			continue
		}
		if c := impCurrency(val("currency")); c != "" {
			if cur != "" && cur != c {
				notes = append(notes, fmt.Sprintf(i18n.Tr("金额写的是 %s，币种列是 %s，按币种列"), cur, c))
			}
			cur = c
		} else if v := val("currency"); v != "" {
			finish("invalid", fmt.Sprintf(i18n.Tr("币种「%s」无法识别"), v))
			continue
		}
		if cur == "" {
			cur = firstNonBlank(defCur, base)
			notes = append(notes, fmt.Sprintf(i18n.Tr("未写明币种，按 %s"), cur))
		}
		cycle, cycleGiven := 1, val("cycle") != ""
		if cycleGiven {
			if cycle, ok = impCycle(val("cycle")); !ok {
				finish("invalid", fmt.Sprintf(i18n.Tr("周期「%s」无法识别"), val("cycle")))
				continue
			}
		} else {
			notes = append(notes, i18n.Tr("未写明周期，按 1 个月"))
		}
		due := ""
		if v := val("due"); v != "" {
			if due, ok = duedate.Parse(v, time.Now()); !ok {
				finish("invalid", fmt.Sprintf(i18n.Tr("到期日「%s」无法识别"), v))
				continue
			}
		}
		autoRenew, autoGiven := false, false
		if v := val("auto_renew"); v != "" {
			autoRenew, autoGiven = impYes(v)
			if !autoGiven {
				finish("invalid", fmt.Sprintf(i18n.Tr("自动续费「%s」无法识别"), v))
				continue
			}
		}
		row.cells[2], row.cells[3], row.cells[4], row.cells[5] = strconv.FormatFloat(amt, 'f', -1, 64), cur, impCycleText(cycle), due
		if autoGiven {
			row.cells[6] = strconv.FormatBool(autoRenew)
		} else {
			row.cells[6] = ""
		}
		// which server
		var hits []store.Server
		if alias, ok := assign[raw.Line]; ok {
			sv, _, err := findServer(ctx, e, alias)
			if err != nil {
				finish("invalid", fmt.Sprintf(i18n.Tr("指定的服务器「%s」不存在"), alias))
				continue
			}
			hits = []store.Server{sv}
		} else if fixed != nil && row.ref == fixed.Alias {
			hits = []store.Server{*fixed}
		} else {
			hits = impMatchServers(servers, val("ref_any"), val("ref_ip"), val("ref_name"))
		}
		switch len(hits) {
		case 0:
			finish("unmatched", i18n.Tr("没有匹配的服务器"))
			continue
		case 1:
		default:
			for _, h := range hits {
				row.candidates = append(row.candidates, h.Alias)
			}
			finish("ambiguous", i18n.Tr("匹配到多台服务器，请指定"))
			continue
		}
		sv := hits[0]
		row.server, row.cells[0] = sv, row.ref
		if prev, dup := taken[sv.ID]; dup {
			finish("skip", fmt.Sprintf(i18n.Tr("「%s」已在第 %d 行出现，忽略这一行"), sv.Alias, prev))
			continue
		}
		taken[sv.ID] = raw.Line
		old, has, err := e.Core.BillingGet(ctx, sv.ID)
		if err != nil {
			return nil, err
		}
		b := old
		if !has {
			b = store.Billing{ServerID: sv.ID, RemindDays: bsRemindDefault(ctx, e), TrafficMode: "both"}
		}
		b.Price, b.Currency, b.CycleMonths = amt, cur, cycle
		if due != "" {
			b.NextDue = due
		}
		if autoGiven {
			b.AutoRenew = autoRenew
		}
		row.bill = b
		switch {
		case has && p.onEx != "update":
			finish("skip", fmt.Sprintf(i18n.Tr("「%s」已有账单，保留"), sv.Alias))
		case has:
			row.overwrite = true
			finish("update", fmt.Sprintf(i18n.Tr("替换「%s」现有账单（%g %s）"), sv.Alias, old.Price, old.Currency))
		default:
			finish("new", fmt.Sprintf("→ %s", sv.Alias))
		}
	}
	for _, r := range p.rows {
		p.counts.total++
		switch r.status {
		case "new":
			p.counts.add++
		case "update":
			p.counts.update++
		case "skip":
			p.counts.skip++
		case "invalid":
			p.counts.invalid++
		case "ambiguous":
			p.counts.amb++
		case "unmatched":
			p.counts.unmatched++
		}
	}
	return p, nil
}

func impCycleText(m int) string {
	switch m {
	case 0:
		return i18n.Tr("一次性")
	case 1:
		return i18n.Tr("月付")
	case 3:
		return i18n.Tr("季付")
	case 6:
		return i18n.Tr("半年付")
	case 12:
		return i18n.Tr("年付")
	}
	return fmt.Sprintf(i18n.Tr("%d 个月"), m)
}

// impMatchServers finds the servers a row names: by address or alias, exactly (case does not matter). The values of
// the columns are all tried; they must agree, or the row is ambiguous.
func impMatchServers(servers []store.Server, vals ...string) []store.Server {
	var out []store.Server
	seen := map[string]bool{}
	for _, v := range vals {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "" {
			continue
		}
		keys := []string{v}
		if i := strings.LastIndex(v, ":"); i > 0 && strings.Count(v, ":") == 1 { // 203.0.113.9:22
			keys = append(keys, v[:i])
		}
		for _, s := range servers {
			for _, k := range keys {
				if (strings.ToLower(s.Host) == k || strings.ToLower(s.Alias) == k || s.ID == k) && !seen[s.ID] {
					seen[s.ID] = true
					out = append(out, s)
				}
			}
		}
	}
	return out
}

func (p *impBillPlan) previewImport() *PreviewImport {
	pi := &PreviewImport{
		Columns: impColumns(p.table.Header, p.fields), Fields: impBillFieldOrder, Total: p.counts.total, New: p.counts.add, Update: p.counts.update,
		Duplicate: p.counts.skip, Invalid: p.counts.invalid, Ambiguous: p.counts.amb, Unmatched: p.counts.unmatched, OnExisting: p.onEx,
		Notes: p.notes,
	}
	for i, r := range p.rows {
		if i < impPreviewRows {
			pi.Rows = append(pi.Rows, ImpRow{Line: r.line, Cells: r.cells, Status: r.status, Note: r.note, Match: matchAlias(r), Candidates: r.candidates})
		}
		if (r.status == "invalid" || r.status == "ambiguous" || r.status == "unmatched") && len(pi.Issues) < 30 {
			s := fmt.Sprintf(i18n.Tr("第 %d 行：%s"), r.line, r.note)
			if len(r.candidates) > 0 {
				s += "（" + strings.Join(r.candidates, " / ") + "）"
			}
			pi.Issues = append(pi.Issues, s)
		}
	}
	pi.Issues = append(pi.Issues, p.table.Issues...)
	if p.counts.amb+p.counts.unmatched > 0 {
		pi.Notes = append(pi.Notes, fmt.Sprintf(i18n.Tr("%d 行没有匹配到服务器，不会写入"), p.counts.amb+p.counts.unmatched))
	}
	return pi
}

func matchAlias(r impBillRow) string {
	if r.status == "new" || r.status == "update" || r.status == "skip" {
		return r.server.Alias
	}
	return ""
}

// ---- the action

func impBillingPrepare(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	if a.Bool("dry_run") {
		return nil, nil
	}
	att, set, data, err := impSource(ctx, e, a.Str("file"))
	if err != nil {
		return nil, err
	}
	plan, err := buildImpBilling(ctx, e, att.Name, data, a)
	if err != nil {
		return nil, fail("bad_args", ErrBadArgs, "%v", err)
	}
	if plan.counts.add+plan.counts.update == 0 {
		return nil, fail("bad_args", ErrBadArgs, "%s", fmt.Sprintf(i18n.Tr("没有可写入的行：%d 行无效，%d 行没有匹配到服务器，%d 行已有账单或被跳过"), plan.counts.invalid, plan.counts.amb+plan.counts.unmatched, plan.counts.skip))
	}
	lvl := risk.Medium
	pi := plan.previewImport()
	if plan.counts.update > 0 {
		lvl = risk.High // existing billing data is replaced
		pi.Notes = append(pi.Notes, i18n.Tr("会替换已有的账单信息"))
	}
	desc := fmt.Sprintf(i18n.Tr("从账单「%s」（%s）写入费用：新增 %d 台，替换 %d 台，其余 %d 行不写入"), att.Name, att.Short(), plan.counts.add, plan.counts.update, plan.counts.total-plan.counts.add-plan.counts.update)
	return &Prepared{Level: lvl, Verify: impVerify(set, att), Preview: &Preview{
		Kind: "import_billing", Describe: desc, Files: []PreviewFile{impFileInfo(att)}, Import: pi, External: externalSource(callFrom(ctx).caller),
	}}, nil
}

func impBillingRun(ctx context.Context, e *Env, a Args) (Result, error) {
	att, _, data, err := impSource(ctx, e, a.Str("file"))
	if err != nil {
		return Result{}, err
	}
	plan, err := buildImpBilling(ctx, e, att.Name, data, a)
	if err != nil {
		return Result{}, fail("bad_args", ErrBadArgs, "%v", err)
	}
	if a.Bool("dry_run") {
		return impBillingDryRun(plan), nil
	}
	var written, replaced []string
	type failure struct {
		Line   int    `json:"line"`
		Reason string `json:"reason"`
	}
	var failed []failure
	for _, r := range plan.rows {
		if r.status != "new" && r.status != "update" {
			continue
		}
		if err := e.Core.BillingSave(ctx, r.bill); err != nil {
			failed = append(failed, failure{r.line, err.Error()})
			continue
		}
		if r.status == "update" {
			replaced = append(replaced, r.server.Alias)
		} else {
			written = append(written, r.server.Alias)
		}
	}
	if len(written)+len(replaced) > 0 && e.Host != nil {
		_ = e.Host.Reload(ctx)
	}
	return Result{
		Summary: fmt.Sprintf(i18n.Tr("新增 %d 台费用，替换 %d 台，%d 行未写入，%d 台失败"), len(written), len(replaced), plan.counts.total-len(written)-len(replaced)-len(failed), len(failed)),
		Data: map[string]any{"created": impFirst(written, 50), "replaced": impFirst(replaced, 50), "not_written": plan.counts.total - len(written) - len(replaced) - len(failed),
			"failed": failed, "unmatched": plan.counts.unmatched, "ambiguous": plan.counts.amb, "invalid": plan.counts.invalid},
	}, nil
}

func impBillingDryRun(p *impBillPlan) Result {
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
		Line       int      `json:"line"`
		Status     string   `json:"status"`
		Reason     string   `json:"reason"`
		Candidates []string `json:"candidates,omitempty"`
	}
	var issues []issue
	for _, r := range p.rows {
		if (r.status == "invalid" || r.status == "ambiguous" || r.status == "unmatched") && len(issues) < 30 {
			issues = append(issues, issue{r.line, r.status, r.note, r.candidates})
		}
	}
	d := map[string]any{
		"format": p.format, "pdf": p.pdf, "columns": p.table.Header, "mapping": mapping, "ignored_columns": nonNil(ignored), "rows": p.counts.total,
		"would_create": p.counts.add, "would_replace": p.counts.update, "kept_existing_or_skipped": p.counts.skip, "invalid": p.counts.invalid,
		"ambiguous": p.counts.amb, "unmatched": p.counts.unmatched, "problem_rows": issues, "on_existing": p.onEx,
		"next": "call again without dry_run: the user then checks every value in the preview and approves; use assign / skip / mapping for the problem rows",
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("%d 行：可新增 %d，可替换 %d，歧义 %d，未匹配 %d，无效 %d"), p.counts.total, p.counts.add, p.counts.update, p.counts.amb, p.counts.unmatched, p.counts.invalid), Data: d}
}
