package agent

// The install, configure and uninstall templates, run for real against a lshSandbox root: the rendered script is
// rewritten so that /etc, /usr/local/lib, /var/lib, /run and the cron and systemd directories point into a temporary
// directory, `id -u` says 0, and systemctl is a fake that records its calls. A real systemd cannot be started here:
// what is checked for that path is the files written and the commands issued, not that systemd accepts them.

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/cmdspec"
)

type lshSandbox struct {
	h    *lshHost
	root string
	log  string // systemctl calls
}

func lshNewSandbox(t *testing.T, h *lshHost, mode string) *lshSandbox {
	t.Helper()
	root := filepath.Join(h.dir, "root")
	for _, d := range []string{"etc", "usr/local/lib", "var/lib", "run"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	s := &lshSandbox{h: h, root: root, log: filepath.Join(h.fake, "systemctl.log")}
	h.withPing()
	switch mode {
	case "systemd":
		os.MkdirAll(filepath.Join(root, "run/systemd/system"), 0o755)
		os.MkdirAll(filepath.Join(root, "etc/systemd/system"), 0o755)
		h.fakeCmd("systemctl", "#!/bin/sh\necho \"$*\" >> \"$FAKE/systemctl.log\"\nexit 0\n")
	case "cron":
		os.MkdirAll(filepath.Join(root, "etc/cron.d"), 0o755)
		h.fakeCmd("cron", "#!/bin/sh\nexit 0\n")
	case "crontabs":
		os.MkdirAll(filepath.Join(root, "etc/crontabs"), 0o755)
		os.WriteFile(filepath.Join(root, "etc/crontabs/root"), []byte("# existing job\n0 * * * * /bin/true\n"), 0o644)
		h.fakeCmd("crond", "#!/bin/sh\nexit 0\n")
	case "none":
	}
	return s
}

func (s *lshSandbox) path(p string) string { return filepath.Join(s.root, p) }

// run renders the template's Linux script with the values, points it into the lshSandbox and runs it.
func (s *lshSandbox) run(id string, values map[string]any) (cmdspec.Result, string, error) {
	t := s.h.t
	t.Helper()
	tpl := lshAgentTemplate(t, id)
	script, err := tpl.Render(tpl.Scripts["linux"], values, false)
	if err != nil {
		t.Fatal(err)
	}
	rep := strings.NewReplacer(
		"/usr/local/lib/vpsmaster", s.path("usr/local/lib/vpsmaster"),
		"/etc/vpsmaster", s.path("etc/vpsmaster"),
		"/var/lib/vpsmaster", s.path("var/lib/vpsmaster"),
		"/run/vpsmaster", s.path("run/vpsmaster"),
		"/run/systemd/system", s.path("run/systemd/system"),
		"/etc/systemd/system", s.path("etc/systemd/system"),
		"/etc/cron.d", s.path("etc/cron.d"),
		"/etc/crontabs", s.path("etc/crontabs"),
		"$(id -u)", "$(echo 0)",
	)
	script = rep.Replace(script)
	c := exec.Command(s.h.sh, "-s")
	c.Stdin = strings.NewReader(script)
	c.Dir = s.h.dir
	c.Env = []string{"PATH=" + s.h.bin + ":" + filepath.Join(s.h.dir, "base"), "LC_ALL=C", "HOME=" + s.h.dir, "TMPDIR=" + s.h.dir,
		"VPSM_PROC=" + s.h.proc, "VPSM_NOPATH=1", "FAKE=" + s.h.fake}
	out, err := c.CombinedOutput()
	res, ok := cmdspec.Parse(out, "host", id)
	if !ok {
		t.Fatalf("%s: no result line (err %v):\n%s", id, err, out)
	}
	if res.OK != (err == nil) {
		t.Errorf("%s: result ok=%v but exit status %v", id, res.OK, err)
	}
	return res, string(out), err
}

func lshKv(r cmdspec.Result) map[string]string {
	m := map[string]string{}
	for _, b := range r.Blocks {
		for _, p := range b.Pairs {
			m[p.K] = p.V
		}
	}
	return m
}

func (s *lshSandbox) read(p string) string {
	b, _ := os.ReadFile(s.path(p))
	return string(b)
}

func (s *lshSandbox) meta() map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(s.read("var/lib/vpsmaster/meta"), "\n") {
		if i := strings.Index(l, "="); i > 0 && !strings.HasPrefix(l, "#") {
			m[l[:i]] = l[i+1:]
		}
	}
	return m
}

func (s *lshSandbox) agentStarts() int {
	return strings.Count(s.read("var/lib/vpsmaster/events.tsv"), "\tagent_start\t")
}

