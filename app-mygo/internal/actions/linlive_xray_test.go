package actions

// Live test of the built-in xray command on the real Linux host. Needs LIN_HOST and LIN_KEY (see
// linlive_stream_test.go). Only the ports 18443-18445 are used; the test removes xray again (official script, purge).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/cmdspec"
)

func linTplRun(t *testing.T, env *Env, id string, params map[string]any, timeout time.Duration) (string, cmdspec.Result, bool, error) {
	t.Helper()
	ctx := context.Background()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	res, err := Default(env).Call(ctx, approveNone(), "ops.run_template", mustJSON(map[string]any{"template": id, "servers": []string{"lin"}, "params": params}))
	var d struct {
		Results []struct {
			Status   string `json:"status"`
			ExitCode int    `json:"exit_code"`
			Output   string `json:"output"`
			Error    string `json:"error"`
		} `json:"results"`
	}
	b, _ := json.Marshal(res.Data)
	json.Unmarshal(b, &d)
	if len(d.Results) == 0 {
		return "", cmdspec.Result{}, false, err
	}
	out := d.Results[0].Output
	r, ok := cmdspec.Parse([]byte(out), os.Getenv("LIN_HOST"), "lin")
	if err == nil && d.Results[0].Error != "" {
		err = &tplErr{d.Results[0].Error}
	}
	return out, r, ok, err
}

type tplErr struct{ s string }

func (e *tplErr) Error() string { return e.s }

func linLink(r cmdspec.Result) string {
	for _, b := range r.Blocks {
		if b.Kind == cmdspec.KindLink {
			return b.URL
		}
	}
	return ""
}

func linXraySnap(t *testing.T, env *Env, label string) string {
	t.Helper()
	s := linSh(t, env, `echo "svc: $(systemctl is-active xray 2>&1) $(systemctl is-enabled xray 2>&1)"; echo "listen: $(ss -ltnp | grep -E ':184(43|44|45) ' | awk '{print $4, $6}' | tr '\n' ' ')"; echo "443 owner untouched: $(ss -ltn | grep -c ':443 ')"; find /usr/local /etc/systemd /var/log /var/lib /usr/share /etc /root -xdev -iname '*xray*' 2>/dev/null | sort | tr '\n' ' '; echo; stat -c '%a %U:%G %n' /usr/local/etc/xray/config.json 2>&1; ls /tmp | grep -E '^tmp\.' | wc -l`)
	t.Logf("[%s]\n%s", label, s)
	return s
}

