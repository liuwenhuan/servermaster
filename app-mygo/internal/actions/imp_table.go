package actions

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"gopkg.in/yaml.v3"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// A table is what the import actions read a host list or a bill into: a header and rows of text, whatever the file
// was (CSV with any of the usual separators, JSON, YAML). Everything here runs on this machine.

const (
	impMaxBytes = 8 << 20
	impMaxRows  = 5000
)

type impRawRow struct {
	Line  int // CSV: line in the file (the header is 1); JSON/YAML: number of the item, from 1
	Cells []string
}

type impTable struct {
	Format string // "csv", "json", "yaml"
	Header []string
	Rows   []impRawRow
	Issues []string // lines that could not be read at all
}

func readImpFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, impMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > impMaxBytes {
		return nil, fmt.Errorf(i18n.Tr("文件超过 %d MB"), impMaxBytes>>20)
	}
	return b, nil
}

// impDecode turns the bytes of a text file into UTF-8: it drops a BOM, reads UTF-16 (Excel's "Unicode text"), and
// falls back to GBK (Excel on a Chinese Windows) when the bytes are not UTF-8.
func impDecode(b []byte) (string, error) {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		b = b[3:]
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}), bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		le := b[0] == 0xFF
		b = b[2:]
		u := make([]uint16, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			if le {
				u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
			} else {
				u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
			}
		}
		return string(utf16.Decode(u)), nil
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return "", errors.New(i18n.Tr("这不是文本文件"))
	}
	if !utf8.Valid(b) {
		out, err := simplifiedchinese.GBK.NewDecoder().Bytes(b)
		if err != nil || !utf8.Valid(out) {
			return "", errors.New(i18n.Tr("无法识别文件编码（请另存为 UTF-8）"))
		}
		return string(out), nil
	}
	return string(b), nil
}

// parseImpTable reads a host list or bill file. The format comes from the name and the first characters.
func parseImpTable(name string, data []byte) (impTable, error) {
	if files.IsBackupContent(data) {
		return impTable{}, files.ErrIsBackup()
	}
	text, err := impDecode(data)
	if err != nil {
		return impTable{}, err
	}
	trim := strings.TrimLeft(text, " \t\r\n")
	if trim == "" {
		return impTable{}, errors.New(i18n.Tr("文件是空的"))
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch {
	case ext == ".json" || (ext != ".csv" && ext != ".tsv" && ext != ".txt" && (trim[0] == '{' || trim[0] == '[')):
		return parseImpStructured("json", text)
	case ext == ".yaml" || ext == ".yml":
		return parseImpStructured("yaml", text)
	case ext == "" && (strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "---")):
		return parseImpStructured("yaml", text)
	}
	return parseImpCSV(text)
}

// impDelimiter picks the separator of a CSV file from its first lines: the one that occurs most, outside quotes.
func impDelimiter(text string) rune {
	best, bestN := ',', 0
	lines := 0
	counts := map[rune]int{}
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.TrimSpace(l) == "" {
			continue
		}
		in := false
		for _, r := range l {
			switch {
			case r == '"':
				in = !in
			case !in && (r == ',' || r == ';' || r == '\t' || r == '|'):
				counts[r]++
			}
		}
		if lines++; lines == 3 {
			break
		}
	}
	for _, d := range []rune{',', '\t', ';', '|'} { // ties go to the most usual
		if counts[d] > bestN {
			best, bestN = d, counts[d]
		}
	}
	return best
}

func parseImpCSV(text string) (impTable, error) {
	t := impTable{Format: "csv"}
	r := csv.NewReader(strings.NewReader(text))
	r.Comma = impDelimiter(text)
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	r.TrimLeadingSpace = true
	r.Comment = '#'
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		line, _ := r.FieldPos(0)
		if err != nil {
			var pe *csv.ParseError
			if errors.As(err, &pe) {
				line = pe.StartLine
			}
			t.Issues = append(t.Issues, fmt.Sprintf(i18n.Tr("第 %d 行无法解析"), line))
			continue
		}
		for i := range rec {
			rec[i] = strings.TrimSpace(rec[i])
		}
		if impBlank(rec) {
			continue
		}
		if t.Header == nil {
			t.Header = rec
			continue
		}
		if len(t.Rows) >= impMaxRows {
			return t, fmt.Errorf(i18n.Tr("行数超过 %d，请分批导入"), impMaxRows)
		}
		t.Rows = append(t.Rows, impRawRow{Line: line, Cells: rec})
	}
	if t.Header == nil {
		return t, errors.New(i18n.Tr("文件是空的"))
	}
	return t, nil
}

func impBlank(rec []string) bool {
	for _, c := range rec {
		if c != "" {
			return false
		}
	}
	return true
}

