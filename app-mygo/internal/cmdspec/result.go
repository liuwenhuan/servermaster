// Package cmdspec is the tooling around the command (template) manifest: the result protocol a script reports
// with, the linter, and the dry run. The format is documented in docs/commands-spec.md.
package cmdspec

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/xray"
)

// Marker starts the last line of a script's output: the rest of the line is a Result as JSON.
const Marker = "__VPSM_RESULT__"

// Block kinds.
const (
	KindLink  = "link"
	KindKV    = "kv"
	KindTable = "table"
	KindText  = "text"
	KindLog   = "log"
)

// Kinds are the block kinds a result may carry.
var Kinds = []string{KindLink, KindKV, KindTable, KindText, KindLog}

// Result is what a script reports.
type Result struct {
	OK      bool    `json:"ok"`
	Error   string  `json:"error,omitempty"`
	Title   string  `json:"title,omitempty"`   // the window title; the command's name when empty
	Summary string  `json:"summary,omitempty"` // a short line for the success badge
	Blocks  []Block `json:"blocks,omitempty"`
}

// Block is one piece of a result, shown in order.
type Block struct {
	Kind    string   `json:"kind"`
	Title   string   `json:"title,omitempty"`
	URL     string   `json:"url,omitempty"` // link
	QR      bool     `json:"qr,omitempty"`  // link: also show a QR code
	Pairs   []Pair   `json:"pairs,omitempty"`
	Columns []string `json:"columns,omitempty"`
	Rows    [][]Cell `json:"rows,omitempty"`
	Text    string   `json:"text,omitempty"` // text, log
}

// Pair is one line of a kv block: ["key", "value"] or {"k":…, "v":…} in JSON.
type Pair struct{ K, V string }

// UnmarshalJSON accepts ["key","value"] and {"k":"key","v":"value"} (also "key"/"value").
func (p *Pair) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '[' {
		var a []Cell
		if err := json.Unmarshal(b, &a); err != nil {
			return err
		}
		if len(a) != 2 {
			return fmt.Errorf("a pair has two items, got %d", len(a))
		}
		p.K, p.V = string(a[0]), string(a[1])
		return nil
	}
	var m map[string]Cell
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	p.K, p.V = string(m["k"]), string(m["v"])
	if p.K == "" {
		p.K = string(m["key"])
	}
	if p.V == "" {
		p.V = string(m["value"])
	}
	return nil
}

// MarshalJSON writes the compact [key, value] form.
func (p Pair) MarshalJSON() ([]byte, error) { return json.Marshal([]string{p.K, p.V}) }

// Cell is a table cell or pair item: any JSON scalar, kept as text.
type Cell string

// UnmarshalJSON accepts strings, numbers, booleans and null.
func (c *Cell) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*c = Cell(s)
		return nil
	}
	if len(b) > 0 && (b[0] == '{' || b[0] == '[') {
		return fmt.Errorf("a cell must be a string, number or boolean")
	}
	if string(b) == "null" {
		*c = ""
		return nil
	}
	*c = Cell(b)
	return nil
}

// Parse reads the last result line of an output and fills in the server it came from: host is its address and
// name its alias ({{host}} and {{name}} in the result, see Resolve). ok is false when there is no result line that
// parses. The legacy __VPSM_XRAY__ line of the Xray command is converted to blocks (a share link with a QR code).
func Parse(out []byte, host, name string) (Result, bool) {
	r, ok := parseLast(out, host, name)
	if !ok {
		return Result{}, false
	}
	return r.Resolve(host, name), true
}

// Has says whether the output holds a result line (either form).
func Has(out []byte) bool {
	_, ok := parseLast(out, "", "")
	return ok
}

func parseLast(out []byte, host, name string) (Result, bool) {
	var found Result
	ok := false
	for _, line := range bytes.Split(out, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if i := bytes.Index(line, []byte(Marker)); i >= 0 {
			var r Result
			if json.Unmarshal(line[i+len(Marker):], &r) == nil {
				found, ok = r, true
			}
			continue
		}
		if i := bytes.Index(line, []byte(xray.Marker)); i >= 0 {
			var x xray.Result
			if json.Unmarshal(line[i+len(xray.Marker):], &x) == nil {
				found, ok = FromXray(x, host, name), true
			}
		}
	}
	return found, ok
}