func TestInstallSystemdThenUpgradeThenUninstall(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		s := lshNewSandbox(t, h, "systemd")
		res, out, err := s.run("agent-install", map[string]any{"配置": "internet_targets=1.1.1.1 9.9.9.9 custom_targets= th_cpu=70 route_targets=1.1.1.1"})
		if err != nil || !res.OK {
			t.Fatalf("install failed: %v\n%s", err, out)
		}
		m := lshKv(res)
		if m["版本"] != "2" || m["调度方式"] != "systemd" || m["自检"] != "通过" || !strings.Contains(m["首次采样时间"], "UTC") || m["数据目录"] == "" || res.Summary == "" {
			t.Errorf("result: %+v %v", res, m)
		}
		// files: scripts executable, no placeholder left in the headers, syntax valid
		for _, f := range []string{"agent.sh", "agent-route.sh"} {
			p := s.path("usr/local/lib/vpsmaster/" + f)
			st, err := os.Stat(p)
			if err != nil || st.Mode().Perm() != 0o755 {
				t.Errorf("%s: %v %v", f, err, st)
			}
			body := s.read("usr/local/lib/vpsmaster/" + f)
			if strings.Contains(body, "@RUNBY") || !strings.Contains(body, "vpsmaster-agent") {
				t.Errorf("%s header not completed:\n%s", f, body[:min(len(body), 900)])
			}
			if o, err := exec.Command("sh", "-n", p).CombinedOutput(); err != nil {
				t.Errorf("%s: %s", f, o)
			}
		}
		if !strings.Contains(s.read("usr/local/lib/vpsmaster/agent.sh"), "systemd 定时器 vpsmaster-agent.timer（每分钟）") {
			t.Errorf("agent.sh does not name its scheduler")
		}
		conf := s.read("etc/vpsmaster/agent.conf")
		for _, want := range []string{"internet_targets=1.1.1.1 9.9.9.9", "custom_targets=", "th_cpu=70", "route_targets=1.1.1.1", "ServerMaster"} {
			if !strings.Contains(conf, want) {
				t.Errorf("agent.conf lacks %q:\n%s", want, conf)
			}
		}
		meta := s.meta()
		if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(meta["install_id"]) || meta["fmt"] != "2" || meta["version"] != "2" || meta["scheduler"] != "systemd" || meta["installed_at"] == "" {
			t.Errorf("meta %v", meta)
		}
		if res := lshKv(res); res["安装编号"] != meta["install_id"] {
			t.Errorf("result install id %q vs meta %q", res["安装编号"], meta["install_id"])
		}
		// units: hardening and the timers
		svc := s.read("etc/systemd/system/vpsmaster-agent.service")
		for _, want := range []string{"Type=oneshot", "NoNewPrivileges=yes", "ProtectSystem=strict", "ReadWritePaths=", "ProtectHome=yes", "PrivateTmp=yes", "Nice=19", "IOSchedulingClass=idle", "TimeoutStartSec=30", "ExecStart=", "agent.sh", "ServerMaster"} {
			if !strings.Contains(svc, want) {
				t.Errorf("service lacks %q:\n%s", want, svc)
			}
		}
		if rsvc := s.read("etc/systemd/system/vpsmaster-agent-route.service"); !strings.Contains(rsvc, "agent-route.sh") || !strings.Contains(rsvc, "TimeoutStartSec=300") {
			t.Errorf("route service:\n%s", rsvc)
		}
		for _, f := range []string{"vpsmaster-agent.timer", "vpsmaster-agent-route.timer"} {
			body := s.read("etc/systemd/system/" + f)
			if !strings.Contains(body, "[Timer]") || !strings.Contains(body, "OnUnitActiveSec=") || !strings.HasPrefix(body, "# ServerMaster") {
				t.Errorf("%s:\n%s", f, body)
			}
		}
		lg, _ := os.ReadFile(s.log)
		if !strings.Contains(string(lg), "daemon-reload") || !strings.Contains(string(lg), "enable --now vpsmaster-agent.timer vpsmaster-agent-route.timer") {
			t.Errorf("systemctl calls:\n%s", lg)
		}
		// systemd itself reads the generated units (when systemd-analyze is installed): no unknown keys, no parse errors
		if sa, err := exec.LookPath("systemd-analyze"); err == nil {
			args := []string{"verify"}
			for _, f := range []string{"vpsmaster-agent.service", "vpsmaster-agent.timer", "vpsmaster-agent-route.service", "vpsmaster-agent-route.timer"} {
				args = append(args, s.path("etc/systemd/system/"+f))
			}
			o, _ := exec.Command(sa, args...).CombinedOutput()
			for _, l := range strings.Split(string(o), "\n") {
				if strings.Contains(l, "Unknown") || strings.Contains(l, "Failed to parse") || strings.Contains(l, "Invalid") || strings.Contains(l, "not a valid") {
					t.Errorf("systemd-analyze verify: %s", l)
				}
			}
			t.Logf("systemd-analyze verify:\n%s", o)
		}
		// the self-test left real data behind, with headers
		if h2 := s.read("var/lib/vpsmaster/sys.tsv"); !strings.Contains(h2, "# ServerMaster") || !strings.Contains(h2, "systemd 定时器") {
			t.Errorf("sys.tsv:\n%s", h2)
		}
		if s.agentStarts() != 1 {
			t.Errorf("agent_start events: %d", s.agentStarts())
		}

		// upgrade: same install id, data kept, configuration kept (empty parameter), a new agent_start
		os.WriteFile(s.path("var/lib/vpsmaster/traffic.tsv"), []byte(s.read("var/lib/vpsmaster/traffic.tsv")+"1763000000\teth0\t5\t6\n"), 0o644)
		res2, out2, err := s.run("agent-install", nil)
		if err != nil || !res2.OK {
			t.Fatalf("upgrade: %v\n%s", err, out2)
		}
		if !strings.Contains(res2.Summary, "升级") || lshKv(res2)["方式"] != "升级（数据已保留）" {
			t.Errorf("upgrade result %+v", res2)
		}
		meta2 := s.meta()
		if meta2["install_id"] != meta["install_id"] || meta2["installed_at"] != meta["installed_at"] {
			t.Errorf("upgrade changed identity: %v -> %v", meta, meta2)
		}
		if s.read("etc/vpsmaster/agent.conf") != conf {
			t.Errorf("upgrade rewrote the configuration")
		}
		if !strings.Contains(s.read("var/lib/vpsmaster/traffic.tsv"), "1763000000\teth0\t5\t6") {
			t.Errorf("upgrade lost data")
		}
		if s.agentStarts() != 2 {
			t.Errorf("agent_start events after the upgrade: %d", s.agentStarts())
		}

		// configure: only the configuration changes; an empty parameter resets to defaults (no keys written)
		cres, cout, err := s.run("agent-configure", map[string]any{"配置": "# a note with words before the first key custom_targets=db.example.com 10.0.0.1 route_interval_min=60 evil=x th_mem=9;rm"})
		if err != nil || !cres.OK {
			t.Fatalf("configure: %v\n%s", err, cout)
		}
		conf2 := s.read("etc/vpsmaster/agent.conf")
		body2 := regexp.MustCompile(`(?m)^#.*\n`).ReplaceAllString(conf2, "")
		if !strings.Contains(conf2, "custom_targets=db.example.com 10.0.0.1") || !strings.Contains(conf2, "route_interval_min=60") || strings.Contains(body2, "evil") || strings.Contains(body2, "th_mem") || strings.Contains(body2, ";") {
			t.Errorf("configured file:\n%s", conf2)
		}
		if strings.Contains(body2, "note") || strings.Contains(body2, "words") {
			t.Errorf("a comment word became a value:\n%s", conf2)
		}
		if s.meta()["install_id"] != meta["install_id"] {
			t.Errorf("configure touched meta")
		}

		// uninstall, keeping the data
		ures, uout, err := s.run("agent-uninstall", map[string]any{"删除历史数据": false})
		if err != nil || !ures.OK {
			t.Fatalf("uninstall: %v\n%s", err, uout)
		}
		for _, p := range []string{"usr/local/lib/vpsmaster", "etc/systemd/system/vpsmaster-agent.service", "etc/systemd/system/vpsmaster-agent.timer", "etc/systemd/system/vpsmaster-agent-route.service", "etc/systemd/system/vpsmaster-agent-route.timer", "var/lib/vpsmaster/meta", "run/vpsmaster"} {
			if _, err := os.Stat(s.path(p)); err == nil {
				t.Errorf("%s still exists after the uninstall", p)
			}
		}
		for _, p := range []string{"var/lib/vpsmaster/traffic.tsv", "var/lib/vpsmaster/events.tsv", "etc/vpsmaster/agent.conf"} {
			if _, err := os.Stat(s.path(p)); err != nil {
				t.Errorf("%s was deleted although the data should stay: %v", p, err)
			}
		}
		lg, _ = os.ReadFile(s.log)
		if !strings.Contains(string(lg), "disable --now vpsmaster-agent.timer vpsmaster-agent-route.timer") {
			t.Errorf("timers not disabled:\n%s", lg)
		}
		// a reinstall gets a new identity but finds the old data
		res3, out3, err := s.run("agent-install", nil)
		if err != nil || !res3.OK {
			t.Fatalf("reinstall: %v\n%s", err, out3)
		}
		if s.meta()["install_id"] == meta["install_id"] {
			t.Errorf("reinstall kept the old install id")
		}
		if !strings.Contains(s.read("var/lib/vpsmaster/traffic.tsv"), "1763000000\teth0\t5\t6") {
			t.Errorf("reinstall lost the old data")
		}
		// uninstall, deleting everything
		dres, dout, err := s.run("agent-uninstall", map[string]any{"删除历史数据": true})
		if err != nil || !dres.OK {
			t.Fatalf("uninstall with delete: %v\n%s", err, dout)
		}
		for _, p := range []string{"var/lib/vpsmaster", "etc/vpsmaster", "usr/local/lib/vpsmaster"} {
			if _, err := os.Stat(s.path(p)); err == nil {
				t.Errorf("%s still exists after uninstall + delete", p)
			}
		}
		if lshKv(dres)["历史数据和配置"] != "已删除" {
			t.Errorf("result %v", lshKv(dres))
		}
	})
}