func TestLinLiveXray(t *testing.T) {
	env := linKeyEnv(t)
	linSh(t, env, "mkdir -p "+linOps)
	if linSh(t, env, "test -e /usr/local/bin/xray && echo yes || echo no") != "no" {
		t.Fatal("xray is already installed on the host; refusing to touch it")
	}
	if linSh(t, env, "getent passwd xray >/dev/null && echo yes || echo no") != "no" {
		t.Fatal("the user xray already exists on the host")
	}
	before443 := linSh(t, env, "ss -ltnp | grep ':443 ' | head -3")
	removed := false
	purge := func() {
		if removed {
			return
		}
		removed = true
		out := linSh(t, env, `curl -fsSL --max-time 60 -o /tmp/vpsm-xray-remove.sh https://github.com/XTLS/Xray-install/raw/main/install-release.sh && bash /tmp/vpsm-xray-remove.sh remove --purge 2>&1 | tail -15; rm -f /tmp/vpsm-xray-remove.sh; getent passwd xray >/dev/null && userdel xray 2>&1; getent group xray >/dev/null && groupdel xray 2>&1; true`)
		t.Logf("purge: %s", out)
	}
	t.Cleanup(purge)
	base := linXraySnap(t, env, "before")

	// 1. the cancel path: stop a run while it downloads and installs
	st := time.Now()
	_, _, _, err := linTplRun(t, env, "xray", map[string]any{"端口": 18443}, 6*time.Second)
	t.Logf("cancelled after %v: err=%v", time.Since(st), err)
	if time.Since(st) > 20*time.Second {
		t.Errorf("a cancelled run took %v to return", time.Since(st))
	}
	time.Sleep(3 * time.Second)
	t.Logf("remote processes of the cancelled run: %s", linSh(t, env, `ps -eo pid,cmd | grep -E 'install-release|xray' | grep -v grep | head`))
	linXraySnap(t, env, "after cancel")
	purge() // if it got far enough to install something
	removed = false
	linXraySnap(t, env, "after cancel + purge")

	// 2. validation failures: nothing may be installed
	bad := []struct {
		name   string
		params map[string]any
	}{
		{"port 70000", map[string]any{"端口": 70000}},
		{"port 0", map[string]any{"端口": 0}},
		{"port text", map[string]any{"端口": "18443; id"}},
		{"uuid wrong", map[string]any{"端口": 18443, "UUID或密码": "not-a-uuid"}},
		{"uuid with quote", map[string]any{"端口": 18443, "UUID或密码": `11111111-2222-3333-4444-55555555555"`}},
		{"uuid with spaces+cmd", map[string]any{"端口": 18443, "UUID或密码": "11111111-2222-3333-4444-555555555555 touch " + linOps + "/INJ"}},
		{"ws path bad chars", map[string]any{"协议": "VMess+WebSocket", "端口": 18445, "WS路径": "/a b;c"}},
		{"ss password bad", map[string]any{"协议": "Shadowsocks", "端口": 18444, "UUID或密码": "pass word"}},
		{"sni bad", map[string]any{"端口": 18443, "伪装域名": "a b"}},
		{"protocol unknown", map[string]any{"协议": "Trojan", "端口": 18443}},
	}
	for _, c := range bad {
		out, r, ok, err := linTplRun(t, env, "xray", c.params, 3*time.Minute)
		short := out
		if len(short) > 160 {
			short = short[len(short)-160:]
		}
		t.Logf("bad %-22s err=%v result=%v ok=%v errmsg=%q tail=%q", c.name, err, ok, r.OK, r.Error, short)
		if ok && r.OK {
			t.Errorf("%s was accepted", c.name)
		}
	}
	if got := linSh(t, env, "test -e /usr/local/bin/xray && echo installed || echo none; test -e "+linOps+"/INJ && echo INJECTED || echo clean"); got != "none\nclean" {
		t.Errorf("after the failing runs: %q", got)
	}

	conf := func() string { return linSh(t, env, "cat /usr/local/etc/xray/config.json") }
	type cfg struct {
		Inbounds []struct {
			Port     int    `json:"port"`
			Protocol string `json:"protocol"`
			Settings struct {
				Clients []struct {
					ID string `json:"id"`
				} `json:"clients"`
				Method   string `json:"method"`
				Password string `json:"password"`
			} `json:"settings"`
			Stream struct {
				Reality struct {
					ServerNames []string `json:"serverNames"`
					PrivateKey  string   `json:"privateKey"`
					ShortIDs    []string `json:"shortIds"`
				} `json:"realitySettings"`
				WS struct {
					Path string `json:"path"`
				} `json:"wsSettings"`
			} `json:"streamSettings"`
		} `json:"inbounds"`
	}
	load := func() cfg {
		var c cfg
		if err := json.Unmarshal([]byte(conf()), &c); err != nil || len(c.Inbounds) != 1 {
			t.Fatalf("config.json: %v", err)
		}
		return c
	}

	// 3. VLESS+Reality
	st = time.Now()
	out, r, ok, err := linTplRun(t, env, "xray", map[string]any{"协议": "VLESS+Reality", "端口": 18443, "节点名称": "测试 node&x=1"}, 10*time.Minute)
	t.Logf("reality: err=%v ok=%v in %v", err, ok && r.OK, time.Since(st))
	if !ok || !r.OK {
		t.Fatalf("reality failed: %s", out)
	}
	link1 := linLink(r)
	t.Logf("reality link: %s", link1)
	t.Logf("reality summary %q blocks %d", r.Summary, len(r.Blocks))
	linXraySnap(t, env, "reality")
	t.Logf("unit user: %s", linSh(t, env, "systemctl cat xray | grep -E '^(User|Group|ExecStart)='"))
	c := load()
	in := c.Inbounds[0]
	u, err := url.Parse(link1)
	if err != nil || u.Scheme != "vless" || u.User.Username() != in.Settings.Clients[0].ID || u.Port() != "18443" || u.Hostname() != os.Getenv("LIN_HOST") {
		t.Errorf("link vs config: %v %v", u, err)
	} else {
		q := u.Query()
		pbk := linSh(t, env, `/usr/local/bin/xray x25519 -i `+in.Stream.Reality.PrivateKey+` | awk -F': *' '/[Pp]ublic|Password/{print $2; exit}'`)
		if q.Get("sni") != in.Stream.Reality.ServerNames[0] || q.Get("sid") != in.Stream.Reality.ShortIDs[0] || q.Get("pbk") != pbk || q.Get("security") != "reality" || q.Get("flow") != "xtls-rprx-vision" || u.Fragment != "测试 node&x=1" {
			t.Errorf("link query %v fragment %q vs config (pbk %s)", q, u.Fragment, pbk)
		}
	}
	// keep: same config, same link
	sum1 := linSh(t, env, "sha256sum /usr/local/etc/xray/config.json | cut -c1-16")
	out, r, ok, err = linTplRun(t, env, "xray", map[string]any{"协议": "VMess+WebSocket", "端口": 18444, "保留现有配置": true, "节点名称": "测试 node&x=1"}, 10*time.Minute)
	t.Logf("keep: err=%v ok=%v link same=%v; protocol/port requested differ on purpose", err, ok && r.OK, linLink(r) == link1)
	if !ok || !r.OK || linLink(r) != link1 || linSh(t, env, "sha256sum /usr/local/etc/xray/config.json | cut -c1-16") != sum1 {
		t.Errorf("keep did not keep: %s", out)
	}
	// without keep: a new config, the old one backed up
	_, r, ok, _ = linTplRun(t, env, "xray", map[string]any{"协议": "VLESS+Reality", "端口": 18443}, 10*time.Minute)
	t.Logf("regenerate: ok=%v link changed=%v backups: %s", ok && r.OK, linLink(r) != link1, linSh(t, env, "ls /usr/local/etc/xray/"))

	// 4. Shadowsocks with a given password
	_, r, ok, err = linTplRun(t, env, "xray", map[string]any{"协议": "Shadowsocks", "端口": 18444, "UUID或密码": "Qa-Pass_1.2+3/4=", "节点名称": "ss node"}, 10*time.Minute)
	t.Logf("ss: err=%v ok=%v link=%s", err, ok && r.OK, linLink(r))
	if !ok || !r.OK {
		t.Fatal("ss failed")
	}
	c = load()
	u, _ = url.Parse(linLink(r))
	raw, _ := base64.RawURLEncoding.DecodeString(u.User.Username())
	if string(raw) != c.Inbounds[0].Settings.Method+":"+c.Inbounds[0].Settings.Password || u.Port() != "18444" || c.Inbounds[0].Settings.Password != "Qa-Pass_1.2+3/4=" {
		t.Errorf("ss link %q vs config %+v", raw, c.Inbounds[0].Settings)
	}
	linXraySnap(t, env, "shadowsocks")

	// 5. VMess+WebSocket, fixed uuid and path
	_, r, ok, err = linTplRun(t, env, "xray", map[string]any{"协议": "VMess+WebSocket", "端口": 18445, "UUID或密码": "11111111-2222-3333-4444-555555555555", "WS路径": "qa-ws", "节点名称": "vm node"}, 10*time.Minute)
	t.Logf("vmess: err=%v ok=%v link=%s", err, ok && r.OK, linLink(r))
	if !ok || !r.OK {
		t.Fatal("vmess failed")
	}
	c = load()
	lk := linLink(r)
	raw, _ = base64.StdEncoding.DecodeString(strings.TrimPrefix(lk, "vmess://"))
	var vm map[string]string
	json.Unmarshal(raw, &vm)
	t.Logf("vmess payload: %s", raw)
	if vm["id"] != c.Inbounds[0].Settings.Clients[0].ID || vm["path"] != c.Inbounds[0].Stream.WS.Path || vm["port"] != "18445" || vm["add"] != os.Getenv("LIN_HOST") || vm["ps"] != "vm node" || c.Inbounds[0].Stream.WS.Path != "/qa-ws" {
		t.Errorf("vmess link vs config: %v %+v", vm, c.Inbounds[0].Stream)
	}
	linXraySnap(t, env, "vmess")
	// keep on vmess: same link
	_, r, ok, _ = linTplRun(t, env, "xray", map[string]any{"保留现有配置": true, "节点名称": "vm node"}, 10*time.Minute)
	t.Logf("vmess keep: ok=%v same link=%v", ok && r.OK, linLink(r) == lk)
	// effects: what the command declares vs what is on the host now
	t.Logf("declared effects: ports {{端口}}, files /usr/local/bin/xray + /usr/local/etc/xray/config.json, service xray")
	t.Logf("actual new paths:\n%s", linSh(t, env, `find / -xdev \( -path /proc -o -path /sys -o -path /run -o -path /tmp -o -path /var/lib/apt -o -path /var/lib/dpkg \) -prune -o -newer `+linOps+`/before.list -type f -print 2>/dev/null | grep -vE '^/(root/.cache|var/log/journal|var/cache|var/lib/systemd|var/lib/chrony|var/log/(wtmp|btmp|lastlog|auth|syslog|sysstat))' | head -40`))
	purge()
	after := linXraySnap(t, env, "after purge")
	_ = base
	_ = after
	t.Logf("443 listeners before: %q after: %q", before443, linSh(t, env, "ss -ltnp | grep ':443 ' | head -3"))
}
