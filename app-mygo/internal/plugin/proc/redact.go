package proc

import (
	"encoding/json"
	"net/url"
	"sort"
	"strings"
)

// minSecretLen：短于此长度的值不擦除（否则会把正常文字也替换掉）。
const minSecretLen = 4

type redactor struct{ pairs []string }

func newRedactor(secrets map[string]string, extra []string) *redactor {
	seen := map[string]bool{}
	var vals []string
	add := func(v string) {
		if len(v) < minSecretLen || seen[v] {
			return
		}
		seen[v] = true
		vals = append(vals, v)
	}
	var base []string
	for _, v := range secrets {
		base = append(base, v)
	}
	base = append(base, extra...)
	for _, v := range base {
		add(v)
		// JSON 转义与 URL 转义形式
		if b, err := json.Marshal(v); err == nil && len(b) > 2 {
			add(string(b[1 : len(b)-1]))
		}
		add(url.QueryEscape(v))
		add(url.PathEscape(v))
		// 每一行单独的密钥片段（多行私钥）
		if strings.Contains(v, "\n") {
			for _, ln := range strings.Split(v, "\n") {
				add(strings.TrimSpace(ln))
			}
		}
	}
	sort.Slice(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
	r := &redactor{}
	for _, v := range vals {
		r.pairs = append(r.pairs, v, "***")
	}
	return r
}

func (r *redactor) String(s string) string {
	if len(r.pairs) == 0 {
		return s
	}
	return strings.NewReplacer(r.pairs...).Replace(s)
}

func (r *redactor) Bytes(b []byte) []byte { return []byte(r.String(string(b))) }