func TestInstallWithCron(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		s := lshNewSandbox(t, h, "cron")
		res, out, err := s.run("agent-install", nil)
		if err != nil || !res.OK {
			t.Fatalf("%v\n%s", err, out)
		}
		if !strings.HasPrefix(lshKv(res)["调度方式"], "cron") || s.meta()["scheduler"] != "cron" {
			t.Errorf("%v %v", lshKv(res), s.meta())
		}
		cr := s.read("etc/cron.d/vpsmaster-agent")
		for _, want := range []string{"# ServerMaster", "* * * * * root ", "agent.sh >/dev/null 2>&1", "*/10 * * * * root ", "agent-route.sh"} {
			if !strings.Contains(cr, want) {
				t.Errorf("cron file lacks %q:\n%s", want, cr)
			}
		}
		if !strings.Contains(s.read("usr/local/lib/vpsmaster/agent.sh"), "cron：") {
			t.Errorf("agent.sh header does not name cron")
		}
		if !strings.Contains(s.read("var/lib/vpsmaster/events.tsv"), "cron") {
			t.Errorf("events header does not name cron")
		}
		// default configuration on a fresh install
		conf := s.read("etc/vpsmaster/agent.conf")
		for _, want := range []string{"internet_targets=1.1.1.1 8.8.8.8 223.5.5.5", "route_targets=1.1.1.1 223.5.5.5", "net_interval_s=60", "sys_interval_s=300", "route_interval_min=720", "th_cpu=85", "th_minutes=5"} {
			if !strings.Contains(conf, want) {
				t.Errorf("default configuration lacks %q:\n%s", want, conf)
			}
		}
		// uninstall removes the cron file
		if _, _, err := s.run("agent-uninstall", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(s.path("etc/cron.d/vpsmaster-agent")); err == nil {
			t.Errorf("cron file left")
		}
	})
}

