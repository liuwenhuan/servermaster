package transfer

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
)

// ConfigType says how to check and apply one kind of service configuration. The assistant only ever picks a Name;
// the commands come from this table. Add a type by appending to configTypes (or RegisterConfigType).
type ConfigType struct {
	Name  string
	Title string
	// Validate is a shell command; {file} is the candidate configuration. A non-zero exit means "invalid".
	Validate string
	// InPlace validates after the new file is installed (configurations that include other files or must sit at their
	// own path, like nginx's); a failure restores the backup. Otherwise the candidate is checked as a private copy
	// before the target is touched.
	InPlace bool
	// Reload makes the service read the new configuration. Empty = nothing to reload (sudoers).
	Reload string
	// Mode, when non-zero, is the permission the file must have (sudoers: 0440).
	Mode fs.FileMode
	// Paths are prefixes (ending in /) or exact paths used by DetectConfigType.
	Paths []string
}

var (
	typesMu     sync.Mutex
	configTypes = []ConfigType{
		{Name: "nginx", Title: "nginx", Validate: "nginx -t", InPlace: true,
			Reload: "systemctl reload nginx 2>/dev/null || nginx -s reload",
			Paths:  []string{"/etc/nginx/", "/usr/local/nginx/conf/", "/usr/local/etc/nginx/"}},
		{Name: "sshd", Title: "OpenSSH server (sshd_config)", Validate: "sshd -t -f {file}",
			Reload: `systemctl reload sshd 2>/dev/null || systemctl reload ssh 2>/dev/null || kill -HUP "$(cat /run/sshd.pid /var/run/sshd.pid 2>/dev/null | head -n1)"`,
			Paths:  []string{"/etc/ssh/sshd_config", "/etc/ssh/sshd_config.d/"}},
		{Name: "sudoers", Title: "sudoers", Validate: "visudo -cf {file}", Mode: 0o440,
			Paths: []string{"/etc/sudoers", "/etc/sudoers.d/"}},
		{Name: "apache", Title: "Apache httpd", InPlace: true,
			Validate: `if command -v apachectl >/dev/null 2>&1; then apachectl configtest; elif command -v apache2ctl >/dev/null 2>&1; then apache2ctl configtest; else httpd -t; fi`,
			Reload:   `systemctl reload apache2 2>/dev/null || systemctl reload httpd 2>/dev/null || apachectl graceful`,
			Paths:    []string{"/etc/apache2/", "/etc/httpd/"}},
		{Name: "haproxy", Title: "HAProxy", Validate: "haproxy -c -f {file}",
			Reload: "systemctl reload haproxy", Paths: []string{"/etc/haproxy/"}},
		{Name: "named", Title: "BIND (named)", Validate: "named-checkconf {file}",
			Reload: "systemctl reload named 2>/dev/null || systemctl reload bind9 2>/dev/null || rndc reload",
			Paths:  []string{"/etc/bind/", "/etc/named.conf", "/etc/named/"}},
		{Name: "caddy", Title: "Caddy", Validate: "caddy validate --config {file} --adapter caddyfile",
			Reload: "systemctl reload caddy", Paths: []string{"/etc/caddy/"}},
		{Name: "systemd", Title: "systemd unit", Validate: "systemd-analyze verify {file}",
			Reload: "systemctl daemon-reload",
			Paths:  []string{"/etc/systemd/system/", "/usr/lib/systemd/system/", "/lib/systemd/system/"}},
	}
)

// ConfigTypes lists the known configuration types.
func ConfigTypes() []ConfigType {
	typesMu.Lock()
	defer typesMu.Unlock()
	return slices.Clone(configTypes)
}

// RegisterConfigType adds (or replaces) a type.
func RegisterConfigType(t ConfigType) {
	typesMu.Lock()
	defer typesMu.Unlock()
	for i := range configTypes {
		if configTypes[i].Name == t.Name {
			configTypes[i] = t
			return
		}
	}
	configTypes = append(configTypes, t)
}

func lookupConfigType(name string) (ConfigType, bool) {
	typesMu.Lock()
	defer typesMu.Unlock()
	for _, t := range configTypes {
		if t.Name == name {
			return t, true
		}
	}
	return ConfigType{}, false
}

// DetectConfigType guesses the type from the remote path ("" when it cannot tell).
func DetectConfigType(remotePath string) string {
	if t := wfiDetect(remotePath); t != "" {
		return t
	}
	p := path.Clean(strings.ReplaceAll(remotePath, `\`, "/"))
	if path.Base(p) == "Caddyfile" {
		return "caddy"
	}
	typesMu.Lock()
	defer typesMu.Unlock()
	for _, t := range configTypes {
		for _, pre := range t.Paths {
			if strings.HasSuffix(pre, "/") && strings.HasPrefix(p, pre) || p == pre {
				return t.Name
			}
		}
	}
	return ""
}