// parseImpStructured reads JSON (a YAML subset) and YAML: a list of objects, an object that holds such a list under
// one of the usual keys, or an object of objects named by their key.
func parseImpStructured(format, text string) (impTable, error) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(text), &root); err != nil {
		return impTable{}, fmt.Errorf(i18n.Tr("无法解析 %s：%v"), strings.ToUpper(format), firstLine(err.Error()))
	}
	n := &root
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	items, err := impItems(n)
	if err != nil {
		return impTable{}, err
	}
	t := impTable{Format: format}
	idx := map[string]int{}
	type rec map[string]string
	var recs []rec
	for i, it := range items {
		if len(recs) >= impMaxRows {
			return t, fmt.Errorf(i18n.Tr("条目超过 %d，请分批导入"), impMaxRows)
		}
		m := rec{}
		var order []string
		flattenImp(it, "", 0, func(k, v string) {
			if _, ok := m[k]; !ok {
				order = append(order, k)
			}
			m[k] = v
		})
		for _, k := range order {
			if _, ok := idx[k]; !ok {
				idx[k] = len(t.Header)
				t.Header = append(t.Header, k)
			}
		}
		recs = append(recs, m)
		_ = i
	}
	for i, m := range recs {
		cells := make([]string, len(t.Header))
		for k, v := range m {
			cells[idx[k]] = strings.TrimSpace(v)
		}
		if impBlank(cells) {
			continue
		}
		t.Rows = append(t.Rows, impRawRow{Line: i + 1, Cells: cells})
	}
	if len(t.Header) == 0 {
		return t, errors.New(i18n.Tr("文件里没有可导入的条目"))
	}
	return t, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// impItems finds the list of records in a parsed document.
func impItems(n *yaml.Node) ([]*yaml.Node, error) {
	switch n.Kind {
	case yaml.SequenceNode:
		return n.Content, nil
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			switch strings.ToLower(n.Content[i].Value) {
			case "servers", "hosts", "items", "data", "list", "rows", "records", "vps", "bills", "billing", "invoices", "machines":
				if v := n.Content[i+1]; v.Kind == yaml.SequenceNode || v.Kind == yaml.MappingNode {
					return impItems(v)
				}
			}
		}
		// name: {fields} (or name: address): every value is a record named by its key
		var out []*yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			rec := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Value: "name"}, {Kind: yaml.ScalarNode, Value: k.Value}}}
			switch v.Kind {
			case yaml.MappingNode:
				rec.Content = append(rec.Content, v.Content...)
			case yaml.ScalarNode:
				rec.Content = append(rec.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "host"}, v)
			default:
				return nil, errors.New(i18n.Tr("无法识别这个文件的结构：应是一个条目列表"))
			}
			out = append(out, rec)
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	return nil, errors.New(i18n.Tr("无法识别这个文件的结构：应是一个条目列表"))
}

// flattenImp calls put for every scalar of a record: nested objects become "a.b", lists of scalars "x,y".
func flattenImp(n *yaml.Node, prefix string, depth int, put func(k, v string)) {
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i].Value
			if prefix != "" {
				k = prefix + "." + k
			}
			flattenImp(n.Content[i+1], k, depth+1, put)
		}
	case yaml.SequenceNode:
		var parts []string
		for _, c := range n.Content {
			if c.Kind == yaml.ScalarNode {
				parts = append(parts, c.Value)
			}
		}
		put(prefix, strings.Join(parts, ","))
	case yaml.ScalarNode:
		if n.Tag == "!!null" {
			put(prefix, "")
			return
		}
		put(prefix, n.Value)
	case yaml.AliasNode:
		if n.Alias != nil {
			flattenImp(n.Alias, prefix, depth, put)
		}
	}
	_ = depth
}

// ---- columns -> fields