func TestInstallWithRootCrontab(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		s := lshNewSandbox(t, h, "crontabs")
		for i := 0; i < 2; i++ { // twice: the block is replaced, not duplicated
			if res, out, err := s.run("agent-install", nil); err != nil || !res.OK {
				t.Fatalf("%v\n%s", err, out)
			}
		}
		tab := s.read("etc/crontabs/root")
		if strings.Count(tab, "# BEGIN ServerMaster agent") != 1 || strings.Count(tab, "agent.sh >/dev/null") != 1 || !strings.Contains(tab, "0 * * * * /bin/true") || !strings.Contains(tab, "*/10 * * * * /usr/local/lib/vpsmaster/agent-route.sh") && !strings.Contains(tab, "agent-route.sh") {
			t.Errorf("crontab:\n%s", tab)
		}
		if _, _, err := s.run("agent-uninstall", nil); err != nil {
			t.Fatal(err)
		}
		tab = s.read("etc/crontabs/root")
		if strings.Contains(tab, "ServerMaster") || !strings.Contains(tab, "0 * * * * /bin/true") {
			t.Errorf("crontab after the uninstall:\n%s", tab)
		}
	})
}

func TestInstallRefusesWithoutScheduler(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		s := lshNewSandbox(t, h, "none")
		res, out, err := s.run("agent-install", nil)
		if err == nil || res.OK || !strings.Contains(res.Error, "不支持") {
			t.Fatalf("expected a refusal, got %+v (err %v)\n%s", res, err, out)
		}
		if _, err := os.Stat(s.path("usr/local/lib/vpsmaster/agent.sh")); err == nil {
			t.Errorf("files were written although the lshHost is not supported")
		}
		// configure before install
		cres, _, err := s.run("agent-configure", nil)
		if err == nil || cres.OK || !strings.Contains(cres.Error, "还没有安装") {
			t.Errorf("configure before install: %+v", cres)
		}
	})
}
