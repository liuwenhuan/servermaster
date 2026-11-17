package agent

// Tests of the Windows host agent scripts (shared/scripts/windows/agent*.ps1). They run the pure-logic parts with
// PowerShell 7 (`pwsh`, found through $VPSM_PWSH or PATH; the tests skip without it) against fake system readings
// (the VPSM_FAKE test hook of the scripts). What cannot be tested here — scheduled-task registration, the real
// Get-NetAdapterStatistics / CIM / tracert / Ping, OpenSSH — needs a real Windows host (see the report of the squad).

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

const (
	winDir  = "../../../shared/scripts/windows"
	winData = "../../../shared/testdata/agent-win"
	wH0     = int64(1699999200) // an hour start (multiple of 3600)
	wT0     = wH0 + 600
)

func winPwsh(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("VPSM_PWSH"); p != "" {
		return p
	}
	p, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh not found (set VPSM_PWSH): Windows script tests skipped")
	}
	return p
}

func winFile(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join(winDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func winText(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(winFile(t, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func winFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(winData, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// winSim is one fake host: data/run/fake directories and the environment the scripts read.
type winSim struct {
	t                          *testing.T
	pw                         string
	dir, data, run, fake, conf string
	extra                      []string
}

func newWinSim(t *testing.T) *winSim {
	t.Helper()
	pw := winPwsh(t)
	d := t.TempDir()
	s := &winSim{t: t, pw: pw, dir: d, data: filepath.Join(d, "data"), run: filepath.Join(d, "run"), fake: filepath.Join(d, "fake"), conf: filepath.Join(d, "agent.conf")}
	for _, p := range []string{s.data, s.run, s.fake, filepath.Join(s.fake, "tracert")} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.setNet(1000, 500)
	s.setBoot(wH0 - 100000)
	s.setCPU(0, 0)
	s.setMisc(4, 40, 50, 1)
	return s
}

func (s *winSim) env(now int64) []string {
	e := append(os.Environ(), "DOTNET_SYSTEM_GLOBALIZATION_INVARIANT=1", "ProgramData="+s.dir, "VPSM_DATA="+s.data, "VPSM_RUN="+s.run,
		"VPSM_CONF="+s.conf, "VPSM_FAKE="+s.fake, "VPSM_NOW="+strconv.FormatInt(now, 10))
	return append(e, s.extra...)
}

func (s *winSim) write(dir, name, content string) {
	s.t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		s.t.Fatal(err)
	}
}
func (s *winSim) setNet(rx, tx int64) {
	s.write(s.fake, "net.tsv", fmt.Sprintf("Ethernet\t%d\t%d\n", rx, tx))
}
func (s *winSim) setBoot(b int64) { s.write(s.fake, "boot.txt", fmt.Sprintf("%d\n", b)) }
func (s *winSim) setCPU(idle, total int64) {
	s.write(s.fake, "cpu.tsv", fmt.Sprintf("0\t%d\t%d\n1\t%d\t%d\n", idle, total, idle, total))
}
func (s *winSim) setMisc(ncpu, mem, disk, queue int) {
	s.write(s.fake, "misc.txt", fmt.Sprintf("ncpu=%d\nmem=%d\ndisk=%d\nqueue=%d\n", ncpu, mem, disk, queue))
}
func (s *winSim) setProbe(m map[string]string) {
	var b strings.Builder
	for k, v := range m {
		b.WriteString(k + "=" + v + "\n")
	}
	s.write(s.fake, "probe.txt", b.String())
}
func (s *winSim) setConf(lines ...string) {
	s.write(s.dir, "agent.conf", strings.Join(lines, "\n")+"\n")
}

func (s *winSim) exec(script string, now int64, prefix string) string {
	s.t.Helper()
	path := winFile(s.t, script)
	if prefix != "" {
		b, _ := os.ReadFile(path)
		path = filepath.Join(s.dir, "prefixed-"+script)
		if err := os.WriteFile(path, append([]byte(prefix), b...), 0o644); err != nil {
			s.t.Fatal(err)
		}
	}
	cmd := exec.Command(s.pw, "-NoProfile", "-NonInteractive", "-File", path)
	cmd.Env = s.env(now)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("%s at %d failed: %v\n%s\nerror.log: %s", script, now, err, out, s.read(s.run, "error.log"))
	}
	return string(out)
}
func (s *winSim) agent(now int64) string {
	s.t.Helper()
	out := s.exec("agent.ps1", now, "")
	if e := s.read(s.run, "error.log"); e != "" {
		s.t.Fatalf("agent at %d wrote error.log: %s", now, e)
	}
	return out
}
func (s *winSim) route(now int64) {
	s.t.Helper()
	s.exec("agent-route.ps1", now, "")
	s.noErr("route-error.log")
}
func (s *winSim) noErr(n string) {
	if e := s.read(s.run, n); e != "" {
		s.t.Fatalf("%s: %s", n, e)
	}
}
func (s *winSim) read(dir, name string) string {
	b, _ := os.ReadFile(filepath.Join(dir, name))
	return string(b)
}

type winEv struct {
	TS                    int64
	Type, Obj, Level, Msg string
	Detail                map[string]any
}

func (s *winSim) events() []winEv {
	s.t.Helper()
	var out []winEv
	for _, l := range strings.Split(s.read(s.data, "events.tsv"), "\n") {
		if l == "" || l[0] == '#' {
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) != 6 {
			s.t.Fatalf("event line has %d fields: %q", len(f), l)
		}
		ts, _ := strconv.ParseInt(f[0], 10, 64)
		var d map[string]any
		if err := json.Unmarshal([]byte(f[5]), &d); err != nil {
			s.t.Fatalf("event detail is not JSON: %q: %v", f[5], err)
		}
		out = append(out, winEv{ts, f[1], f[2], f[3], f[4], d})
	}
	return out
}
func (s *winSim) eventsOf(typ string) []winEv {
	var out []winEv
	for _, e := range s.events() {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}
func winTsvRows(content string) [][]string {
	var out [][]string
	for _, l := range strings.Split(content, "\n") {
		if l != "" && l[0] != '#' {
			out = append(out, strings.Split(l, "\t"))
		}
	}
	return out
}

// callFns runs `expr` in pwsh after defining the named functions taken (by AST) from a script, so the pure functions of a
// script can be tested without running its main body.
func (s *winSim) callFns(script string, fns []string, prelude, expr string) string {
	s.t.Helper()
	ps := fmt.Sprintf(`$ErrorActionPreference='Stop'
$ast=[Management.Automation.Language.Parser]::ParseFile('%s',[ref]$null,[ref]$null)
$defs=$ast.FindAll({param($a) $a -is [Management.Automation.Language.FunctionDefinitionAst]},$true)
foreach($n in '%s'.Split(',')){ $f=$defs | Where-Object { $_.Name -eq $n } | Select-Object -First 1; if(-not $f){ throw "no function $n" }; . ([scriptblock]::Create($f.Extent.Text)) }
%s
%s
`, winFile(s.t, script), strings.Join(fns, ","), prelude, expr)
	p := filepath.Join(s.dir, "call.ps1")
	if err := os.WriteFile(p, []byte(ps), 0o644); err != nil {
		s.t.Fatal(err)
	}
	cmd := exec.Command(s.pw, "-NoProfile", "-NonInteractive", "-File", p)
	cmd.Env = s.env(wT0)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("callFns(%s %v): %v\n%s", script, fns, err, out)
	}
	return strings.TrimSpace(string(out))
}

// ---------------------------------------------------------------------------------------------------------------------
// static checks (do not need pwsh for the text checks; the parse check does)

var winScripts = []string{"agent.ps1", "agent-route.ps1", "agent-read.ps1", "agent-install.ps1", "agent-configure.ps1", "agent-uninstall.ps1", "sysinfo.ps1"}

func TestWinScriptsStatic(t *testing.T) {
	// PowerShell 5.1 has none of these; they are PowerShell 7 only (or removed). Heuristic but cheap.
	bad := regexp.MustCompile(`\?\?|\?\.|\s-Parallel\b|-AsHashtable|Join-String|Test-Json|\$IsWindows|\$IsLinux|\$IsMacOS|-SkipLast|Sort-Object[^|\n]*-Stable|\bGet-Error\b|\$PSStyle|ForEach-Object[^|\n]*-ThrottleLimit|\.new\(|Invoke-Expression|\biex\b`)
	for _, f := range winScripts {
		txt := winText(t, f)
		if strings.Contains(txt, "\r") {
			t.Errorf("%s has CR characters (scripts must be LF)", f)
		}
		if strings.HasPrefix(txt, "\ufeff") {
			t.Errorf("%s starts with a BOM (the installer adds it on the host)", f)
		}
		if f != "sysinfo.ps1" {
			code := regexp.MustCompile(`(?m)^\s*#.*$`).ReplaceAllString(txt, "")
			if m := bad.FindString(code); m != "" {
				t.Errorf("%s uses %q, which Windows PowerShell 5.1 does not have", f, m)
			}
		}
		if strings.Contains(txt, "VPSM_EOF") {
			t.Errorf("%s contains VPSM_EOF", f)
		}
		n := strings.Count(txt, "{{")
		want := 0
		if f == "agent-install.ps1" {
			want = 2 // the two {{@gzb64 …}} directives
		}
		if n != want {
			t.Errorf("%s has %d '{{' (want %d)", f, n, want)
		}
	}
	// bilingual self-describing headers
	for _, f := range []string{"agent.ps1", "agent-route.ps1", "agent-install.ps1"} {
		head := strings.Join(strings.Split(winText(t, f), "\n")[:16], "\n")
		for _, w := range []string{"Why", "VPSMaster Agent", "为什么"} {
			if f == "agent-install.ps1" && (w == "为什么" || w == "Why") {
				continue
			}
			if !strings.Contains(head, w) {
				t.Errorf("%s: header lacks %q", f, w)
			}
		}
	}
	inst := winText(t, "agent-install.ps1")
	for _, w := range []string{"ServerMaster 主机监控服务：", "ServerMaster host agent:", "需要管理员账户登录", "IsInRole", "S-1-5-18", "S-1-5-32-545"} {
		if !strings.Contains(inst, w) {
			t.Errorf("installer lacks %q", w)
		}
	}
}

func TestWinScriptsParse(t *testing.T) {
	pw := winPwsh(t)
	for _, f := range winScripts {
		ps := fmt.Sprintf(`$e=$null;$tk=$null;$ast=[Management.Automation.Language.Parser]::ParseFile('%s',[ref]$tk,[ref]$e)
$e | ForEach-Object { "parse error line $($_.Extent.StartLineNumber): $($_.Message)" }
$bad = $tk | Where-Object { $_.Kind -in 'AndAnd','OrOr','QuestionQuestion','QuestionQuestionEquals','QuestionDot','QuestionLBracket','Question' }
$bad | ForEach-Object { "PS7-only token $($_.Kind) at line $($_.Extent.StartLineNumber)" }
$ast.FindAll({param($a) $a.GetType().Name -match 'Ternary|PipelineChain|NullConditional'},$true) | ForEach-Object { "PS7-only syntax $($_.GetType().Name) at line $($_.Extent.StartLineNumber)" }
'done'`, winFile(t, f))
		out, err := exec.Command(pw, "-NoProfile", "-NonInteractive", "-Command", ps).CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "done" {
			t.Errorf("%s: %v\n%s", f, err, out)
		}
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// agent.conf parsing

func TestWinConfParsing(t *testing.T) {
	for _, script := range []string{"agent.ps1", "agent-route.ps1"} {
		t.Run(script, func(t *testing.T) {
			s := newWinSim(t)
			pre := `$u8=New-Object Text.UTF8Encoding $false; $fConf=$env:VPSM_CONF`
			run := func() map[string]any {
				out := s.callFns(script, []string{"RdF", "Lines", "Conf"}, pre, `Conf | ConvertTo-Json -Compress`)
				var m map[string]any
				if err := json.Unmarshal([]byte(out), &m); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
				return m
			}
			// no file: defaults
			m := run()
			if script == "agent.ps1" {
				if m["internet_targets"] != "1.1.1.1 8.8.8.8 223.5.5.5" || m["net_interval_s"] != 120.0 || m["sys_interval_s"] != 300.0 || m["th_load"] != 2.0 || m["th_minutes"] != 5.0 {
					t.Fatalf("defaults: %v", m)
				}
			} else if m["route_targets"] != "1.1.1.1 223.5.5.5" || m["route_interval_min"] != 720.0 {
				t.Fatalf("defaults: %v", m)
			}
			// everything in the cases file must be ignored
			s.write(s.dir, "agent.conf", winFixture(t, "agent-conf-cases.txt"))
			if m2 := run(); fmt.Sprint(m2) != fmt.Sprint(m) {
				t.Fatalf("a bad line changed the config:\n%v\n%v", m, m2)
			}
			// valid values (CRLF, spaces around, comments) are taken
			s.write(s.dir, "agent.conf", "# comment\r\ninternet_targets=9.9.9.9 dns.example.com\r\n  custom_targets=ok.example.com -bad good.net 1.2.3.4  \r\nroute_targets=a.example b.example c.example d.example e.example f.example\r\nnet_interval_s=300\r\nsys_interval_s=60\r\nroute_interval_min=10\r\nth_cpu=70\r\nth_mem=80\r\nth_disk=95\r\nth_load=1.5\r\nth_minutes=3\r\n")
			m = run()
			if script == "agent.ps1" {
				want := map[string]any{"internet_targets": "9.9.9.9 dns.example.com", "custom_targets": "ok.example.com good.net 1.2.3.4", "net_interval_s": 300.0, "sys_interval_s": 60.0, "th_cpu": 70.0, "th_mem": 80.0, "th_disk": 95.0, "th_load": 1.5, "th_minutes": 3.0}
				for k, v := range want {
					if m[k] != v {
						t.Errorf("%s = %v, want %v", k, m[k], v)
					}
				}
			} else if m["route_targets"] != "a.example b.example c.example d.example e.example" || m["route_interval_min"] != 10.0 {
				t.Errorf("route conf: %v", m)
			}
			// an empty list switches the check off
			s.write(s.dir, "agent.conf", "internet_targets=\nroute_targets=\n")
			m = run()
			if script == "agent.ps1" && m["internet_targets"] != "" || script == "agent-route.ps1" && m["route_targets"] != "" {
				t.Errorf("empty list: %v", m)
			}
		})
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// agent.ps1

func TestWinAgentFirstRun(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.write(s.run, "agent_start", "1")
	s.setProbe(map[string]string{"1.1.1.1": "ok", "8.8.8.8": "ok", "223.5.5.5": "ok"})
	s.agent(wT0)
	for _, f := range []string{"traffic.tsv", "sys.tsv", "sys-hour.tsv", "events.tsv"} {
		b, err := os.ReadFile(filepath.Join(s.data, f))
		if err != nil {
			t.Fatal(err)
		}
		txt := string(b)
		if !strings.HasPrefix(txt, "# ServerMaster 主机监控服务 · "+f+" · 格式版本 2\n# ServerMaster host agent · "+f+" · format v2\n") {
			t.Errorf("%s header: %q", f, txt[:min(len(txt), 120)])
		}
		for _, w := range []string{"为什么记录", "Why:", "VPSMaster Agent", "VPSMaster Agent Route", "Columns", "net_interval_s"} {
			if !strings.Contains(txt, w) {
				t.Errorf("%s header lacks %q", f, w)
			}
		}
		if strings.Contains(txt, "\r") || bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}) {
			t.Errorf("%s must be LF without BOM", f)
		}
	}
	sys := winTsvRows(s.read(s.data, "sys.tsv"))
	if len(sys) != 1 || sys[0][0] != strconv.FormatInt(wT0, 10) || sys[0][1] != "0.0" || sys[0][2] != "1.0" || sys[0][3] != "40.0" || sys[0][4] != "50.0" {
		t.Errorf("sys.tsv: %v", sys)
	}
	if e := s.events(); len(e) != 1 || e[0].Type != "agent_start" || e[0].Obj != "-" || e[0].Level != "info" || e[0].Detail["version"] != 2.0 || e[0].Detail["scheduler"] != "task" {
		t.Errorf("events: %+v", e)
	}
	if _, err := os.Stat(filepath.Join(s.run, "agent_start")); err == nil {
		t.Error("agent_start flag file was not removed")
	}
	// the first wake only takes the baseline: no traffic yet
	if cur := winTsvRows(s.read(s.run, "traffic.cur")); len(cur) != 1 || cur[0][1] != "0" || cur[0][2] != "0" {
		t.Errorf("traffic.cur: %v", cur)
	}
	if !strings.Contains(s.read(s.run, "state"), "last_wake="+strconv.FormatInt(wT0, 10)) {
		t.Error("state lacks last_wake")
	}
}

func TestWinAgentTraffic(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=", "sys_interval_s=3600")
	boot := wH0 - 100000
	s.setNet(1000, 500)
	s.agent(wT0)
	s.setNet(3000, 800)
	s.agent(wT0 + 120)
	cur := func() []string {
		r := winTsvRows(s.read(s.run, "traffic.cur"))
		if len(r) != 1 {
			t.Fatalf("traffic.cur: %v", r)
		}
		return r[0]
	}
	if c := cur(); c[0] != "Ethernet" || c[1] != "2000" || c[2] != "300" {
		t.Fatalf("after +2000/+300: %v", c)
	}
	// the counter went down (adapter reset): the new value counts as the increment
	s.setNet(100, 50)
	s.agent(wT0 + 240)
	if c := cur(); c[1] != "2100" || c[2] != "350" {
		t.Fatalf("after reset: %v", c)
	}
	// the hour rolls over: the finished hour is appended, the new one starts
	s.setNet(600, 90)
	s.agent(wH0 + 3600 + 30)
	tr := winTsvRows(s.read(s.data, "traffic.tsv"))
	if len(tr) != 1 || tr[0][0] != strconv.FormatInt(wH0, 10) || tr[0][1] != "Ethernet" || tr[0][2] != "2100" || tr[0][3] != "350" {
		t.Fatalf("traffic.tsv: %v", tr)
	}
	if c := cur(); c[1] != "500" || c[2] != "40" {
		t.Fatalf("new hour: %v", c)
	}
	if !strings.Contains(s.read(s.run, "state"), "cur_h="+strconv.FormatInt(wH0+3600, 10)) {
		t.Error("cur_h not moved to the new hour")
	}
	// a reboot: the boot event is stamped with the boot time; counters restart, so the value counts in full
	newBoot := wH0 + 3600 + 100
	s.setBoot(newBoot)
	s.setNet(40, 10)
	s.agent(wH0 + 3600 + 150)
	if c := cur(); c[1] != "540" || c[2] != "50" {
		t.Fatalf("after reboot: %v", c)
	}
	b := s.eventsOf("boot")
	if len(b) != 1 || b[0].TS != newBoot || b[0].Level != "info" || b[0].Obj != "-" {
		t.Fatalf("boot events: %+v", b)
	}
	if b[0].Detail["prev_uptime_s"] != float64(wH0+3600+30-boot) || b[0].Detail["gap_s"] != 120.0 || b[0].Detail["unclean"] != false {
		t.Errorf("boot detail: %v", b[0].Detail)
	}
	// a second adapter that shows up later only sets its baseline
	s.write(s.fake, "net.tsv", "Ethernet\t100\t60\nWi-Fi\t900000\t800000\n")
	s.agent(wH0 + 3600 + 270)
	r := winTsvRows(s.read(s.run, "traffic.cur"))
	if len(r) != 2 || r[1][0] != "Wi-Fi" || r[1][1] != "0" {
		t.Errorf("new adapter: %v", r)
	}
	// jitter of the boot time (a few seconds) is not a reboot
	s.setBoot(newBoot + 3)
	s.agent(wH0 + 3600 + 390)
	if len(s.eventsOf("boot")) != 1 {
		t.Error("boot-time jitter produced a boot event")
	}
}

func TestWinAgentClockBack(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=", "sys_interval_s=60", "net_interval_s=60")
	s.agent(wT0)
	s.setNet(5000, 5000)
	s.agent(wT0 + 60)
	before := s.read(s.data, "sys.tsv")
	s.setNet(9000, 9000)
	s.agent(wT0 - 3000) // NTP stepped the clock back: this wake is dropped, nothing negative is written
	if s.read(s.data, "sys.tsv") != before {
		t.Error("a wake with the clock stepped back wrote a sample")
	}
	if r := winTsvRows(s.read(s.run, "traffic.cur")); r[0][1] != "4000" {
		t.Errorf("traffic changed on a dropped wake: %v", r)
	}
	s.agent(wT0 - 2940) // time runs forward again from the new clock
	if n := len(winTsvRows(s.read(s.data, "sys.tsv"))); n != 3 {
		t.Errorf("sys rows = %d, want 3", n)
	}
}

func TestWinAgentThrottle(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=1.1.1.1", "net_interval_s=120", "sys_interval_s=300")
	s.setProbe(map[string]string{"1.1.1.1": "ok"})
	for i := int64(0); i <= 5; i++ { // wakes every 120 s, sample every 300 s on a grid: 0, 240 (grid 300), 600
		s.agent(wT0 + i*120)
	}
	var ts []string
	for _, r := range winTsvRows(s.read(s.data, "sys.tsv")) {
		ts = append(ts, r[0])
	}
	want := []string{strconv.FormatInt(wT0, 10), strconv.FormatInt(wT0+240, 10), strconv.FormatInt(wT0+600, 10)}
	if strings.Join(ts, ",") != strings.Join(want, ",") {
		t.Errorf("sys samples at %v, want %v", ts, want)
	}
	// traffic accumulates on every wake, the sample interval does not matter
}

func TestWinAgentNetOutage(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=1.1.1.1 8.8.8.8", "custom_targets=db.example.com", "net_interval_s=120", "sys_interval_s=3600")
	down := map[string]string{"1.1.1.1": "timeout", "8.8.8.8": "unreachable", "db.example.com": "dns_fail"}
	s.setProbe(down)
	s.agent(wT0) // first failure: nothing yet
	if e := s.events(); len(e) != 0 {
		t.Fatalf("an outage was confirmed after one failure: %+v", e)
	}
	s.agent(wT0 + 120) // second failure: confirmed, stamped back to the first failure
	nd := s.eventsOf("net_down")
	if len(nd) != 1 || nd[0].TS != wT0 || nd[0].Obj != "internet" || nd[0].Level != "critical" || nd[0].Detail["started"] != float64(wT0) || nd[0].Detail["tool"] != "ping" {
		t.Fatalf("net_down: %+v", nd)
	}
	tg, _ := nd[0].Detail["targets"].(map[string]any)
	if tg["1.1.1.1"] != "timeout" || tg["8.8.8.8"] != "unreachable" || len(tg) != 2 {
		t.Errorf("net_down targets: %v", tg)
	}
	td := s.eventsOf("target_down")
	if len(td) != 1 || td[0].Obj != "db.example.com" || td[0].Level != "warn" || td[0].TS != wT0 {
		t.Fatalf("target_down: %+v", td)
	}
	if tg, _ := td[0].Detail["targets"].(map[string]any); tg["db.example.com"] != "dns_fail" || len(tg) != 1 {
		t.Errorf("target_down targets: %v", tg)
	}
	s.agent(wT0 + 240) // still down: no new events
	if len(s.events()) != 2 {
		t.Fatalf("events while still down: %+v", s.events())
	}
	// one internet target back is enough to end the internet outage; the custom target stays down
	s.setProbe(map[string]string{"1.1.1.1": "timeout", "8.8.8.8": "ok", "db.example.com": "dns_fail"})
	s.agent(wT0 + 360)
	nu := s.eventsOf("net_up")
	if len(nu) != 1 || nu[0].TS != wT0+360 || nu[0].Level != "info" || nu[0].Detail["started"] != float64(wT0) || nu[0].Detail["duration_s"] != 360.0 {
		t.Fatalf("net_up: %+v", nu)
	}
	if len(s.eventsOf("target_up")) != 0 {
		t.Fatal("target_up too early")
	}
	s.setProbe(map[string]string{"1.1.1.1": "ok", "8.8.8.8": "ok", "db.example.com": "ok"})
	s.agent(wT0 + 480)
	tu := s.eventsOf("target_up")
	if len(tu) != 1 || tu[0].Obj != "db.example.com" || tu[0].Detail["duration_s"] != 480.0 {
		t.Fatalf("target_up: %+v", tu)
	}
	if len(s.events()) != 4 {
		t.Errorf("events: %+v", s.events())
	}
}

func TestWinAgentNetNoFalseAlarm(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=1.1.1.1 8.8.8.8 223.5.5.5", "custom_targets=a.example", "net_interval_s=120", "sys_interval_s=3600")
	// one internet target up = the internet is up; a single failed check of a custom target is not an outage
	s.setProbe(map[string]string{"1.1.1.1": "timeout", "8.8.8.8": "timeout", "223.5.5.5": "ok", "a.example": "timeout"})
	s.agent(wT0)
	s.agent(wT0 + 120 - 0)
	s.setProbe(map[string]string{"1.1.1.1": "timeout", "8.8.8.8": "timeout", "223.5.5.5": "ok", "a.example": "ok"})
	s.agent(wT0 + 240)
	s.setProbe(map[string]string{"1.1.1.1": "timeout", "8.8.8.8": "timeout", "223.5.5.5": "timeout", "a.example": "ok"})
	s.agent(wT0 + 360) // one failure of all internet targets
	s.setProbe(map[string]string{"1.1.1.1": "ok", "8.8.8.8": "ok", "223.5.5.5": "ok", "a.example": "ok"})
	s.agent(wT0 + 480)
	for _, e := range s.events() {
		if e.Type == "net_down" || e.Type == "net_up" {
			t.Errorf("false internet alarm: %+v", e)
		}
	}
	// a.example failed twice in a row at wT0, wT0+120 -> that one IS an outage of the target (and only that)
	if td := s.eventsOf("target_down"); len(td) != 1 || td[0].TS != wT0 {
		t.Errorf("target_down: %+v", td)
	}
	if tu := s.eventsOf("target_up"); len(tu) != 1 || tu[0].Detail["duration_s"] != 240.0 {
		t.Errorf("target_up: %+v", tu)
	}
}

func TestWinAgentThresholds(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=", "net_interval_s=60", "sys_interval_s=60", "th_cpu=85", "th_load=2", "th_minutes=2")
	idle, total := int64(0), int64(0)
	step := func(now, dIdle, dTotal int64, queue int) {
		idle += dIdle
		total += dTotal
		s.setCPU(idle, total)
		s.setMisc(4, 40, 50, queue)
		s.agent(now)
	}
	step(wT0, 0, 0, 1)         // baseline for the CPU counters
	step(wT0+60, 50, 1000, 9)  // 95 % busy, load 9/4 = 2.25 per core
	step(wT0+120, 50, 1000, 9) // 60 s over so far
	if len(s.events()) != 0 {
		t.Fatalf("an alert before th_minutes: %+v", s.events())
	}
	step(wT0+180, 50, 1000, 9) // 120 s: threshold_start, stamped at the first sample over the threshold
	st := s.eventsOf("threshold_start")
	if len(st) != 2 {
		t.Fatalf("threshold_start: %+v", s.events())
	}
	for _, e := range st {
		if e.TS != wT0+60 || e.Level != "warn" {
			t.Errorf("start event: %+v", e)
		}
		switch e.Obj {
		case "cpu":
			if e.Detail["value"] != 95.0 || e.Detail["threshold"] != 85.0 {
				t.Errorf("cpu start detail: %v", e.Detail)
			}
		case "load":
			if e.Detail["value"] != 2.3 && e.Detail["value"] != 2.2 || e.Detail["threshold"] != 2.0 { // 2.25 rounded to one decimal by the host
				t.Errorf("load start detail: %v", e.Detail)
			}
		default:
			t.Errorf("unexpected object %q", e.Obj)
		}
	}
	step(wT0+240, 50, 1000, 9) // still above: no new event
	if len(s.events()) != 2 {
		t.Fatalf("events while still above: %+v", s.events())
	}
	step(wT0+300, 900, 1000, 1) // back to 10 %
	en := s.eventsOf("threshold_end")
	if len(en) != 2 {
		t.Fatalf("threshold_end: %+v", s.events())
	}
	for _, e := range en {
		if e.TS != wT0+300 || e.Level != "info" || e.Detail["duration_s"] != 240.0 {
			t.Errorf("end event: %+v", e)
		}
		if e.Obj == "cpu" && (e.Detail["peak"] != 95.0 || e.Detail["threshold"] != 85.0) {
			t.Errorf("cpu end detail: %v", e.Detail)
		}
	}
	// a short spike never alerts
	step(wT0+360, 50, 1000, 1)
	step(wT0+420, 900, 1000, 1)
	step(wT0+480, 900, 1000, 1)
	if len(s.events()) != 4 {
		t.Errorf("a short spike produced events: %+v", s.events())
	}
}

func TestWinAgentHourRollup(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=", "net_interval_s=60", "sys_interval_s=60")
	s.setMisc(4, 20, 50, 0)
	s.agent(wT0) // cpu 0 (baseline)
	s.setCPU(500, 1000)
	s.setMisc(4, 60, 70, 0)
	s.agent(wT0 + 60) // cpu 50
	s.setCPU(1500, 2000)
	s.agent(wH0 + 3600 + 60) // next hour: the first hour is rolled up
	hr := winTsvRows(s.read(s.data, "sys-hour.tsv"))
	if len(hr) != 1 || strings.Join(hr[0], ",") != fmt.Sprintf("%d,25.0,50.0,40.0,70.0", wH0) {
		t.Errorf("sys-hour.tsv: %v", hr)
	}
}

func TestWinAgentPrune(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=", "sys_interval_s=3600")
	s.agent(wT0) // creates the files and does the first cleanup
	day := int64(86400)
	appendTo := func(f, line string) {
		fh, err := os.OpenFile(filepath.Join(s.data, f), os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		fh.WriteString(line + "\n")
		fh.Close()
	}
	old400, old14 := wT0-401*day, wT0-15*day
	appendTo("events.tsv", fmt.Sprintf("%d\tboot\t-\tinfo\told\t{}", old400))
	appendTo("events.tsv", fmt.Sprintf("%d\tboot\t-\tinfo\tkeep\t{}", wT0-399*day))
	appendTo("traffic.tsv", fmt.Sprintf("%d\tEthernet\t1\t1", old400))
	appendTo("sys-hour.tsv", fmt.Sprintf("%d\t1.0\t1.0\t1.0\t1.0", old400))
	appendTo("sys.tsv", fmt.Sprintf("%d\t1.0\t1.0\t1.0\t1.0", old14))
	appendTo("sys.tsv", fmt.Sprintf("%d\t1.0\t1.0\t1.0\t1.0", wT0-13*day))
	s.agent(wT0 + 600) // cleanup runs once a day: not yet
	if n := len(winTsvRows(s.read(s.data, "events.tsv"))); n != 2 {
		t.Fatalf("pruned too early: %d event rows", n)
	}
	s.agent(wT0 + day)
	if ev := winTsvRows(s.read(s.data, "events.tsv")); len(ev) != 1 || ev[0][4] != "keep" {
		t.Fatalf("events after prune: %v", ev)
	}
	for _, f := range []string{"traffic.tsv", "sys-hour.tsv"} { // (the finished hour is rolled up on the way, that row is new)
		for _, r := range winTsvRows(s.read(s.data, f)) {
			if r[0] == strconv.FormatInt(old400, 10) {
				t.Errorf("%s kept a row older than 400 days", f)
			}
		}
	}
	sys := winTsvRows(s.read(s.data, "sys.tsv"))
	for _, r := range sys {
		if r[0] == strconv.FormatInt(old14, 10) {
			t.Errorf("sys.tsv kept a row older than 14 days")
		}
	}
	if len(sys) < 2 {
		t.Errorf("sys.tsv lost recent rows: %v", sys)
	}
	for _, f := range []string{"traffic.tsv", "sys.tsv", "sys-hour.tsv", "events.tsv"} {
		if !strings.HasPrefix(s.read(s.data, f), "# ServerMaster 主机监控服务 · "+f) {
			t.Errorf("%s lost its header while pruning", f)
		}
	}
}

func TestWinAgentLock(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=")
	// hold the lock like a running instance does; the second run must exit quietly without touching anything
	hold := exec.Command(s.pw, "-NoProfile", "-NonInteractive", "-Command",
		`$f=[IO.File]::Open($env:VPSM_RUN+'/agent.lock','OpenOrCreate','ReadWrite','None'); Write-Output 'locked'; Start-Sleep 8; $f.Close()`)
	hold.Env = s.env(wT0)
	stdout, _ := hold.StdoutPipe()
	if err := hold.Start(); err != nil {
		t.Fatal(err)
	}
	defer hold.Wait()
	buf := make([]byte, 6)
	stdout.Read(buf)
	s.agent(wT0)
	if _, err := os.Stat(filepath.Join(s.run, "state")); err == nil {
		t.Error("the agent ran although another instance holds the lock")
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// agent-route.ps1

func TestWinParseTracert(t *testing.T) {
	s := newWinSim(t)
	pre := ``
	parse := func(file, target string) map[string]any {
		s.write(s.dir, "tr.txt", winFixture(t, file))
		out := s.callFns("agent-route.ps1", []string{"NormIp", "ParseTr"}, pre,
			fmt.Sprintf(`$t=[IO.File]::ReadAllText('%s',[Text.Encoding]::UTF8); $r=ParseTr $t '%s'; if($null -eq $r){'null'}else{ [pscustomobject]@{ reached=$r.reached; ips=@($r.hops|%%{$_.ip}); rtt=@($r.hops|%%{ if($null -eq $_.rtt){'-'}else{[string]$_.rtt} }) } | ConvertTo-Json -Compress }`, filepath.Join(s.dir, "tr.txt"), target))
		if out == "null" {
			return nil
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("%s: %v: %s", file, err, out)
		}
		return m
	}
	ips := func(m map[string]any) string {
		var a []string
		for _, v := range m["ips"].([]any) {
			a = append(a, v.(string))
		}
		return strings.Join(a, ",")
	}
	rtts := func(m map[string]any) string {
		var a []string
		for _, v := range m["rtt"].([]any) {
			a = append(a, v.(string))
		}
		return strings.Join(a, ",")
	}
	en := parse("tracert-en.txt", "1.1.1.1")
	if ips(en) != "192.168.1.1,10.20.0.1,*,203.0.113.9,1.1.1.1" || en["reached"] != true || rtts(en) != "0.5,3,-,12,14" {
		t.Errorf("en: %v", en)
	}
	// hostname target: the destination comes from the [ip] of the header line
	if m := parse("tracert-en.txt", "one.one.one.one"); m["reached"] != true {
		t.Errorf("hostname target: %v", m)
	}
	zh := parse("tracert-zh.txt", "1.1.1.1") // the unit is not "ms": hops and addresses are still found, only the RTTs are missing
	if ips(zh) != ips(en) || zh["reached"] != true || rtts(zh) != "-,-,-,-,-" {
		t.Errorf("zh: %v", zh)
	}
	un := parse("tracert-unreached.txt", "8.8.8.8") // trailing silent hops are dropped; not reached
	if ips(un) != "192.168.1.1,10.20.0.1,10.20.0.1" || un["reached"] != false || rtts(un) != "0.5,4,-" {
		t.Errorf("unreached: %v", un)
	}
	v6 := parse("tracert-v6.txt", "ipv6.google.com")
	if ips(v6) != "fe80::1,2001:db8::1,2607:f8b0:4005:80a::200e" || v6["reached"] != true {
		t.Errorf("v6: %v", v6)
	}
	if parse("tracert-unresolved.txt", "no-such-host.invalid") != nil || parse("tracert-silent.txt", "1.1.1.1") != nil {
		t.Error("unresolved / all-silent output must give no path")
	}
}

// pathFile writes the fake tracert output of a path made from hop IPs ("*" = silent); the target is reached when the last
// hop is the target.
func (s *winSim) pathFile(target string, round int, hops ...string) {
	var b strings.Builder
	b.WriteString("\r\nTracing route to " + target + " over a maximum of 20 hops\r\n\r\n")
	for i, h := range hops {
		if h == "*" {
			fmt.Fprintf(&b, "  %d     *        *        *     Request timed out.\r\n", i+1)
		} else {
			fmt.Fprintf(&b, "  %d    %d ms    %d ms    %d ms  %s\r\n", i+1, i+1, i+2, i+1, h)
		}
	}
	b.WriteString("\r\nTrace complete.\r\n")
	name := "tracert/" + target + ".txt"
	if round > 0 {
		name = fmt.Sprintf("tracert/%s.%d.txt", target, round)
	}
	s.write(s.fake, name, b.String())
}
func (s *winSim) both(target string, hops ...string) {
	s.pathFile(target, 1, hops...)
	s.pathFile(target, 2, hops...)
}

var (
	winPathA = []string{"192.168.1.1", "10.20.0.1", "*", "203.0.113.9", "1.1.1.1"}
	winPathB = []string{"192.168.1.1", "10.20.0.1", "*", "198.51.100.9", "1.1.1.1"}
)

func TestWinRouteChanges(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("route_targets=1.1.1.1", "route_interval_min=10")
	step := int64(600)
	now := wT0
	s.both("1.1.1.1", winPathA...)
	s.route(now)
	bl := s.eventsOf("route_baseline")
	if len(bl) != 1 || bl[0].Obj != "1.1.1.1" || bl[0].Level != "info" || bl[0].Detail["reached"] != true || bl[0].Detail["tool"] != "tracert" {
		t.Fatalf("baseline: %+v", bl)
	}
	hops, _ := bl[0].Detail["hops"].([]any)
	if len(hops) != 5 {
		t.Fatalf("baseline hops: %v", hops)
	}
	if h := hops[2].(map[string]any); h["ip"] != "*" || h["n"] != 3.0 || h["rtt"] != nil {
		t.Errorf("silent hop: %v", h)
	}
	if h := hops[0].(map[string]any); h["ip"] != "192.168.1.1" || h["n"] != 1.0 || h["rtt"] != 2.0 && h["rtt"] != 1.0 {
		t.Errorf("hop 1: %v", h)
	}
	// the silent hop answering this time is not a change (wildcard); nothing is written
	now += step
	s.both("1.1.1.1", "192.168.1.1", "10.20.0.1", "172.16.0.1", "203.0.113.9", "1.1.1.1")
	s.route(now)
	if len(s.events()) != 1 {
		t.Fatalf("a wildcard hop changed the path: %+v", s.events())
	}
	// a different path seen once, then the old one again: transient, no event
	now += step
	s.pathFile("1.1.1.1", 1, winPathB...)
	s.pathFile("1.1.1.1", 2, winPathA...)
	s.route(now)
	if len(s.events()) != 1 {
		t.Fatalf("a transient difference was recorded: %+v", s.events())
	}
	// seen twice but not the same path twice: no event
	now += step
	s.pathFile("1.1.1.1", 1, winPathB...)
	s.pathFile("1.1.1.1", 2, "192.168.1.1", "10.99.9.9", "*", "198.51.100.9", "1.1.1.1")
	s.route(now)
	if len(s.events()) != 1 {
		t.Fatalf("an unconfirmed difference was recorded: %+v", s.events())
	}
	// confirmed (2 consecutive agreeing probes)
	now += step
	s.both("1.1.1.1", winPathB...)
	s.route(now)
	ch := s.eventsOf("route_change")
	if len(ch) != 1 {
		t.Fatalf("route_change: %+v", s.events())
	}
	c := ch[0]
	changes, _ := c.Detail["changes"].([]any)
	if c.TS != now || c.Level != "warn" || c.Detail["flaps"] != 0.0 || c.Detail["old_len"] != 5.0 || c.Detail["new_len"] != 5.0 || c.Detail["reached"] != true || c.Detail["old_reached"] != true || c.Detail["tool"] != "tracert" || len(changes) != 1 {
		t.Fatalf("route_change: %+v", c)
	}
	if m := changes[0].(map[string]any); m["hop"] != 4.0 || m["from"] != "203.0.113.9" || m["to"] != "198.51.100.9" {
		t.Errorf("changes: %v", changes)
	}
	if old, _ := c.Detail["old"].([]any); len(old) != 5 || old[3].(map[string]any)["ip"] != "203.0.113.9" {
		t.Errorf("old: %v", c.Detail["old"])
	}
	if !strings.Contains(c.Msg, "198.51.100.9") {
		t.Errorf("summary: %q", c.Msg)
	}
	// the same path again: still nothing new
	now += step
	s.both("1.1.1.1", winPathB...)
	s.route(now)
	if len(s.eventsOf("route_change")) != 1 {
		t.Fatal("an unchanged path produced an event")
	}
	// shorter path (the target is no longer reached): a change with different lengths
	now += step
	s.both("1.1.1.1", "192.168.1.1", "10.20.0.1", "*", "198.51.100.9")
	s.route(now)
	ch = s.eventsOf("route_change")
	if len(ch) != 2 || ch[1].Detail["reached"] != false || ch[1].Detail["old_reached"] != true || ch[1].Detail["old_len"] != 5.0 || ch[1].Detail["new_len"] != 4.0 {
		t.Fatalf("reach change: %+v", ch)
	}
}

func TestWinRouteFlapping(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("route_targets=1.1.1.1", "route_interval_min=10")
	now := wT0
	s.both("1.1.1.1", winPathA...)
	s.route(now)
	for i, p := range [][]string{winPathB, winPathA, winPathB, winPathA, winPathB} {
		now += 600
		s.both("1.1.1.1", p...)
		s.route(now)
		n := len(s.eventsOf("route_change"))
		wantN := []int{1, 2, 3, 3, 3}[i]
		if n != wantN {
			t.Fatalf("after flip %d: %d route_change events, want %d", i+1, n, wantN)
		}
	}
	ch := s.eventsOf("route_change")
	if ch[0].Detail["flaps"] != 0.0 || ch[1].Detail["flaps"] != 0.0 || ch[2].Detail["flaps"] != 3.0 || !strings.Contains(ch[2].Msg, "flapping") {
		t.Errorf("flaps: %v %v %v", ch[0].Detail["flaps"], ch[1].Detail["flaps"], ch[2].Detail["flaps"])
	}
	// 24 hours later the flapping is over: a new change is recorded normally again
	now += 90000
	s.both("1.1.1.1", "192.168.1.1", "10.20.0.1", "*", "192.0.2.77", "1.1.1.1")
	s.route(now)
	if ch = s.eventsOf("route_change"); len(ch) != 4 || ch[3].Detail["flaps"] != 0.0 {
		t.Fatalf("after the flapping: %+v", ch)
	}
}

func TestWinRouteThrottleAndMulti(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	// default interval 12 h; two targets; the second cannot be resolved
	s.setConf("route_targets=1.1.1.1 gone.example")
	s.both("1.1.1.1", winPathA...)
	s.write(s.fake, "tracert/gone.example.txt", winFixture(t, "tracert-unresolved.txt"))
	s.route(wT0)
	if e := s.events(); len(e) != 1 || e[0].Obj != "1.1.1.1" {
		t.Fatalf("events: %+v", e)
	}
	s.both("1.1.1.1", winPathB...)
	s.route(wT0 + 600) // not due
	s.route(wT0 + 12*3600 - 400)
	if len(s.eventsOf("route_change")) != 0 {
		t.Fatal("probed before the interval was due")
	}
	s.route(wT0 + 12*3600 - 200) // due (rounded to the nearest 10-minute wake)
	if len(s.eventsOf("route_change")) != 1 {
		t.Fatalf("not probed when due: %+v", s.events())
	}
	// the event file got the same header when it is created by the route script alone
	s2 := newWinSim(t)
	s2.setConf("route_targets=1.1.1.1")
	s2.both("1.1.1.1", winPathA...)
	s2.route(wT0)
	if h := s2.read(s2.data, "events.tsv"); !strings.HasPrefix(h, "# ServerMaster 主机监控服务 · events.tsv") || !strings.Contains(h, "Why:") {
		t.Errorf("route-created events.tsv header: %q", h)
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// agent-read.ps1

func (s *winSim) readOut(prefix string) (string, Read) {
	s.t.Helper()
	out := s.exec("agent-read.ps1", wT0+5000, prefix)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "__VPSM__") {
		s.t.Fatalf("agent-read must print exactly one __VPSM__ line, got:\n%s", out)
	}
	for _, c := range lines[0] {
		if c > 126 {
			s.t.Fatalf("non-ASCII output: %q", lines[0])
		}
	}
	r, err := ParseRead([]byte(out))
	if err != nil {
		s.t.Fatalf("ParseRead: %v\n%s", err, out)
	}
	return lines[0][len("__VPSM__"):], r
}

func TestWinReadProtocol(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	if raw, r := s.readOut(""); raw != `{"v":1,"kind":"agent","installed":false}` || r.Installed {
		t.Fatalf("not installed: %s", raw)
	}
	s.write(s.data, "meta", "# header\nfmt=2\nversion=2\ninstall_id=3f9ac0de12345678\ninstalled_at=1699000000\nscheduler=task\n")
	s.write(s.data, "traffic.tsv", "# header line\n"+
		"1699992000\tEthernet\t100\t10\n"+
		"1699995600\tEthernet\t200\t20\n"+
		"1699995600\t以太网\t300\t30\n"+
		"1699999200\tEthernet\tnot-a-number\t5\n"+ // damaged: skipped
		"1699999200\tEthernet\t400\t40\n")
	s.write(s.data, "sys.tsv", "# h\n1699999000\t12.5\t0.3\t41.2\t63.0\n1699999300\t13.5\t0.4\tbad\t63.0\n1699999600\t99.9\t5.0\t50.0\t64.0\n")
	s.write(s.data, "events.tsv", "# h\n"+
		"1699999500\tnet_down\tinternet\tcritical\tinternet unreachable\t{\"started\":1699999380,\"targets\":{\"1.1.1.1\":\"timeout\"},\"tool\":\"ping\"}\n"+
		"1699999400\tboot\t-\tinfo\thost rebooted\t{\"prev_uptime_s\":5,\"gap_s\":120,\"unclean\":false}\n"+ // out of order on purpose
		"1699999600\tboot\t-\tinfo\tbroken detail\tnot json\n"+
		"1699999700\tshort\n")
	s.write(s.run, "state", "cur_h=1699999200\nlast_wake=1700000000\nboot=1\n")
	s.write(s.run, "traffic.cur", "Ethernet\t55\t66\n以太网\t7\t8\n")
	raw, r := s.readOut(`$SINCE_TRAFFIC = 0; $SINCE_SYS = 0; $SINCE_EVENT = 0; $LIMIT = 5000` + "\n")
	var generic map[string]any
	if err := json.Unmarshal([]byte(raw), &generic); err != nil {
		t.Fatal(err)
	}
	if !r.Installed || r.Fmt != 2 || r.Version != 2 || r.InstallID != "3f9ac0de12345678" || r.InstalledAt != 1699000000 || r.Scheduler != "task" || r.Now != wT0+5000 || r.LastSample != 1700000000 || r.Truncated || r.Skipped != 0 {
		t.Fatalf("header fields: %+v", r)
	}
	if len(r.Traffic) != 4 || r.Traffic[2].Iface != "以太网" || r.Traffic[2].RX != 300 || r.Traffic[3].RX != 400 {
		t.Errorf("traffic: %+v", r.Traffic)
	}
	if len(r.TrafficCur) != 2 || r.TrafficCur[0].Hour != 1699999200 || r.TrafficCur[0].RX != 55 || r.TrafficCur[1].Iface != "以太网" {
		t.Errorf("traffic_cur: %+v", r.TrafficCur)
	}
	if len(r.Sys) != 2 || r.Sys[0].CPU != 12.5 || r.Sys[1].CPU != 99.9 {
		t.Errorf("sys: %+v", r.Sys)
	}
	if len(r.Events) != 3 || r.Events[0].Kind != "boot" || r.Events[1].Kind != "net_down" || r.Events[2].Detail != "{}" { // oldest first; a damaged detail becomes {}
		t.Errorf("events: %+v", r.Events)
	}
	// cursors: rows at or after the cursor
	_, r = s.readOut(`$SINCE_TRAFFIC = 1699995600; $SINCE_SYS = 1699999300; $SINCE_EVENT = 1699999500; $LIMIT = 5000` + "\n")
	if len(r.Traffic) != 3 || len(r.Sys) != 1 || r.Sys[0].CPU != 99.9 || len(r.Events) != 2 {
		t.Errorf("with cursors: traffic %d sys %d events %d", len(r.Traffic), len(r.Sys), len(r.Events))
	}
	// limit: truncated, oldest first, so the next cursor does not skip anything
	_, r = s.readOut(`$SINCE_TRAFFIC = 0; $SINCE_SYS = 0; $SINCE_EVENT = 0; $LIMIT = 2` + "\n")
	if !r.Truncated || len(r.Traffic) != 2 || r.Traffic[1].Hour != 1699995600 || len(r.Events) != 2 {
		t.Errorf("limit: %+v", r)
	}
	// variables that were never set: defaults
	if _, r = s.readOut(""); len(r.Traffic) != 4 {
		t.Errorf("defaults: %+v", r)
	}
}

// The whole chain: the agent writes, the read script reads, ParseRead (the app) understands it.
func TestWinAgentToRead(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=1.1.1.1", "net_interval_s=60", "sys_interval_s=60")
	s.write(s.data, "meta", "fmt=2\nversion=2\ninstall_id=abcdef0123456789\ninstalled_at="+strconv.FormatInt(wT0, 10)+"\nscheduler=task\n")
	s.write(s.run, "agent_start", "1")
	s.setProbe(map[string]string{"1.1.1.1": "timeout"})
	s.agent(wT0)
	s.setNet(1500, 900)
	s.agent(wT0 + 60)
	_, r := s.readOut(`$SINCE_TRAFFIC = 0; $SINCE_SYS = 0; $SINCE_EVENT = 0; $LIMIT = 5000` + "\n")
	if len(r.Sys) != 2 || len(r.TrafficCur) != 1 || r.TrafficCur[0].RX != 500 || r.TrafficCur[0].TX != 400 || r.TrafficCur[0].Hour != wH0 || r.LastSample != wT0+60 {
		t.Fatalf("read back: %+v", r)
	}
	kinds := map[string]int{}
	for _, e := range r.Events {
		kinds[e.Kind]++
	}
	if kinds["agent_start"] != 1 || kinds["net_down"] != 1 {
		t.Errorf("events read back: %+v", r.Events)
	}
}

func TestWinSysinfoAgentField(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	txt := winText(t, "sysinfo.ps1")
	i, j := strings.Index(txt, "$pd = $env:ProgramData"), strings.Index(txt, "$r = [ordered]@{")
	if i < 0 || j < i || !strings.Contains(txt, "agent = $agent") {
		t.Fatal("sysinfo.ps1 lacks the agent field")
	}
	p := filepath.Join(s.dir, "si.ps1")
	os.WriteFile(p, []byte(txt[i:j]+"\n$agent | ConvertTo-Json -Compress\n"), 0o644)
	run := func() string {
		cmd := exec.Command(s.pw, "-NoProfile", "-NonInteractive", "-File", p)
		cmd.Env = s.env(wT0)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if got := run(); got != `{"installed":false}` {
		t.Errorf("not installed: %s", got)
	}
	s.write(s.data, "meta", "# h\nfmt=2\nversion=2\ninstall_id=abc\ninstalled_at=1\nscheduler=task\n")
	if got := run(); got != `{"installed":true,"version":2,"fmt":2}` {
		t.Errorf("installed: %s", got)
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// installer helpers (the registration of tasks itself needs a real Windows host)

func winGzb64(t *testing.T, name string) string {
	t.Helper()
	var buf bytes.Buffer
	w, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	w.Write([]byte(strings.ReplaceAll(winText(t, name), "\r\n", "\n")))
	w.Close()
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// winEmbedInstaller does what the template loader does with the two {{@gzb64 …}} directives.
func winEmbedInstaller(t *testing.T) string {
	txt := winText(t, "agent-install.ps1")
	txt = strings.ReplaceAll(txt, "{{@gzb64 scripts/windows/agent.ps1}}", winGzb64(t, "agent.ps1"))
	return strings.ReplaceAll(txt, "{{@gzb64 scripts/windows/agent-route.ps1}}", winGzb64(t, "agent-route.ps1"))
}

func TestWinInstallerSizes(t *testing.T) {
	full := winEmbedInstaller(t)
	if strings.Contains(full, "{{") {
		t.Fatal("directive left in the installer")
	}
	enc := remote.PowerShell(full)
	t.Logf("install script after embedding: %d chars; as a -EncodedCommand line: %d chars (Windows limit 32767; cmd.exe /c limit 8191)", len(full), len(enc))
	for _, f := range []string{"agent-read.ps1", "agent-configure.ps1", "agent-uninstall.ps1"} {
		t.Logf("%s as a -EncodedCommand line: %d chars", f, len(remote.PowerShell(winText(t, f))))
	}
	// via stdin (the proposed transport) the command line is a fixed small bootstrap and the body is unlimited
	t.Logf("stdin bootstrap command line: %d chars; body on stdin: %d bytes", len(winStdinCommand()), len(full))
	if len(winStdinCommand()) > 1000 {
		t.Error("bootstrap command too long")
	}
}

// winStdinBootstrap is the reference of the proposed remote.PowerShellStdin: a tiny encoded bootstrap that reads the real
// script from stdin as UTF-8 and runs it.
const winStdinBootstrap = `$m=New-Object IO.MemoryStream;[Console]::OpenStandardInput().CopyTo($m);& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString($m.ToArray())))`

func winStdinCommand() string {
	u := utf16.Encode([]rune(winStdinBootstrap))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " + base64.StdEncoding.EncodeToString(b)
}

func TestWinStdinBootstrap(t *testing.T) {
	pw := winPwsh(t)
	// the bootstrap line, run the way the app would (pwsh instead of powershell), with a UTF-8 body that has Chinese text,
	// variables set before the script, a function and a multi-line block
	body := "$X = 'a''b'\n$AGENT_CONF = 'k=v'\nfunction F($a) {\n  if ($a) {\n    'yes 中文'\n  } else {\n    'no'\n  }\n}\n\"$X|$AGENT_CONF|$(F $true)\"\n"
	cmd := exec.Command(pw, strings.Fields(strings.Replace(winStdinCommand(), "powershell ", "", 1))...)
	cmd.Stdin = strings.NewReader(body)
	cmd.Env = append(os.Environ(), "DOTNET_SYSTEM_GLOBALIZATION_INVARIANT=1")
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "a'b|k=v|yes 中文" {
		t.Fatalf("%v: %q", err, out)
	}
	// `exit N` in the body must become the exit code of the whole command (the installer's verdict)
	cmd = exec.Command(pw, strings.Fields(strings.Replace(winStdinCommand(), "powershell ", "", 1))...)
	cmd.Stdin = strings.NewReader("'x'\nexit 3\n")
	cmd.Env = append(os.Environ(), "DOTNET_SYSTEM_GLOBALIZATION_INVARIANT=1")
	if _, err := cmd.CombinedOutput(); err == nil || err.(*exec.ExitError).ExitCode() != 3 {
		t.Fatalf("exit code not propagated: %v", err)
	}
}

func TestWinInstallerFunctions(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	inst := "agent-install.ps1"
	// the config sent by the app: newline or ';' separated, filtered line by line
	out := s.callFns(inst, []string{"NormConf"}, `$Keys = 'internet_targets','custom_targets','route_targets','net_interval_s','sys_interval_s','route_interval_min','th_cpu','th_mem','th_disk','th_load','th_minutes'`,
		`(NormConf 'internet_targets=1.1.1.1 8.8.8.8;custom_targets=x.example.com`+"\n"+`net_interval_s=61;th_cpu=90;evil=1;th_load=1.5;net_interval_s=300;rm -rf /;th_mem=$(calc);route_targets=a.b;INTERNET_TARGETS=1') -join '|'`)
	want := "internet_targets=1.1.1.1 8.8.8.8|custom_targets=x.example.com|th_cpu=90|th_load=1.5|net_interval_s=300|route_targets=a.b"
	if out != want {
		t.Errorf("NormConf:\n got %s\nwant %s", out, want)
	}
	// the scheduled-task definition is well-formed XML with the settings the design asks for
	xmlOut := s.callFns(inst, []string{"TaskXml"}, `$inv=[Globalization.CultureInfo]::InvariantCulture; $env:SystemRoot=$env:ProgramData`,
		`$x = TaskXml 'desc & <b> "q" 中文' 'C:\ProgramData\VPSMaster\agent.ps1' 2 1; ([xml]$x) | Out-Null; $x`)
	var task struct {
		XMLName xml.Name `xml:"Task"`
		Desc    string   `xml:"RegistrationInfo>Description"`
		Trigger struct {
			Interval string `xml:"Repetition>Interval"`
			Start    string `xml:"StartBoundary"`
		} `xml:"Triggers>TimeTrigger"`
		User     string `xml:"Principals>Principal>UserId"`
		Settings struct {
			Multi, Hidden, StartWhenAvailable, ExecutionTimeLimit, RunOnlyIfNetworkAvailable, DisallowStartIfOnBatteries string
		} `xml:"Settings"`
		Cmd, Args string `xml:"-"`
		Exec      struct {
			Command   string `xml:"Command"`
			Arguments string `xml:"Arguments"`
		} `xml:"Actions>Exec"`
	}
	if err := xml.Unmarshal([]byte(xmlOut), &task); err != nil {
		t.Fatalf("%v\n%s", err, xmlOut)
	}
	set := func(tag string) string {
		m := regexp.MustCompile("<" + tag + ">([^<]*)</" + tag + ">").FindStringSubmatch(xmlOut)
		if m == nil {
			t.Errorf("no %s in the task xml", tag)
			return ""
		}
		return m[1]
	}
	if task.Desc != `desc & <b> "q" 中文` || task.Trigger.Interval != "PT2M" || task.User != "S-1-5-18" || !regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d$`).MatchString(task.Trigger.Start) {
		t.Errorf("task: %+v", task)
	}
	for tag, v := range map[string]string{"MultipleInstancesPolicy": "IgnoreNew", "Hidden": "true", "StartWhenAvailable": "true", "ExecutionTimeLimit": "PT1M", "RunOnlyIfNetworkAvailable": "false", "DisallowStartIfOnBatteries": "false", "StopIfGoingOnBatteries": "false", "RunLevel": "HighestAvailable"} {
		if set(tag) != v {
			t.Errorf("%s = %q, want %q", tag, set(tag), v)
		}
	}
	if !strings.Contains(task.Exec.Command, "powershell.exe") || task.Exec.Arguments != `-NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy Bypass -File "C:\ProgramData\VPSMaster\agent.ps1"` {
		t.Errorf("action: %+v", task.Exec)
	}
	// the embedded scripts survive gzip + base64 and decompress to the same text
	sum := sha256.Sum256([]byte(strings.ReplaceAll(winText(t, "agent.ps1"), "\r\n", "\n")))
	got := s.callFns(inst, []string{"Unz"}, `$u8=New-Object Text.UTF8Encoding $false`,
		`$t = Unz '`+winGzb64(t, "agent.ps1")+`'; ([BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($u8.GetBytes($t))) -replace '-','').ToLower()`)
	if got != hex.EncodeToString(sum[:]) {
		t.Errorf("Unz round trip: %s != %x", got, sum)
	}
}

func TestWinResultLines(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	for _, f := range []string{"agent-install.ps1", "agent-configure.ps1", "agent-uninstall.ps1"} {
		for _, ok := range []bool{true, false} {
			expr := `Done $true 'done "q" 中文' @(@('版本 / Version','2'),@('路径','C:\x\"y')) ''`
			if !ok {
				expr = `Done $false 'failed' $null "line1` + "`n" + `line2"`
			}
			ps := s.callFnsRaw(f, []string{"Js", "Done"}, expr)
			line := ""
			for _, l := range strings.Split(ps.out, "\n") {
				if strings.HasPrefix(l, "__VPSM_RESULT__") {
					line = strings.TrimSpace(l)
				}
			}
			var r struct {
				Ok      bool   `json:"ok"`
				Summary string `json:"summary"`
				Error   string `json:"error"`
				Blocks  []struct {
					Kind  string     `json:"kind"`
					Pairs [][]string `json:"pairs"`
					Text  string     `json:"text"`
				} `json:"blocks"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "__VPSM_RESULT__")), &r); err != nil {
				t.Fatalf("%s: %v: %q", f, err, ps.out)
			}
			if ok && (!r.Ok || ps.code != 0 || r.Summary != `done "q" 中文` || len(r.Blocks) != 1 || r.Blocks[0].Kind != "kv" || r.Blocks[0].Pairs[1][1] != `C:\x\"y`) {
				t.Errorf("%s ok: %+v exit %d", f, r, ps.code)
			}
			if !ok && (r.Ok || ps.code != 1 || r.Error != "failed" || len(r.Blocks) != 1 || r.Blocks[0].Kind != "log" || r.Blocks[0].Text != "line1\nline2") {
				t.Errorf("%s fail: %+v exit %d", f, r, ps.code)
			}
		}
	}
}

type winPsRes struct {
	out  string
	code int
}

// callFnsRaw is callFns that tolerates a non-zero exit code (the functions under test call `exit`).
func (s *winSim) callFnsRaw(script string, fns []string, expr string) winPsRes {
	s.t.Helper()
	ps := fmt.Sprintf(`$ast=[Management.Automation.Language.Parser]::ParseFile('%s',[ref]$null,[ref]$null)
$defs=$ast.FindAll({param($a) $a -is [Management.Automation.Language.FunctionDefinitionAst]},$true)
foreach($n in '%s'.Split(',')){ $f=$defs | Where-Object { $_.Name -eq $n } | Select-Object -First 1; . ([scriptblock]::Create($f.Extent.Text)) }
%s
`, winFile(s.t, script), strings.Join(fns, ","), expr)
	p := filepath.Join(s.dir, "callraw.ps1")
	os.WriteFile(p, []byte(ps), 0o644)
	cmd := exec.Command(s.pw, "-NoProfile", "-NonInteractive", "-File", p)
	cmd.Env = s.env(wT0)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		s.t.Fatal(err)
	}
	return winPsRes{string(out), code}
}

// The real transport (remote.PowerShellAuto): the embedded installer is too long to inline and goes through stdin; the
// bootstrap of the remote package runs a script from stdin the same way the reference bootstrap above does.
func TestWinTransportAuto(t *testing.T) {
	full := winEmbedInstaller(t)
	cmd, stdin := remote.PowerShellAuto(full)
	t.Logf("installer via PowerShellAuto: command line %d chars, stdin %d bytes", len(cmd), len(stdin))
	if len(cmd) > 7000 || !bytes.Equal(stdin, remote.PSStdin(full)) {
		t.Fatalf("installer not sent through stdin: cmd %d chars, stdin %d bytes", len(cmd), len(stdin))
	}
	for _, f := range []string{"agent-read.ps1", "agent-configure.ps1", "agent-uninstall.ps1"} {
		c, in := remote.PowerShellAuto(winText(t, f))
		t.Logf("%s: command line %d chars, stdin %d bytes", f, len(c), len(in))
		if len(c) > 7000 {
			t.Errorf("%s command line too long: %d", f, len(c))
		}
	}
	pw := winPwsh(t)
	body := "$AGENT_CONF = 'k=v'\n" + strings.Repeat("# padding line to make the script long enough to need stdin\n", 200) + "\"$AGENT_CONF 中文\"\nexit 4\n"
	c, in := remote.PowerShellAuto(body)
	if in == nil {
		t.Fatal("long script was inlined")
	}
	run := exec.Command(pw, strings.Fields(strings.Replace(c, "powershell ", "", 1))...)
	run.Stdin = bytes.NewReader(in)
	run.Env = append(os.Environ(), "DOTNET_SYSTEM_GLOBALIZATION_INVARIANT=1")
	out, err := run.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 4 || strings.TrimSpace(string(out)) != "k=v 中文" {
		t.Fatalf("%v: %q", err, out)
	}
}

// A target taken out of the configuration while it is "down" must not stay down forever (found on a real host: the test
// config with unreachable targets was replaced by the real one and the custom target's outage never ended).
func TestWinAgentNetTargetRemoved(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=1.1.1.1", "custom_targets=gone.example", "net_interval_s=120", "sys_interval_s=3600")
	s.setProbe(map[string]string{"1.1.1.1": "ok", "gone.example": "timeout"})
	s.agent(wT0)
	s.agent(wT0 + 120)
	if len(s.eventsOf("target_down")) != 1 {
		t.Fatalf("setup: %+v", s.events())
	}
	s.setConf("internet_targets=1.1.1.1", "custom_targets=", "net_interval_s=120", "sys_interval_s=3600")
	s.agent(wT0 + 240)
	up := s.eventsOf("target_up")
	if len(up) != 1 || up[0].Obj != "gone.example" || up[0].Detail["removed"] != true || up[0].Detail["duration_s"] != 240.0 || up[0].Detail["started"] != float64(wT0) {
		t.Fatalf("target_up: %+v", up)
	}
	s.agent(wT0 + 360)
	if len(s.eventsOf("target_up")) != 1 || strings.Contains(s.read(s.run, "state"), "gone.example") {
		t.Errorf("state of the removed target was not cleaned up:\n%s", s.read(s.run, "state"))
	}
}

// The physical-adapter list (Get-NetAdapter, ~0.9 s of CPU on a real host) is cached in run\nics and fetched again only
// when the adapter set .NET sees changes; counters always come from the cheap .NET list.
func TestWinAgentNicCache(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=", "sys_interval_s=3600")
	calls := func() int { return strings.Count(s.read(s.fake, "phys.calls"), "1") }
	cur := func() map[string]string {
		m := map[string]string{}
		for _, r := range winTsvRows(s.read(s.run, "traffic.cur")) {
			m[r[0]] = r[1] + "/" + r[2]
		}
		return m
	}
	nets := func(lines ...string) { s.write(s.fake, "net.tsv", strings.Join(lines, "\n")+"\n") }
	nets("Ethernet\t1000\t500\t{AAAA}\tUp", "vEthernet (WSL)\t5\t5\t{BBBB}\tUp", "Wi-Fi\t7\t7\t{CCCC}\tDown")
	s.write(s.fake, "phys.txt", "{aaaa}\n{CCCC}\n") // ids compare case-insensitively, like Windows GUIDs
	s.agent(wT0)
	if calls() != 1 || !strings.Contains(s.read(s.run, "nics"), "phys={aaaa} {CCCC}") {
		t.Fatalf("first run: calls %d, nics %q", calls(), s.read(s.run, "nics"))
	}
	if l := winTsvRows(s.read(s.run, "traffic.last")); len(l) != 1 || l[0][0] != "Ethernet" {
		t.Fatalf("only the physical adapter that is up counts: %v", l)
	}
	// same adapter set, new counters: the cache is used and the increments still come through
	nets("Ethernet\t3000\t800\t{AAAA}\tUp", "vEthernet (WSL)\t9\t9\t{BBBB}\tUp", "Wi-Fi\t7\t7\t{CCCC}\tDown")
	s.write(s.fake, "phys.txt", "{AAAA}\n{BBBB}\n{CCCC}\n") // would add vEthernet, but it must not be asked
	s.agent(wT0 + 120)
	if calls() != 1 || cur()["Ethernet"] != "2000/300" || cur()["vEthernet (WSL)"] != "" {
		t.Fatalf("cached run: calls %d, cur %v", calls(), cur())
	}
	// an adapter changes status: the list is fetched again
	s.write(s.fake, "phys.txt", "{AAAA}\n{CCCC}\n")
	nets("Ethernet\t3100\t900\t{AAAA}\tUp", "vEthernet (WSL)\t9\t9\t{BBBB}\tUp", "Wi-Fi\t70\t70\t{CCCC}\tUp")
	s.agent(wT0 + 240)
	if calls() != 2 || cur()["Ethernet"] != "2100/400" || cur()["Wi-Fi"] != "0/0" {
		t.Fatalf("after the Wi-Fi came up: calls %d, cur %v", calls(), cur())
	}
	nets("Ethernet\t3100\t900\t{AAAA}\tUp", "vEthernet (WSL)\t9\t9\t{BBBB}\tUp", "Wi-Fi\t170\t90\t{CCCC}\tUp")
	s.agent(wT0 + 360)
	if calls() != 2 || cur()["Wi-Fi"] != "100/20" {
		t.Fatalf("Wi-Fi counting from the cache: calls %d, cur %v", calls(), cur())
	}
	// Get-NetAdapter failing is not cached: no adapters this time, asked again next time
	s.write(s.fake, "phys.txt", "fail\n")
	nets("Ethernet\t3100\t900\t{AAAA}\tUp", "Wi-Fi\t170\t90\t{CCCC}\tUp")
	s.agent(wT0 + 480)
	s.agent(wT0 + 600)
	if calls() != 4 || len(cur()) != 2 {
		t.Fatalf("failure: calls %d, cur %v", calls(), cur())
	}
	if !strings.Contains(s.read(s.run, "nics"), "{BBBB}|vEthernet") {
		t.Errorf("a failed lookup overwrote the cache: %q", s.read(s.run, "nics"))
	}
	// an empty answer (no physical adapter up) is a real answer and is cached
	s.write(s.fake, "phys.txt", "")
	nets("Ethernet\t3100\t900\t{AAAA}\tDown")
	s.agent(wT0 + 720)
	s.agent(wT0 + 840)
	if calls() != 5 || !strings.HasSuffix(s.read(s.run, "nics"), "phys=\n") {
		t.Fatalf("empty list: calls %d, nics %q", calls(), s.read(s.run, "nics"))
	}
}

// The boot time comes from the System process start time; CIM is asked only on the first run, when that value moves
// (a possible reboot) or when it cannot be read.
func TestWinAgentBootLight(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=", "sys_interval_s=3600")
	b := wH0 - 100000
	state := func(k string) string {
		for _, l := range strings.Split(s.read(s.run, "state"), "\n") {
			if v, ok := strings.CutPrefix(l, k+"="); ok {
				return v
			}
		}
		return ""
	}
	s.setBoot(b)
	s.write(s.fake, "boot-light.txt", fmt.Sprintf("%d\n", b+3))
	s.agent(wT0)
	if state("boot") != strconv.FormatInt(b, 10) || state("boot_l") != strconv.FormatInt(b+3, 10) {
		t.Fatalf("first run calibrates with CIM: boot=%s boot_l=%s", state("boot"), state("boot_l"))
	}
	// CIM would now report a different boot, but the light value did not move: CIM is not asked
	s.setBoot(b + 500)
	s.agent(wT0 + 120)
	if state("boot") != strconv.FormatInt(b, 10) || len(s.eventsOf("boot")) != 0 {
		t.Fatalf("CIM was consulted although PID 4 did not change: boot=%s events %+v", state("boot"), s.events())
	}
	// the light value moves (reboot): CIM decides, the event carries the CIM time
	nb := wT0 + 200
	s.setBoot(nb)
	s.write(s.fake, "boot-light.txt", fmt.Sprintf("%d\n", nb+3))
	s.agent(wT0 + 240)
	if ev := s.eventsOf("boot"); len(ev) != 1 || ev[0].TS != nb || state("boot_l") != strconv.FormatInt(nb+3, 10) {
		t.Fatalf("reboot: events %+v, boot_l=%s", ev, state("boot_l"))
	}
	// PID 4 cannot be read: CIM every time, boot_l is dropped, no false reboot
	s.write(s.fake, "boot-light.txt", "fail\n")
	s.agent(wT0 + 360)
	s.setBoot(nb + 2)
	s.agent(wT0 + 480)
	if state("boot_l") != "" || state("boot") != strconv.FormatInt(nb+2, 10) || len(s.eventsOf("boot")) != 1 {
		t.Fatalf("fallback: boot=%s boot_l=%s events %+v", state("boot"), state("boot_l"), s.eventsOf("boot"))
	}
	// state from an older version (no boot_l): CIM once, then the light value takes over
	s.write(s.fake, "boot-light.txt", fmt.Sprintf("%d\n", nb+3))
	s.agent(wT0 + 600)
	if state("boot_l") != strconv.FormatInt(nb+3, 10) || len(s.eventsOf("boot")) != 1 {
		t.Fatalf("recalibration: boot_l=%s events %+v", state("boot_l"), s.eventsOf("boot"))
	}
}