// impNorm makes a header comparable: lower case, no spaces and separators.
func impNorm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch r {
		case ' ', '_', '-', '.', ':', '：', '(', ')', '（', '）', '/', '\t', '*', '　', '"', '\'':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// impColumnFields maps normalized header names to fields. A header that is a path ("ssh.port") is looked up by its
// last part when the whole name is unknown.
type impSynonyms map[string]string

func mkSyn(m map[string][]string) impSynonyms {
	out := impSynonyms{}
	for field, names := range m {
		for _, n := range names {
			out[impNorm(n)] = field
		}
	}
	return out
}

var hostSyn = mkSyn(map[string][]string{
	"alias": {"name", "alias", "label", "title", "nickname", "名称", "别名", "服务器名", "服务器名称", "主机别名", "显示名", "名字", "机器名", "servername", "server", "vps", "instance", "实例名称", "实例"},
	"host": {"host", "ip", "ipaddress", "address", "addr", "主机", "主机地址", "地址", "ip地址", "服务器地址", "服务器ip", "公网ip", "ipv4", "主ip", "fqdn",
		"domain", "域名", "hostname", "主机名", "主机名称", "publicip", "serverip", "mainip", "sshhost", "hostaddress", "remotehost", "connectto"},
	"port":       {"port", "sshport", "端口", "端口号", "ssh端口"},
	"username":   {"user", "username", "login", "loginuser", "account", "用户", "用户名", "登录名", "账号", "帐号", "登录用户", "sshuser", "loginname"},
	"password":   {"password", "passwd", "pass", "pwd", "密码", "登录密码", "ssh密码", "rootpassword", "root密码", "loginpassword"},
	"passphrase": {"passphrase", "keypassphrase", "口令", "密钥口令", "密钥密码", "私钥密码", "私钥口令"},
	"key_path":   {"key", "keyfile", "keypath", "identityfile", "privatekey", "密钥", "密钥文件", "私钥", "私钥路径", "密钥路径", "sshkey", "identity"},
	"group":      {"group", "分组", "组", "分类", "category", "folder", "文件夹", "groupname"},
	"provider":   {"provider", "vendor", "服务商", "供应商", "厂商", "商家", "isp", "平台", "hosting"},
	"country":    {"country", "region", "国家", "地区", "国家地区", "国家/地区"},
	"city":       {"city", "location", "城市", "地点", "位置", "机房", "datacenter", "dc"},
	"note":       {"note", "notes", "remark", "remarks", "comment", "comments", "description", "desc", "备注", "说明", "描述", "memo"},
	"tags":       {"tags", "tag", "labels", "标签"},
	"auth_type":  {"authtype", "auth", "认证方式", "认证", "登录方式", "authmethod"},
})

// ambiguous host names: the address when nothing else is, else the display name.
var hostAmbiguous = map[string]bool{impNorm("hostname"): true, impNorm("主机名"): true, impNorm("主机名称"): true}

var billSyn = mkSyn(map[string][]string{
	"ref_ip":   {"ip", "ipaddress", "address", "ip地址", "主ip", "公网ip", "serverip", "mainip", "地址", "ipv4", "host", "主机", "主机地址"},
	"ref_name": {"name", "alias", "servername", "server", "名称", "服务器", "服务器名称", "实例", "实例名称", "label", "机器", "vps", "hostname", "主机名", "instance"},
	"ref_any":  {"主机名或ip", "hostnameorip", "主机名/ip", "host/ip", "hostorip", "服务器ip或名称", "标识", "identifier", "resource", "资源"},
	"provider": {"provider", "vendor", "服务商", "供应商", "商家", "厂商", "isp", "平台", "merchant"},
	"amount": {"amount", "price", "cost", "fee", "total", "金额", "价格", "费用", "单价", "年费", "月费", "应付", "合计", "总价", "续费价", "续费金额", "实付", "amountdue",
		"recurringamount", "renewalprice", "price(cny)", "应付金额"},
	"currency":   {"currency", "cur", "币种", "货币", "币别", "currencycode"},
	"cycle":      {"cycle", "period", "term", "billingcycle", "interval", "周期", "计费周期", "付款周期", "付费周期", "账期", "续费周期", "paymentcycle", "billingperiod", "付款方式"},
	"due":        {"due", "duedate", "nextdue", "expire", "expires", "expiry", "expirydate", "expiration", "expirationdate", "renewal", "renewaldate", "nextbilling", "nextpayment", "nextduedate", "到期", "到期日", "到期时间", "到期日期", "下次到期", "续费日期", "下次付款", "过期时间", "下次扣费", "有效期至"},
	"auto_renew": {"autorenew", "自动续费", "autorenewal", "autopay"},
})

// impMap decides the field of every column. override is the mapping the caller gave (field -> column name); it wins.
// The result has one entry per column ("" = not used).
func impMap(header []string, syn impSynonyms, override map[string]string, ambiguousToHost bool) []string {
	fields := make([]string, len(header))
	taken := map[string]bool{}
	for field, col := range override {
		for i, h := range header {
			if strings.EqualFold(strings.TrimSpace(h), strings.TrimSpace(col)) || impNorm(h) == impNorm(col) {
				fields[i] = field
				taken[field] = true
			}
		}
	}
	var amb []int
	for i, h := range header {
		if fields[i] != "" {
			continue
		}
		n := impNorm(h)
		f, ok := syn[n]
		if !ok && strings.Contains(h, ".") { // nested: ssh.port
			f, ok = syn[impNorm(h[strings.LastIndex(h, ".")+1:])]
		}
		if !ok && syn["password"] == "password" {
			f, ok = impContainsHint(n)
		}
		if ok && !taken[f] {
			if ambiguousToHost && hostAmbiguous[n] {
				amb = append(amb, i)
				continue
			}
			fields[i] = f
			taken[f] = true
		}
	}
	for _, i := range amb {
		switch {
		case !taken["host"]:
			fields[i], taken["host"] = "host", true
		case !taken["alias"]:
			fields[i], taken["alias"] = "alias", true
		}
	}
	return fields
}

// impContainsHint reads the headers that only contain the word: "root密码", "SSH Password (sensitive)".
func impContainsHint(n string) (string, bool) {
	switch {
	case strings.Contains(n, "passphrase") || strings.Contains(n, "口令"):
		return "passphrase", true
	case strings.Contains(n, "password") || strings.Contains(n, "密码"):
		return "password", true
	}
	return "", false
}

func impColumns(header, fields []string) []ImpColumn {
	out := make([]ImpColumn, len(header))
	for i, h := range header {
		out[i] = ImpColumn{Name: h, Field: fields[i]}
	}
	return out
}

// impMappingArg reads the `mapping` object: field -> column name.
func impMappingArg(a Args) map[string]string {
	out := map[string]string{}
	for k, v := range a.Obj("mapping") {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out[strings.TrimSpace(k)] = s
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
