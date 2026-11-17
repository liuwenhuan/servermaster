// Package xray reads what the "安装或升级 Xray" built-in command reports and builds the share link from it.
package xray

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Marker starts the line the install script ends with; the rest of that line is JSON.
const Marker = "__VPSM_XRAY__"

// TemplateID is the id of the built-in command.
const TemplateID = "xray"

// Result is what the script reports: the settings it ended up with, or why it failed.
type Result struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Version string `json:"version,omitempty"`
	Proto   string `json:"proto,omitempty"` // reality | ss | vmess; empty is reality (older runs)
	Method  string `json:"method,omitempty"`
	Pass    string `json:"password,omitempty"`
	Path    string `json:"path,omitempty"`
	UUID    string `json:"uuid,omitempty"`
	Port    int    `json:"port,omitempty"`
	SNI     string `json:"sni,omitempty"`
	PBK     string `json:"pbk,omitempty"`
	SID     string `json:"sid,omitempty"`
	Flow    string `json:"flow,omitempty"`
	Name    string `json:"name,omitempty"`
	Checks  string `json:"checks,omitempty"` // what the self-test covered
}

// Parse finds the last marker line in the output of a run.
func Parse(out []byte) (Result, bool) {
	var found Result
	ok := false
	for _, line := range bytes.Split(out, []byte("\n")) {
		line = bytes.TrimSpace(line)
		i := bytes.Index(line, []byte(Marker))
		if i < 0 {
			continue
		}
		var r Result
		if json.Unmarshal(line[i+len(Marker):], &r) == nil {
			found, ok = r, true
		}
	}
	return found, ok
}

// ProtoLabel is the protocol as the user knows it.
func (r Result) ProtoLabel() string {
	switch r.Proto {
	case "ss":
		return "Shadowsocks"
	case "vmess":
		return "VMess+WebSocket"
	}
	return "VLESS+Reality"
}

// Link is the share link of the server reached at host (vless://, ss:// or vmess://). name is shown by the client.
func (r Result) Link(host, name string) string {
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		if ip := net.ParseIP(host); ip != nil {
			host = "[" + host + "]"
		}
	}
	if r.Name != "" {
		name = r.Name
	}
	switch r.Proto {
	case "ss":
		user := base64.RawURLEncoding.EncodeToString([]byte(r.Method + ":" + r.Pass))
		return fmt.Sprintf("ss://%s@%s:%d#%s", user, host, r.Port, url.PathEscape(name))
	case "vmess":
		j, _ := json.Marshal(map[string]string{"v": "2", "ps": name, "add": strings.Trim(host, "[]"), "port": strconv.Itoa(r.Port),
			"id": r.UUID, "aid": "0", "scy": "auto", "net": "ws", "type": "none", "host": "", "path": r.Path, "tls": ""})
		return "vmess://" + base64.StdEncoding.EncodeToString(j)
	}
	q := url.Values{}
	q.Set("encryption", "none")
	if r.Flow != "" {
		q.Set("flow", r.Flow)
	}
	q.Set("security", "reality")
	q.Set("sni", r.SNI)
	q.Set("fp", "chrome")
	q.Set("pbk", r.PBK)
	q.Set("sid", r.SID)
	q.Set("type", "tcp")
	// keep the readable order of the conventional links
	order := []string{"encryption", "flow", "security", "sni", "fp", "pbk", "sid", "type"}
	var parts []string
	for _, k := range order {
		if v := q.Get(k); v != "" {
			parts = append(parts, k+"="+url.QueryEscape(v))
		}
	}
	return fmt.Sprintf("vless://%s@%s:%d?%s#%s", r.UUID, host, r.Port, strings.Join(parts, "&"), url.PathEscape(name))
}
