package netproxy

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"golang.org/x/net/http/httpproxy"
)

// SystemProxy is the proxy the operating system or the environment is configured with.
type SystemProxy struct {
	HTTP    string `json:"http"`  // URL of the proxy for http:// requests ("" = none)
	HTTPS   string `json:"https"` // ... for https:// requests
	All     string `json:"all"`   // ... for everything else (ALL_PROXY, a SOCKS proxy)
	NoProxy string `json:"no_proxy"`
	Source  string `json:"source"` // env | gsettings | kde | windows | macos | "" (none found)
	PAC     string `json:"pac"`    // auto-config script URL; shown, but not supported
}

// Empty reports that no proxy was found.
func (s SystemProxy) Empty() bool { return s.HTTP == "" && s.HTTPS == "" && s.All == "" }

// Config is the httpproxy configuration of s (ALL_PROXY fills the schemes that have no proxy of their own).
func (s SystemProxy) config() *httpproxy.Config {
	c := &httpproxy.Config{HTTPProxy: s.HTTP, HTTPSProxy: s.HTTPS, NoProxy: s.NoProxy}
	if c.HTTPProxy == "" {
		c.HTTPProxy = s.All
	}
	if c.HTTPSProxy == "" {
		c.HTTPSProxy = s.All
	}
	return c
}

// ProxyFor is the proxy for a request URL (nil = direct).
func (s SystemProxy) ProxyFor(u *url.URL) (*url.URL, error) { return s.config().ProxyFunc()(u) }

// Describe is a one-line description for the settings page, credentials masked.
func (s SystemProxy) Describe() string {
	if s.Empty() {
		if s.PAC != "" {
			return i18n.Tr("检测到自动配置脚本（PAC），暂不支持，将直接连接") + " " + mask(s.PAC)
		}
		return i18n.Tr("未检测到系统代理")
	}
	var parts []string
	if s.HTTP != "" {
		parts = append(parts, "HTTP "+mask(s.HTTP))
	}
	if s.HTTPS != "" {
		parts = append(parts, "HTTPS "+mask(s.HTTPS))
	}
	if s.All != "" {
		parts = append(parts, i18n.Tr("全部")+" "+mask(s.All))
	}
	if s.NoProxy != "" {
		parts = append(parts, i18n.Tr("直连")+" "+s.NoProxy)
	}
	src := map[string]string{"env": i18n.Tr("环境变量"), "gsettings": "GNOME", "kde": "KDE", "windows": "Windows", "macos": "macOS"}[s.Source]
	if src != "" {
		parts = append(parts, i18n.Tr("来源：")+src)
	}
	return strings.Join(parts, " · ")
}

// mask hides the password of a proxy URL.
func mask(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	c := *u
	if _, has := u.User.Password(); has {
		c.User = url.UserPassword(u.User.Username(), "***")
	}
	return c.String()
}

// System detects the system proxy: environment variables first (what a terminal-started app inherits), then the
// desktop's own setting (GNOME gsettings, KDE kioslaverc, Windows registry, macOS scutil).
func System() SystemProxy {
	if s := fromEnv(os.Getenv); !s.Empty() {
		return s
	}
	if s := desktopProxy(); !s.Empty() || s.PAC != "" {
		return s
	}
	return SystemProxy{}
}