// FromXray converts what the old Xray command reported into a result with the share link of the server at host.
func FromXray(x xray.Result, host, name string) Result {
	r := Result{OK: x.OK, Error: x.Error, Title: "Xray"}
	if !x.OK {
		return r
	}
	r.Summary = i18n.Tr("安装成功，自测通过")
	pairs := []Pair{{i18n.Tr("版本"), x.Version}, {i18n.Tr("协议"), x.ProtoLabel()}, {i18n.Tr("端口"), fmt.Sprint(x.Port)}}
	if x.Proto == "" || x.Proto == "reality" {
		pairs = append(pairs, Pair{i18n.Tr("伪装域名"), x.SNI})
	}
	if x.Checks != "" {
		pairs = append(pairs, Pair{i18n.Tr("自测"), x.Checks})
	}
	r.Blocks = []Block{{Kind: KindKV, Pairs: pairs}, {Kind: KindLink, Title: i18n.Tr("分享链接"), URL: x.Link(host, name), QR: true}}
	return r
}

// Resolve fills {{host}} (the server's address) and {{name}} (its alias) into the text of the result. In a link,
// an IPv6 address is put in brackets and the name is escaped for a URL fragment; inside the base64 payload of a
// vmess:// link (JSON) the payload is decoded, filled with the plain address and encoded again.
func (r Result) Resolve(host, name string) Result {
	out := r
	out.Blocks = make([]Block, len(r.Blocks))
	rep := strings.NewReplacer("{{host}}", host, "{{name}}", name)
	for i, b := range r.Blocks {
		b.Title, b.Text = rep.Replace(b.Title), rep.Replace(b.Text)
		if b.URL != "" {
			b.URL = resolveURL(b.URL, host, name)
		}
		b.Pairs = append([]Pair(nil), b.Pairs...)
		for j := range b.Pairs {
			b.Pairs[j] = Pair{rep.Replace(b.Pairs[j].K), rep.Replace(b.Pairs[j].V)}
		}
		out.Blocks[i] = b
	}
	out.Title, out.Summary, out.Error = rep.Replace(r.Title), rep.Replace(r.Summary), rep.Replace(r.Error)
	return out
}

func resolveURL(u, host, name string) string {
	plain := strings.Trim(host, "[]")
	if rest, ok := strings.CutPrefix(u, "vmess://"); ok {
		if raw, err := base64.StdEncoding.DecodeString(rest); err == nil {
			s := strings.NewReplacer("{{host}}", plain, "{{name}}", name).Replace(string(raw))
			return "vmess://" + base64.StdEncoding.EncodeToString([]byte(s))
		}
	}
	h := plain
	if ip := net.ParseIP(plain); ip != nil && strings.Contains(plain, ":") {
		h = "[" + plain + "]"
	}
	return strings.NewReplacer("{{host}}", h, "{{name}}", url.PathEscape(name)).Replace(u)
}

// Problems lists what is wrong with a result: an unknown block kind, a link without a URL, a table whose rows do
// not fit its columns. The window shows what it can, so these are reported to the author, not to the user.
func (r Result) Problems() []string {
	var out []string
	if !r.OK && strings.TrimSpace(r.Error) == "" {
		out = append(out, `"ok" is false but "error" says nothing`)
	}
	for i, b := range r.Blocks {
		at := fmt.Sprintf("block %d (%s)", i+1, b.Kind)
		switch b.Kind {
		case KindLink:
			if strings.TrimSpace(b.URL) == "" {
				out = append(out, at+`: a link needs "url"`)
			}
		case KindKV:
			if len(b.Pairs) == 0 {
				out = append(out, at+`: no "pairs"`)
			}
		case KindTable:
			if len(b.Columns) == 0 {
				out = append(out, at+`: a table needs "columns"`)
			}
			for j, row := range b.Rows {
				if len(row) != len(b.Columns) {
					out = append(out, fmt.Sprintf("%s: row %d has %d cells for %d columns", at, j+1, len(row), len(b.Columns)))
					break
				}
			}
		case KindText, KindLog:
			if b.Text == "" {
				out = append(out, at+`: no "text"`)
			}
		default:
			out = append(out, fmt.Sprintf("block %d: unknown kind %q (use %s)", i+1, b.Kind, strings.Join(Kinds, ", ")))
		}
	}
	return out
}

// LogTail is the end of an output without its result line, for the error window.
func LogTail(out []byte) string {
	var keep []string
	for _, l := range strings.Split(strings.ReplaceAll(string(out), "\r", ""), "\n") {
		if !strings.Contains(l, Marker) && !strings.Contains(l, xray.Marker) {
			keep = append(keep, l)
		}
	}
	if len(keep) > 80 {
		keep = keep[len(keep)-80:]
	}
	s := strings.TrimSpace(strings.Join(keep, "\n"))
	if len(s) > 16<<10 {
		s = s[len(s)-16<<10:]
	}
	return s
}
