// Package sshconfig parses an OpenSSH client config (~/.ssh/config) into importable hosts.
// Only concrete Host aliases are returned; wildcard blocks (Host *, Host *.example.com) are not
// listed but do supply defaults, as in OpenSSH (the first value found for a keyword wins).
// Match blocks are ignored. Include directives are followed (relative paths are resolved against
// the directory of ~/.ssh), to a depth of 5.
package sshconfig

import (
	"bufio"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Host is one concrete alias with its effective settings.
type Host struct {
	Alias        string   `json:"alias"`
	HostName     string   `json:"hostname"` // defaults to Alias
	User         string   `json:"user"`
	Port         int      `json:"port"` // defaults to 22
	IdentityFile string   `json:"identity_file"`
	ProxyJump    string   `json:"proxy_jump"` // raw value, e.g. "bastion" or "u@b:2222,c"
	Jumps        []string `json:"jumps"`      // ProxyJump split on commas, user@ and :port removed
}

type block struct {
	patterns []string
	kv       map[string]string
}

// ParseFile reads a config file and its includes.
func ParseFile(file string) ([]Host, error) {
	var blocks []block
	if err := load(file, filepath.Dir(file), 0, &blocks); err != nil {
		return nil, err
	}
	return resolve(blocks), nil
}

// DefaultPath is ~/.ssh/config.
func DefaultPath() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".ssh", "config")
}

func load(file, dir string, depth int, blocks *[]block) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	var cur *block
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, val := splitLine(sc.Text())
		switch key {
		case "":
			continue
		case "host":
			*blocks = append(*blocks, block{patterns: fields(val), kv: map[string]string{}})
			cur = &(*blocks)[len(*blocks)-1]
		case "match":
			*blocks = append(*blocks, block{kv: map[string]string{}}) // never matches
			cur = &(*blocks)[len(*blocks)-1]
		case "include":
			if depth >= 5 {
				continue
			}
			for _, pat := range fields(val) {
				if strings.HasPrefix(pat, "~/") {
					if h, e := os.UserHomeDir(); e == nil {
						pat = filepath.Join(h, pat[2:])
					}
				} else if !filepath.IsAbs(pat) {
					pat = filepath.Join(dir, pat)
				}
				matches, _ := filepath.Glob(pat)
				for _, m := range matches {
					_ = load(m, dir, depth+1, blocks) // an unreadable include is skipped
				}
			}
			cur = nil
		default:
			if cur == nil {
				// Keywords before any Host apply to everything.
				*blocks = append(*blocks, block{patterns: []string{"*"}, kv: map[string]string{}})
				cur = &(*blocks)[len(*blocks)-1]
			}
			if _, seen := cur.kv[key]; !seen {
				cur.kv[key] = val
			}
		}
	}
	return sc.Err()
}

// splitLine returns the lower-cased keyword and its value; "Key=value" and "Key value" are both accepted.
func splitLine(line string) (string, string) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", ""
	}
	i := strings.IndexAny(line, " \t=")
	if i < 0 {
		return strings.ToLower(line), ""
	}
	key := strings.ToLower(line[:i])
	val := strings.TrimLeft(line[i:], " \t")
	val = strings.TrimSpace(strings.TrimPrefix(val, "="))
	if !strings.HasPrefix(val, `"`) {
		if j := strings.Index(val, " #"); j >= 0 {
			val = strings.TrimSpace(val[:j])
		}
	}
	return key, strings.Trim(val, `"`)
}

func fields(s string) []string {
	var out []string
	for _, f := range strings.Fields(s) {
		out = append(out, strings.Trim(f, `"`))
	}
	return out
}

func isPattern(p string) bool { return strings.ContainsAny(p, "*?!") }

// matches reports whether the block applies to alias (with "!" negations).
func (b block) matches(alias string) bool {
	ok := false
	for _, p := range b.patterns {
		if strings.HasPrefix(p, "!") {
			if m, _ := path.Match(p[1:], alias); m {
				return false
			}
			continue
		}
		if m, _ := path.Match(p, alias); m {
			ok = true
		}
	}
	return ok
}

func resolve(blocks []block) []Host {
	var out []Host
	seen := map[string]bool{}
	for _, b := range blocks {
		for _, p := range b.patterns {
			if isPattern(p) || seen[p] {
				continue
			}
			seen[p] = true
			get := func(k string) string {
				for _, bb := range blocks {
					if bb.matches(p) {
						if v, ok := bb.kv[k]; ok {
							return v
						}
					}
				}
				return ""
			}
			h := Host{Alias: p, HostName: get("hostname"), User: get("user"), IdentityFile: get("identityfile"), ProxyJump: get("proxyjump")}
			if h.HostName == "" {
				h.HostName = p
			}
			h.HostName = strings.ReplaceAll(h.HostName, "%h", p)
			h.Port = 22
			if n, err := strconv.Atoi(get("port")); err == nil && n > 0 {
				h.Port = n
			}
			if strings.EqualFold(h.ProxyJump, "none") {
				h.ProxyJump = ""
			}
			for _, j := range strings.Split(h.ProxyJump, ",") {
				j = strings.TrimSpace(j)
				if i := strings.LastIndex(j, "@"); i >= 0 {
					j = j[i+1:]
				}
				if i := strings.LastIndex(j, ":"); i >= 0 && !strings.Contains(j, "]") {
					j = j[:i]
				}
				if j != "" {
					h.Jumps = append(h.Jumps, j)
				}
			}
			out = append(out, h)
		}
	}
	return out
}