func fromEnv(get func(string) string) SystemProxy {
	pick := func(names ...string) string {
		for _, n := range names {
			if v := strings.TrimSpace(get(n)); v != "" {
				return normURL(v)
			}
		}
		return ""
	}
	s := SystemProxy{
		HTTP:    pick("HTTP_PROXY", "http_proxy"),
		HTTPS:   pick("HTTPS_PROXY", "https_proxy"),
		All:     pick("ALL_PROXY", "all_proxy"),
		NoProxy: strings.TrimSpace(firstNonEmpty(get("NO_PROXY"), get("no_proxy"))),
	}
	if !s.Empty() {
		s.Source = "env"
	}
	return s
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

// normURL gives a bare host:port the http:// scheme.
func normURL(v string) string {
	if !strings.Contains(v, "://") {
		return "http://" + v
	}
	return v
}

// hostPortURL builds scheme://host:port (empty when host is).
func hostPortURL(scheme, host, port string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if port != "" && port != "0" {
		host = net.JoinHostPort(strings.Trim(host, "[]"), port)
	}
	return scheme + "://" + host
}

// ---- parsers (OS independent, so they are testable everywhere)

// parseGSettings reads the output of `gsettings get org.gnome.system.proxy[.http|.https|.socks] <key>` answers.
// get returns the raw value text of a schema/key ("" when absent).
func parseGSettings(get func(schema, key string) string) SystemProxy {
	unq := func(v string) string { return strings.Trim(strings.TrimSpace(v), `'"`) }
	mode := unq(get("org.gnome.system.proxy", "mode"))
	s := SystemProxy{Source: "gsettings"}
	switch mode {
	case "auto":
		s.PAC = unq(get("org.gnome.system.proxy", "autoconfig-url"))
		return s
	case "manual":
	default:
		return SystemProxy{}
	}
	one := func(schema, scheme string) string {
		host := unq(get(schema, "host"))
		port := strings.TrimSpace(get(schema, "port"))
		return hostPortURL(scheme, host, port)
	}
	s.HTTP = one("org.gnome.system.proxy.http", "http")
	s.HTTPS = one("org.gnome.system.proxy.https", "http")
	s.All = one("org.gnome.system.proxy.socks", "socks5")
	if s.HTTP != "" {
		if auth := strings.TrimSpace(get("org.gnome.system.proxy.http", "use-authentication")); auth == "true" {
			s.HTTP = withAuth(s.HTTP, unq(get("org.gnome.system.proxy.http", "authentication-user")), unq(get("org.gnome.system.proxy.http", "authentication-password")))
		}
	}
	s.NoProxy = strings.Join(parseGVariantList(get("org.gnome.system.proxy", "ignore-hosts")), ",")
	return s
}

func withAuth(raw, user, pass string) string {
	if user == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if pass != "" {
		u.User = url.UserPassword(user, pass)
	} else {
		u.User = url.User(user)
	}
	return u.String()
}

// parseGVariantList parses "['localhost', '127.0.0.0/8', '::1']" (and the typed "@as []").
func parseGVariantList(v string) []string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "@as ")
	v = strings.Trim(v, "[]")
	var out []string
	for _, p := range strings.Split(v, ",") {
		p = strings.Trim(strings.TrimSpace(p), `'"`)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseKioslaverc reads KDE's ~/.config/kioslaverc: [Proxy Settings] ProxyType=1 (manual), httpProxy=http://host port ...
func parseKioslaverc(r io.Reader) SystemProxy {
	kv := map[string]string{}
	in := false
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			in = line == "[Proxy Settings]"
			continue
		}
		if !in {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return kdeFromMap(kv)
}

func kdeFromMap(kv map[string]string) SystemProxy {
	s := SystemProxy{Source: "kde"}
	switch kv["ProxyType"] {
	case "1":
	case "2":
		s.PAC = kv["Proxy Config Script"]
		return s
	default: // 0 none, 3 auto-detect, 4 environment variables (the env pass already handled it)
		return SystemProxy{}
	}
	// KDE writes "http://host 8080" (a space before the port) or "http://host:8080".
	fix := func(v string) string {
		v = strings.TrimSpace(v)
		if v == "" {
			return ""
		}
		if f := strings.Fields(v); len(f) == 2 {
			if _, err := strconv.Atoi(f[1]); err == nil {
				v = f[0] + ":" + f[1]
			}
		}
		return normURL(v)
	}
	s.HTTP, s.HTTPS = fix(kv["httpProxy"]), fix(kv["httpsProxy"])
	if socks := fix(kv["socksProxy"]); socks != "" {
		switch {
		case strings.HasPrefix(socks, "socks://"):
			socks = "socks5://" + strings.TrimPrefix(socks, "socks://")
		case strings.HasPrefix(socks, "http://"):
			socks = "socks5://" + strings.TrimPrefix(socks, "http://")
		}
		s.All = socks
	}
	s.NoProxy = kv["NoProxyFor"]
	return s
}

// parseScutil reads `scutil --proxy` output (macOS):  HTTPEnable : 1 / HTTPProxy : host / HTTPPort : 8080 ...
func parseScutil(out string) SystemProxy {
	kv := map[string]string{}
	var exceptions []string
	inEx := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "ExceptionsList"):
			inEx = true
		case inEx && line == "}":
			inEx = false
		case inEx:
			if _, v, ok := strings.Cut(line, ":"); ok {
				exceptions = append(exceptions, strings.TrimSpace(v))
			}
		default:
			if k, v, ok := strings.Cut(line, " : "); ok {
				kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	s := SystemProxy{Source: "macos", NoProxy: strings.Join(exceptions, ",")}
	if kv["HTTPEnable"] == "1" {
		s.HTTP = hostPortURL("http", kv["HTTPProxy"], kv["HTTPPort"])
	}
	if kv["HTTPSEnable"] == "1" {
		s.HTTPS = hostPortURL("http", kv["HTTPSProxy"], kv["HTTPSPort"])
	}
	if kv["SOCKSEnable"] == "1" {
		s.All = hostPortURL("socks5", kv["SOCKSProxy"], kv["SOCKSPort"])
	}
	if kv["ProxyAutoConfigEnable"] == "1" && s.Empty() {
		s.PAC = kv["ProxyAutoConfigURLString"]
	}
	return s
}

// parseWinProxy reads the registry values of Internet Settings: ProxyServer is "host:port" for all schemes or
// "http=h:p;https=h:p;socks=h:p"; ProxyOverride is "a;b;<local>".
func parseWinProxy(enable bool, server, override, pac string) SystemProxy {
	s := SystemProxy{Source: "windows"}
	if !enable || strings.TrimSpace(server) == "" {
		s.PAC = pac
		if s.PAC == "" {
			return SystemProxy{}
		}
		return s
	}
	if !strings.Contains(server, "=") {
		if strings.Contains(server, "://") {
			s.HTTP, s.HTTPS = server, server
		} else {
			s.HTTP, s.HTTPS = "http://"+server, "http://"+server
		}
	} else {
		for _, part := range strings.Split(server, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
			if !ok || v == "" {
				continue
			}
			switch strings.ToLower(k) {
			case "http":
				s.HTTP = normURL(v)
			case "https":
				s.HTTPS = normURL(v)
			case "socks":
				s.All = "socks5://" + strings.TrimPrefix(v, "socks5://")
			}
		}
	}
	var no []string
	for _, p := range strings.Split(override, ";") {
		p = strings.TrimSpace(p)
		switch p {
		case "":
		case "<local>": // every host without a dot
			no = append(no, "localhost")
		default:
			no = append(no, p)
		}
	}
	s.NoProxy = strings.Join(no, ",")
	return s
}

// runCmd runs a command with a short timeout and returns its stdout; tests replace it.
var runCmd = func(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}

// lookPath finds a program on PATH; tests replace it.
var lookPath = exec.LookPath
