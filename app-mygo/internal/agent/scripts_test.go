package agent

// Tests of the lshHost scripts (shared/scripts/linux/agent*.sh, sysinfo.sh): they run for real, under dash and under
// busybox sh (with busybox applets only, so busybox awk/sort/sed too), against a fake /proc, a fake clock and fake
// ping/traceroute/... in a PATH that contains nothing else. Hooks: spec/design/host-agent-contract.md section 7.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	lshHour0 = int64(1763002800) // a multiple of 3600
)

type lshShellKind struct {
	name    string
	bin     string
	busybox bool
}

func lshShellKinds(t *testing.T) []lshShellKind {
	var out []lshShellKind
	if p, err := exec.LookPath("dash"); err == nil {
		out = append(out, lshShellKind{"dash", p, false})
	}
	if p, err := exec.LookPath("busybox"); err == nil {
		if exec.Command(p, "sh", "-c", "exit 0").Run() == nil && exec.Command(p, "awk", "BEGIN{exit 0}").Run() == nil {
			out = append(out, lshShellKind{"busybox", p, true})
		}
	}
	if len(out) == 0 {
		t.Skip("neither dash nor busybox is installed")
	}
	return out
}

func lshForShells(t *testing.T, fn func(t *testing.T, h *lshHost)) {
	for _, k := range lshShellKinds(t) {
		k := k
		t.Run(k.name, func(t *testing.T) { fn(t, lshNewHost(t, k)) })
	}
}

var lshBaseTools = []string{"awk", "sort", "sed", "cat", "date", "mkdir", "rmdir", "rm", "mv", "cp", "grep", "cut", "tr", "head", "tail", "chmod",
	"mktemp", "od", "uname", "id", "touch", "wc", "ls", "sleep", "basename", "dirname", "tee", "printf", "echo", "kill"}

type lshHost struct {
	t                                         *testing.T
	kind                                      lshShellKind
	dir, proc, data, run, conf, fake, bin, sh string
	now                                       int64
	env                                       []string
	boot                                      string
}

func lshNewHost(t *testing.T, k lshShellKind) *lshHost {
	t.Helper()
	d := t.TempDir()
	h := &lshHost{t: t, kind: k, dir: d, proc: filepath.Join(d, "proc"), data: filepath.Join(d, "data"), run: filepath.Join(d, "run"),
		conf: filepath.Join(d, "agent.conf"), fake: filepath.Join(d, "fake"), bin: filepath.Join(d, "bin"), now: lshHour0 + 3000}
	for _, p := range []string{filepath.Join(h.proc, "net"), filepath.Join(h.proc, "sys/kernel/random"), h.data, h.fake, h.bin, filepath.Join(d, "base")} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	base := filepath.Join(d, "base")
	for _, tool := range lshBaseTools {
		var src string
		if k.busybox {
			src = k.bin
			if exec.Command(k.bin, tool, "--help").Run() != nil && tool != "echo" && tool != "printf" { // an applet that does not exist
				if out, _ := exec.Command(k.bin, "--list").Output(); !strings.Contains("\n"+string(out), "\n"+tool+"\n") {
					continue
				}
			}
		} else if p, err := exec.LookPath(tool); err == nil {
			src = p
		} else {
			continue
		}
		os.Symlink(src, filepath.Join(base, tool))
	}
	os.Symlink(k.bin, filepath.Join(base, "sh"))
	h.sh = filepath.Join(base, "sh")
	h.env = []string{"PATH=" + h.bin + ":" + base, "LC_ALL=C", "HOME=" + d, "TMPDIR=" + d,
		"VPSM_PROC=" + h.proc, "VPSM_DATA=" + h.data, "VPSM_RUN=" + h.run, "VPSM_CONF=" + h.conf, "FAKE=" + h.fake, "VPSM_NOPATH=1"}
	// a quiet, healthy lshHost
	h.setNet(map[string][2]int64{"eth0": {1000000, 500000}})
	h.setCPU(10000, 9000)
	h.setLoad(0.5)
	h.setMem(1000000, 400000)
	h.setUptime(1000)
	h.setBoot("boot-A")
	h.write(filepath.Join(h.fake, "df.out"), "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 1000000 300000 700000 30% /\ntmpfs 500000 500000 0 100% /dev/shm\n")
	h.fakeCmd("df", "#!/bin/sh\ncat \"$FAKE/df.out\"\n")
	return h
}

func (h *lshHost) write(path, text string) {
	h.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *lshHost) fakeCmd(name, text string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.bin, name), []byte(text), 0o755); err != nil {
		h.t.Fatal(err)
	}
}

func (h *lshHost) setNet(m map[string][2]int64) {
	var b strings.Builder
	b.WriteString("Inter-|   Receive                                                |  Transmit\n face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n")
	b.WriteString("    lo: 99999 10 0 0 0 0 0 0 99999 10 0 0 0 0 0 0\n")
	b.WriteString(" veth1: 5 1 0 0 0 0 0 0 5 1 0 0 0 0 0 0\ndocker0: 7 1 0 0 0 0 0 0 7 1 0 0 0 0 0 0\n")
	for _, n := range []string{"eth0", "eth1", "wlan0"} {
		if v, ok := m[n]; ok {
			fmt.Fprintf(&b, "%6s: %d 100 0 0 0 0 0 0 %d 50 0 0 0 0 0 0\n", n, v[0], v[1])
		}
	}
	h.write(filepath.Join(h.proc, "net/dev"), b.String())
}

func (h *lshHost) setCPU(total, idle int64) {
	h.write(filepath.Join(h.proc, "stat"), fmt.Sprintf("cpu  %d 0 0 %d 0 0 0 0 0 0\ncpu0 1 0 0 1 0 0 0 0 0 0\ncpu1 1 0 0 1 0 0 0 0 0 0\nintr 1\n", total-idle, idle))
}
func (h *lshHost) setLoad(l float64) {
	h.write(filepath.Join(h.proc, "loadavg"), fmt.Sprintf("%.2f 0.40 0.30 1/100 123\n", l))
}
func (h *lshHost) setMem(total, avail int64) {
	h.write(filepath.Join(h.proc, "meminfo"), fmt.Sprintf("MemTotal: %d kB\nMemFree: 1000 kB\nMemAvailable: %d kB\nBuffers: 1 kB\nCached: 1 kB\n", total, avail))
}
func (h *lshHost) setUptime(s int) {
	h.write(filepath.Join(h.proc, "uptime"), fmt.Sprintf("%d.50 100.00\n", s))
}
func (h *lshHost) setBoot(id string) {
	h.boot = id
	h.write(filepath.Join(h.proc, "sys/kernel/random/boot_id"), id+"\n")
}
func (h *lshHost) setConf(text string) { h.write(h.conf, text) }

func (h *lshHost) command(script string, args ...string) *exec.Cmd {
	c := exec.Command(h.sh, append([]string{filepath.Join(lshScriptDir(), script)}, args...)...)
	c.Env = append(append([]string{}, h.env...), "VPSM_NOW="+strconv.FormatInt(h.now, 10))
	c.Dir = h.dir
	return c
}

func lshScriptDir() string {
	d, _ := filepath.Abs(filepath.Join("..", "..", "..", "shared", "scripts", "linux"))
	return d
}

// agent runs agent.sh at the current fake time.
func (h *lshHost) agent() string {
	h.t.Helper()
	out, err := h.command("agent.sh").CombinedOutput()
	if err != nil {
		h.t.Fatalf("agent.sh: %v\n%s", err, out)
	}
	return string(out)
}

// step moves the fake clock and runs the agent.
func (h *lshHost) step(sec int64) { h.now += sec; h.agent() }

func (h *lshHost) route(args ...string) string {
	h.t.Helper()
	out, err := h.command("agent-route.sh", args...).CombinedOutput()
	if err != nil {
		h.t.Fatalf("agent-route.sh: %v\n%s", err, out)
	}
	return string(out)
}

type lshEvent struct {
	TS                        int64
	Kind, Obj, Level, Summary string
	Detail                    map[string]any
	raw                       string
}

func (h *lshHost) lines(file string) [][]string {
	b, err := os.ReadFile(filepath.Join(h.data, file))
	if err != nil {
		return nil
	}
	var rows [][]string
	for _, ln := range strings.Split(string(b), "\n") {
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		rows = append(rows, strings.Split(ln, "\t"))
	}
	return rows
}

func (h *lshHost) events(kinds ...string) []lshEvent {
	h.t.Helper()
	var out []lshEvent
	for _, f := range h.lines("events.tsv") {
		if len(f) != 6 {
			h.t.Fatalf("events.tsv: a row with %d columns: %q", len(f), f)
		}
		e := lshEvent{Kind: f[1], Obj: f[2], Level: f[3], Summary: f[4], raw: f[5]}
		e.TS, _ = strconv.ParseInt(f[0], 10, 64)
		if err := json.Unmarshal([]byte(f[5]), &e.Detail); err != nil {
			h.t.Fatalf("events.tsv: detail is not JSON: %q (%v)", f[5], err)
		}
		if strings.ContainsAny(f[5], "\t\n") {
			h.t.Fatalf("detail has a raw tab or newline: %q", f[5])
		}
		if len(kinds) == 0 {
			out = append(out, e)
			continue
		}
		for _, k := range kinds {
			if e.Kind == k {
				out = append(out, e)
			}
		}
	}
	return out
}

func (h *lshHost) header(file string) []string {
	b, err := os.ReadFile(filepath.Join(h.data, file))
	if err != nil {
		h.t.Fatalf("%s: %v", file, err)
	}
	var hs []string
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(ln, "#") {
			hs = append(hs, ln)
		}
	}
	return hs
}

func lshNum(v any) int64 { f, _ := v.(float64); return int64(f) }

func (h *lshHost) pingLog() []string {
	b, _ := os.ReadFile(filepath.Join(h.fake, "ping.log"))
	var out []string
	for _, l := range strings.Fields(string(b)) {
		out = append(out, l)
	}
	return out
}

// ---------------------------------------------------------------- fake network tools

const lshFakePing = `#!/bin/sh
ttl=; t=
while [ $# -gt 0 ]; do
  case $1 in -t) ttl=$2; shift 2 ;; -c*|-W*|-n|-6) shift ;; *) t=$1; shift ;; esac
done
echo "$t" >> "$FAKE/ping.log"
if [ -n "$ttl" ]; then
  line=$(sed -n "${ttl}p" "$FAKE/pingtrace.$t" 2>/dev/null)
  case $line in
    dest:*) r=${line#dest:}; ip=${r%%:*}; ms=${r#*:}; echo "64 bytes from $ip: icmp_seq=1 ttl=58 time=$ms ms"; exit 0 ;;
    ''|'*') echo "no answer yet for icmp_seq=1"; exit 1 ;;
    *) echo "From $line icmp_seq=1 Time to live exceeded"; exit 1 ;;
  esac
fi
m=$(cat "$FAKE/ping.$t" 2>/dev/null || echo ok)
case $m in
  ok) echo "64 bytes from $t: icmp_seq=1 ttl=57 time=1.0 ms"; exit 0 ;;
  dns) echo "ping: $t: Name or service not known" >&2; exit 2 ;;
  unreach) echo "ping: connect: Network is unreachable" >&2; exit 2 ;;
  noperm) echo "ping: socket: Operation not permitted" >&2; exit 2 ;;
  *) echo "1 packets transmitted, 0 received, 100% packet loss"; exit 1 ;;
esac
`

const lshFakeNC = `#!/bin/sh
for a; do h=$a; done; port=$h
for a; do p2=$h; h=$a; done
echo "nc $*" >> "$FAKE/nc.log"
# args: -z -w2 lshHost port
set -- "$@"
host=; for a; do case $a in -*) ;; *) if [ -z "$host" ]; then host=$a; fi ;; esac; done
m=$(cat "$FAKE/nc.$host" 2>/dev/null || echo ok)
case $m in
  ok) exit 0 ;;
  refused) echo "nc: connect to $host port 443 (tcp) failed: Connection refused" >&2; exit 1 ;;
  dns) echo "nc: getaddrinfo for lshHost \"$host\" port 443: Name or service not known" >&2; exit 1 ;;
  *) exit 1 ;;
esac
`

const lshFakeCurl = `#!/bin/sh
for a; do u=$a; done
h=${u#http://}; h=${h%%/*}; h=${h#[}; h=${h%]}
echo "$h" >> "$FAKE/curl.log"
rc=$(cat "$FAKE/curl.$h" 2>/dev/null || echo 0)
case $rc in
  6) echo "curl: (6) Could not resolve lshHost: $h" >&2 ;;
  7) echo "curl: (7) Failed to connect to $h port 80 after 1 ms: Couldn't connect to server" >&2 ;;
  28) echo "curl: (28) Connection timed out after 3001 milliseconds" >&2 ;;
esac
exit $rc
`

// lshFakeTrace makes a command that prints $FAKE/<name>.<target>, or the numbered variant <name>.<target>.<call number>.
func lshFakeTrace(name string) string {
	return `#!/bin/sh
for a; do t=$a; done
n=$(cat "$FAKE/` + name + `.$t.n" 2>/dev/null || echo 0)
n=$((n + 1))
echo $n > "$FAKE/` + name + `.$t.n"
if [ -f "$FAKE/` + name + `.$t.$n" ]; then cat "$FAKE/` + name + `.$t.$n"; elif [ -f "$FAKE/` + name + `.$t" ]; then cat "$FAKE/` + name + `.$t"; else exit 1; fi
`
}

// lshFakePingInetutils behaves like GNU inetutils ping (the default on some minimal Debian images): -t is "type", the
// TTL option is --ttl=N, and a hop answers "36 bytes from IP: Time to live exceeded".
const lshFakePingInetutils = `#!/bin/sh
ttl=; t=
while [ $# -gt 0 ]; do
  case $1 in
    -t) echo "ping: unsupported packet type: $2" >&2; exit 1 ;;
    --ttl=*) ttl=${1#--ttl=}; shift ;;
    -c*|-W*|-n|-6) shift ;;
    *) t=$1; shift ;;
  esac
done
if [ -z "$ttl" ]; then
  echo "PING $t ($t): 56 data bytes"; echo "64 bytes from $t: icmp_seq=0 ttl=57 time=1.0 ms"; exit 0
fi
echo "PING $t ($t): 56 data bytes"
line=$(sed -n "${ttl}p" "$FAKE/pingtrace.$t" 2>/dev/null)
case $line in
  dest:*) r=${line#dest:}; ip=${r%%:*}; ms=${r#*:}; echo "64 bytes from $ip: icmp_seq=0 ttl=58 time=$ms ms"; exit 0 ;;
  ''|'*') echo "--- $t ping statistics ---"; echo "1 packets transmitted, 0 packets received, 100% packet loss"; exit 1 ;;
  *) echo "36 bytes from $line: Time to live exceeded"; echo "--- $t ping statistics ---"; exit 1 ;;
esac
`

func (h *lshHost) withPing() { h.fakeCmd("ping", lshFakePing) }
func (h *lshHost) pingIs(target, mode string) {
	h.write(filepath.Join(h.fake, "ping."+target), mode)
}

func lshFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "shared", "testdata", "agent", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ---------------------------------------------------------------- agent.sh

func TestAgentFirstRunHeadersAndStart(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.withPing()
		h.agent()
		for _, f := range []string{"traffic.tsv", "sys.tsv", "sys-hour.tsv", "events.tsv"} {
			hs := h.header(f)
			joined := strings.Join(hs, "\n")
			for _, want := range []string{f, "格式版本 2", "format v2", "为什么记录", "Why:", "谁记录", "Written by:", "Columns"} {
				if !strings.Contains(joined, want) {
					t.Errorf("%s: header lacks %q:\n%s", f, want, joined)
				}
			}
		}
		ev := h.events()
		if len(ev) != 1 || ev[0].Kind != "agent_start" || ev[0].Level != "info" || ev[0].Obj != "-" || lshNum(ev[0].Detail["version"]) != 2 {
			t.Fatalf("events: %+v", ev)
		}
		if ev[0].TS != h.now {
			t.Errorf("agent_start at %d, now %d", ev[0].TS, h.now)
		}
		sys := h.lines("sys.tsv")
		if len(sys) != 1 || len(sys[0]) != 5 || sys[0][0] != strconv.FormatInt(h.now, 10) {
			t.Fatalf("sys.tsv: %v", sys)
		}
		// 30% of the disk (300000 of 1000000), tmpfs ignored; memory 60%; load 0.50
		if sys[0][4] != "30.0" || sys[0][3] != "60.0" || sys[0][2] != "0.50" {
			t.Errorf("sys row %v", sys[0])
		}
		if len(h.lines("traffic.tsv")) != 0 {
			t.Errorf("a first run must not count the counters since boot as traffic: %v", h.lines("traffic.tsv"))
		}
		for _, f := range []string{filepath.Join(h.run, "state"), filepath.Join(h.data, ".state")} {
			if _, err := os.Stat(f); err != nil {
				t.Errorf("state not written: %v", err)
			}
		}
		// a second run changes nothing in the lshEvent log
		h.step(60)
		if n := len(h.events()); n != 1 {
			t.Errorf("second run wrote events: %v", h.events())
		}
	})
}

func TestAgentTrafficAccumulatesAndRollsOver(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setNet(map[string][2]int64{"eth0": {1000, 500}, "eth1": {50, 50}})
		h.agent()
		h.setNet(map[string][2]int64{"eth0": {1600, 800}, "eth1": {50, 90}})
		h.step(60)
		h.setNet(map[string][2]int64{"eth0": {1900, 900}, "eth1": {50, 90}})
		h.step(60)
		if rows := h.lines("traffic.tsv"); len(rows) != 0 {
			t.Fatalf("rows before the hour ends: %v", rows)
		}
		// state carries the running hour for the app: 900/400 on eth0, 0/40 on eth1
		out, err := h.command("agent-read.sh").CombinedOutput()
		if err != nil {
			t.Fatal(err)
		}
		h.write(filepath.Join(h.data, "meta"), "fmt=2\nversion=2\ninstall_id=abc\ninstalled_at=1\nscheduler=cron\n")
		out, _ = h.command("agent-read.sh").CombinedOutput()
		r := lshParseRead(t, string(out))
		cur, _ := r["traffic_cur"].([]any)
		if len(cur) != 2 {
			t.Fatalf("traffic_cur: %v", r["traffic_cur"])
		}
		c0 := cur[0].([]any)
		if lshNum(c0[0]) != lshHour0 || c0[1] != "eth0" || lshNum(c0[2]) != 900 || lshNum(c0[3]) != 400 {
			t.Errorf("traffic_cur[0] = %v", c0)
		}
		// cross the hour: the finished hour is written, the delta of this run belongs to the new hour
		h.now = lshHour0 + 3600 + 20
		h.setNet(map[string][2]int64{"eth0": {2000, 1000}, "eth1": {60, 90}})
		h.agent()
		rows := h.lines("traffic.tsv")
		want := [][]string{{strconv.FormatInt(lshHour0, 10), "eth0", "900", "400"}, {strconv.FormatInt(lshHour0, 10), "eth1", "0", "40"}}
		if fmt.Sprint(rows) != fmt.Sprint(want) {
			t.Fatalf("traffic.tsv = %v, want %v", rows, want)
		}
		// lo, veth and docker never appear
		if strings.Contains(fmt.Sprint(rows), "veth") || strings.Contains(fmt.Sprint(rows), "docker") || strings.Contains(fmt.Sprint(rows), " lo ") {
			t.Errorf("virtual interfaces counted: %v", rows)
		}
		out, _ = h.command("agent-read.sh").CombinedOutput()
		r = lshParseRead(t, string(out))
		cur = r["traffic_cur"].([]any)
		c0 = cur[0].([]any)
		if lshNum(c0[0]) != lshHour0+3600 || lshNum(c0[2]) != 100 || lshNum(c0[3]) != 100 {
			t.Errorf("new hour traffic_cur = %v", c0)
		}
		tr := r["traffic"].([]any)
		if len(tr) != 2 || lshNum(tr[0].([]any)[2]) != 900 {
			t.Errorf("traffic = %v", tr)
		}
	})
}

func lshParseRead(t *testing.T, out string) map[string]any {
	t.Helper()
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "__VPSM__") {
			line = strings.TrimPrefix(l, "__VPSM__")
		}
	}
	if line == "" {
		t.Fatalf("no __VPSM__ line in %q", out)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, line)
	}
	return m
}

func TestAgentCounterRules(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		cur := func() (int64, int64) {
			rows := h.lines("traffic.tsv")
			_ = rows
			out, _ := os.ReadFile(filepath.Join(h.run, "state"))
			for _, l := range strings.Split(string(out), "\n") {
				f := strings.Fields(l)
				if len(f) == 4 && f[0] == "a" && f[1] == "eth0" {
					a, _ := strconv.ParseInt(f[2], 10, 64)
					b, _ := strconv.ParseInt(f[3], 10, 64)
					return a, b
				}
			}
			return -1, -1
		}
		// 32-bit wrap: 4294967000 -> 500 is 796 bytes, not 500 and not a negative number
		h.setNet(map[string][2]int64{"eth0": {4294967000, 4294967100}})
		h.agent()
		h.setNet(map[string][2]int64{"eth0": {500, 4294967200}})
		h.step(60)
		if rx, tx := cur(); rx != 796 || tx != 100 {
			t.Errorf("wrap: rx %d tx %d, want 796 100", rx, tx)
		}
		// a counter that drops without a reboot and is not near 2^32 (interface reset): the new value counts
		h.setNet(map[string][2]int64{"eth0": {100, 4294967300}})
		h.step(60)
		if rx, _ := cur(); rx != 796+100 {
			t.Errorf("reset: rx %d, want %d", rx, 796+100)
		}
		// ordinary growth
		h.setNet(map[string][2]int64{"eth0": {250, 4294967400}})
		h.step(60)
		if rx, tx := cur(); rx != 796+100+150 || tx != 300 {
			t.Errorf("growth: rx %d tx %d, want %d 300", rx, tx, 796+100+150)
		}
		// clock jumps back (NTP): that minute is dropped, nothing negative, and the next one counts again
		before, _ := cur()
		h.now -= 600
		h.setNet(map[string][2]int64{"eth0": {5000, 4294967500}})
		h.agent()
		if rx, _ := cur(); rx != before {
			t.Errorf("clock back: acc changed %d -> %d", before, rx)
		}
		h.setNet(map[string][2]int64{"eth0": {5100, 4294967600}})
		h.step(60)
		if rx, _ := cur(); rx != before+100 {
			t.Errorf("after the clock jump: rx %d, want %d", rx, before+100)
		}
		for _, r := range h.lines("traffic.tsv") {
			for _, c := range r[2:] {
				if strings.HasPrefix(c, "-") {
					t.Errorf("negative traffic: %v", r)
				}
			}
		}
	})
}

func TestAgentReboot(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setUptime(5000)
		h.setNet(map[string][2]int64{"eth0": {1000000, 500000}})
		h.agent()
		h.step(60)
		// the lshHost rebooted: boot id and counters are new; 50 s of uptime
		h.setBoot("boot-B")
		h.setUptime(50)
		h.setNet(map[string][2]int64{"eth0": {300, 200}})
		h.step(120)
		boots := h.events("boot")
		if len(boots) != 1 {
			t.Fatalf("boot events: %+v", h.events())
		}
		b := boots[0]
		if b.TS != h.now-50 || b.Level != "info" || b.Obj != "-" {
			t.Errorf("boot lshEvent %+v (now %d)", b, h.now)
		}
		if lshNum(b.Detail["prev_uptime_s"]) != 5000 || lshNum(b.Detail["gap_s"]) != 120 || b.Detail["unclean"] != false {
			t.Errorf("boot detail %v", b.Detail)
		}
		// the counters since boot are the traffic of this hour
		out, _ := os.ReadFile(filepath.Join(h.run, "state"))
		if !strings.Contains(string(out), "a eth0 300 200") {
			t.Errorf("state after reboot:\n%s", out)
		}
		// a long silence before the next boot is flagged as unclean
		h.now += 7200
		h.setBoot("boot-C")
		h.setUptime(30)
		h.setNet(map[string][2]int64{"eth0": {10, 10}})
		h.agent()
		boots = h.events("boot")
		if len(boots) != 2 || boots[1].Detail["unclean"] != true || lshNum(boots[1].Detail["gap_s"]) != 7200 {
			t.Errorf("second boot %+v", boots)
		}
	})
}

// After a reboot /run is empty: the copy in /var/lib/vpsmaster/.state brings back the running hour.
func TestAgentStateSurvivesReboot(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setNet(map[string][2]int64{"eth0": {1000, 1000}})
		h.agent() // persists
		h.setNet(map[string][2]int64{"eth0": {2000, 1500}})
		h.step(300) // persists again, with 1000/500 in the hour
		os.RemoveAll(h.run)
		h.setBoot("boot-B")
		h.setUptime(20)
		h.setNet(map[string][2]int64{"eth0": {40, 40}})
		h.now = lshHour0 + 3600*2 + 5
		h.agent()
		rows := h.lines("traffic.tsv")
		if len(rows) != 1 || rows[0][0] != strconv.FormatInt(lshHour0, 10) || rows[0][2] != "1000" || rows[0][3] != "500" {
			t.Fatalf("hour of the reboot: %v", rows)
		}
		if n := len(h.events("agent_start")); n != 1 {
			t.Errorf("agent_start written again after a reboot: %d", n)
		}
		if n := len(h.events("boot")); n != 1 {
			t.Errorf("boot events: %d", n)
		}
	})
}

func TestAgentSystemThrottleAndThreshold(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setConf("sys_interval_s=300\nth_cpu=50\nth_minutes=5\ninternet_targets=\n")
		h.agent() // sample 1 at +0
		for i := 1; i <= 4; i++ {
			h.step(60) // not due: sys_interval_s is 300
		}
		if n := len(h.lines("sys.tsv")); n != 1 {
			t.Fatalf("sys rows after 4 minutes: %d", n)
		}
		// busy CPU: 900 busy of 1000 ticks between samples
		h.setCPU(11000, 9100)
		h.step(60)
		if n := len(h.lines("sys.tsv")); n != 2 {
			t.Fatalf("sys rows at +300 s: %d", n)
		}
		row := h.lines("sys.tsv")[1]
		if row[1] != "90.0" {
			t.Errorf("cpu %v", row)
		}
		if len(h.events("threshold_start")) != 0 {
			t.Fatalf("a threshold lshEvent after one sample")
		}
		first := h.now
		h.setCPU(12000, 9200)
		h.step(300) // still above after 5 minutes: recorded, dated at the first sample above
		st := h.events("threshold_start")
		if len(st) != 1 || st[0].Obj != "cpu" || st[0].TS != first || st[0].Level != "warn" || st[0].Detail["threshold"] == nil {
			t.Fatalf("threshold_start: %+v", h.events())
		}
		h.setCPU(13000, 9300)
		h.step(300) // no second lshEvent while it stays above
		if n := len(h.events("threshold_start")); n != 1 {
			t.Errorf("threshold_start repeated: %d", n)
		}
		h.setCPU(14000, 13300) // idle again
		h.step(300)
		en := h.events("threshold_end")
		if len(en) != 1 || en[0].Obj != "cpu" || en[0].Level != "info" || lshNum(en[0].Detail["duration_s"]) != h.now-first || en[0].Detail["peak"].(float64) < 89 {
			t.Fatalf("threshold_end: %+v (first %d now %d)", en, first, h.now)
		}
	})
}

func TestAgentShortSpikeIsNotAnEvent(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setConf("sys_interval_s=60\nth_cpu=50\nth_minutes=5\ninternet_targets=\n")
		h.agent()
		h.setCPU(11000, 9100)
		h.step(60)
		h.setCPU(12000, 10100) // back to low
		h.step(60)
		for _, e := range h.events() {
			if strings.HasPrefix(e.Kind, "threshold") {
				t.Errorf("event for a one-minute spike: %+v", e)
			}
		}
	})
}

func TestAgentInternetOutage(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.withPing()
		h.setConf("internet_targets=1.1.1.1 8.8.8.8\ncustom_targets=10.0.0.9 db.example.com\nsys_interval_s=3600\n")
		h.agent()
		t0 := h.now
		if n := len(h.events("net_down", "target_down")); n != 0 {
			t.Fatalf("events on a healthy network: %v", h.events())
		}
		h.pingIs("1.1.1.1", "timeout")
		h.pingIs("8.8.8.8", "unreach")
		h.pingIs("10.0.0.9", "timeout")
		h.pingIs("db.example.com", "dns")
		h.step(60) // first failure: nothing yet
		t1 := h.now
		if n := len(h.events("net_down", "target_down")); n != 0 {
			t.Fatalf("one failure is not an outage: %v", h.events())
		}
		h.step(60) // second failure confirms; the start is the first failure
		down := h.events("net_down")
		if len(down) != 1 {
			t.Fatalf("net_down: %+v", h.events())
		}
		d := down[0]
		if d.TS != t1 || d.Obj != "internet" || d.Level != "critical" || lshNum(d.Detail["started"]) != t1 || d.Detail["tool"] != "ping" {
			t.Errorf("net_down %+v", d)
		}
		tg := d.Detail["targets"].(map[string]any)
		if tg["1.1.1.1"] != "timeout" || tg["8.8.8.8"] != "unreachable" || len(tg) != 2 {
			t.Errorf("targets %v", tg)
		}
		// custom targets are judged on their own, with a DNS failure kept apart from "not answering"
		tdown := h.events("target_down")
		if len(tdown) != 2 {
			t.Fatalf("target_down: %+v", tdown)
		}
		byObj := map[string]lshEvent{}
		for _, e := range tdown {
			byObj[e.Obj] = e
		}
		if e := byObj["10.0.0.9"]; e.TS != t1 || e.Level != "warn" || e.Detail["targets"].(map[string]any)["10.0.0.9"] != "timeout" {
			t.Errorf("target_down 10.0.0.9: %+v", e)
		}
		if e := byObj["db.example.com"]; e.Detail["targets"].(map[string]any)["db.example.com"] != "dns_fail" {
			t.Errorf("target_down db: %+v", e)
		}
		h.step(60)
		h.step(60)
		if len(h.events("net_down")) != 1 || len(h.events("target_down")) != 2 {
			t.Errorf("repeated events while still down: %v", h.events())
		}
		// one target of the group answers again: the internet is back
		h.pingIs("8.8.8.8", "ok")
		h.step(60)
		up := h.events("net_up")
		if len(up) != 1 || up[0].TS != h.now || up[0].Level != "info" || lshNum(up[0].Detail["started"]) != t1 || lshNum(up[0].Detail["duration_s"]) != h.now-t1 {
			t.Fatalf("net_up: %+v", up)
		}
		if len(h.events("target_up")) != 0 {
			t.Errorf("custom targets still down but target_up written: %+v", h.events("target_up"))
		}
		h.pingIs("10.0.0.9", "ok")
		h.step(60)
		tu := h.events("target_up")
		if len(tu) != 1 || tu[0].Obj != "10.0.0.9" || lshNum(tu[0].Detail["duration_s"]) != h.now-t1 {
			t.Errorf("target_up: %+v", tu)
		}
		_ = t0
		// only state changes are recorded
		h.step(60)
		h.step(60)
		if n := len(h.events("net_down", "net_up", "target_down", "target_up")); n != 5 {
			t.Errorf("%d connectivity events, want 5: %+v", n, h.events())
		}
	})
}

func TestAgentSingleLostProbeIsNothing(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.withPing()
		h.setConf("internet_targets=1.1.1.1\nsys_interval_s=3600\n")
		h.agent()
		h.pingIs("1.1.1.1", "timeout")
		h.step(60)
		h.pingIs("1.1.1.1", "ok")
		h.step(60)
		h.pingIs("1.1.1.1", "timeout")
		h.step(60)
		h.pingIs("1.1.1.1", "ok")
		h.step(60)
		if n := len(h.events("net_down", "net_up")); n != 0 {
			t.Errorf("isolated failures became events: %+v", h.events())
		}
	})
}

func TestAgentNetIntervalThrottle(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.withPing()
		h.setConf("internet_targets=1.1.1.1\nnet_interval_s=120\nsys_interval_s=3600\n")
		h.agent()
		h.step(60) // not due
		h.step(60) // due
		h.step(60) // not due
		if n := len(h.pingLog()); n != 2 {
			t.Errorf("%d probes in 4 runs with net_interval_s=120, want 2: %v", n, h.pingLog())
		}
	})
}

func TestAgentNoProbeToolOnce(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setConf("internet_targets=1.1.1.1\nsys_interval_s=3600\n")
		h.agent()
		h.step(60)
		h.step(60)
		m := h.events("net_tool_missing")
		if len(m) != 1 || m[0].Level != "warn" || m[0].Detail["missing"] != "ping nc curl wget" {
			t.Fatalf("net_tool_missing: %+v", h.events())
		}
		if len(h.events("net_down")) != 0 {
			t.Errorf("an outage without any probe tool: %+v", h.events())
		}
		// a tool appears and later disappears: the lshEvent is written again
		h.withPing()
		h.step(60)
		os.Remove(filepath.Join(h.bin, "ping"))
		h.step(60)
		if n := len(h.events("net_tool_missing")); n != 2 {
			t.Errorf("net_tool_missing after the tool vanished again: %d", n)
		}
		if m := h.events("net_tool_missing")[1]; m.Detail["missing"] != "ping nc curl wget" {
			t.Errorf("%+v", m)
		}
	})
}

// A ping that is not allowed (no CAP_NET_RAW) is not a failed probe: the next tool is used.
func TestAgentFallsBackToOtherTools(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setConf("internet_targets=1.1.1.1 8.8.8.8\nsys_interval_s=3600\n")
		h.withPing()
		h.pingIs("1.1.1.1", "noperm")
		h.pingIs("8.8.8.8", "noperm")
		h.fakeCmd("nc", lshFakeNC)
		h.write(filepath.Join(h.fake, "nc.1.1.1.1"), "refused")
		h.write(filepath.Join(h.fake, "nc.8.8.8.8"), "refused")
		h.agent()
		h.step(60)
		d := h.events("net_down")
		if len(d) != 1 || d[0].Detail["tool"] != "ping nc" && d[0].Detail["tool"] != "nc" {
			t.Fatalf("outage over nc: %+v", h.events())
		}
		if r := d[0].Detail["targets"].(map[string]any)["1.1.1.1"]; r != "refused" {
			t.Errorf("reason %v", r)
		}
		h.write(filepath.Join(h.fake, "nc.1.1.1.1"), "ok")
		h.step(60)
		if len(h.events("net_up")) != 1 {
			t.Errorf("no net_up over nc: %+v", h.events())
		}
		// curl only
		os.Remove(filepath.Join(h.bin, "ping"))
		os.Remove(filepath.Join(h.bin, "nc"))
		h.fakeCmd("curl", lshFakeCurl)
		h.write(filepath.Join(h.fake, "curl.1.1.1.1"), "28")
		h.write(filepath.Join(h.fake, "curl.8.8.8.8"), "6")
		h.step(60)
		h.step(60)
		d = h.events("net_down")
		if len(d) != 2 {
			t.Fatalf("outage over curl: %+v", h.events())
		}
		tg := d[1].Detail["targets"].(map[string]any)
		if tg["1.1.1.1"] != "timeout" || tg["8.8.8.8"] != "dns_fail" {
			t.Errorf("curl reasons %v", tg)
		}
	})
}

// Everything in agent.conf is data: nothing is executed, bad values are ignored, targets cannot be options.
func TestAgentConfigIsFilteredNotExecuted(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.withPing()
		marker := filepath.Join(h.dir, "PWNED")
		h.setConf("# comment\ninternet_targets=1.1.1.1; touch " + marker + "\n" +
			"custom_targets=$(touch " + marker + ") `touch " + marker + "`\n" +
			"th_cpu=abc\nsys_interval_s=3600\nnot_a_key=1\nroute_targets=-oProxy=x\n")
		h.agent()
		h.step(60)
		if _, err := os.Stat(marker); err == nil {
			t.Fatal("the configuration was executed")
		}
		// the broken internet_targets line falls back to the default targets, the broken custom line to none
		got := map[string]bool{}
		for _, p := range h.pingLog() {
			got[p] = true
		}
		for _, want := range []string{"1.1.1.1", "8.8.8.8", "223.5.5.5"} {
			if !got[want] {
				t.Errorf("default target %s not probed: %v", want, h.pingLog())
			}
		}
		for p := range got {
			if strings.ContainsAny(p, ";$`") {
				t.Errorf("a bad value reached a command: %q", p)
			}
		}
		// option-like targets are dropped, a good one next to them stays
		os.Remove(filepath.Join(h.fake, "ping.log"))
		h.setConf("internet_targets=\ncustom_targets=-c1 good.example --help\nsys_interval_s=3600\n")
		h.step(60)
		if got := h.pingLog(); fmt.Sprint(got) != "[good.example]" {
			t.Errorf("probed %v", got)
		}
		// CRLF files and several keys on one line work
		os.Remove(filepath.Join(h.fake, "ping.log"))
		h.setConf("internet_targets=9.9.9.9\r\ncustom_targets=   th_cpu=70  th_mem=80\r\nsys_interval_s=3600\r\n")
		h.step(60)
		if got := h.pingLog(); fmt.Sprint(got) != "[9.9.9.9]" {
			t.Errorf("probed %v", got)
		}
	})
}

func TestAgentCleanKeepsHeaders(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setConf("internet_targets=\n")
		h.agent() // creates the files with their headers
		before := map[string]int{}
		for _, f := range []string{"traffic.tsv", "sys.tsv", "sys-hour.tsv", "events.tsv"} {
			before[f] = len(h.header(f))
		}
		day := int64(86400)
		old400, old15, recent := h.now-401*day, h.now-15*day, h.now-day
		appendTo := func(f string, rows ...string) {
			fh, err := os.OpenFile(filepath.Join(h.data, f), os.O_APPEND|os.O_WRONLY, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			defer fh.Close()
			for _, r := range rows {
				fh.WriteString(r + "\n")
			}
		}
		appendTo("traffic.tsv", fmt.Sprintf("%d\teth0\t1\t1", old400), fmt.Sprintf("%d\teth0\t2\t2", recent))
		appendTo("sys-hour.tsv", fmt.Sprintf("%d\t1.0\t2.0\t3.0\t4.0", old400), fmt.Sprintf("%d\t1.0\t2.0\t3.0\t4.0", recent))
		appendTo("sys.tsv", fmt.Sprintf("%d\t1.0\t0.1\t3.0\t4.0", old15), fmt.Sprintf("%d\t1.0\t0.1\t3.0\t4.0", recent))
		appendTo("events.tsv", fmt.Sprintf("%d\tboot\t-\tinfo\told\t{}", old400), fmt.Sprintf("%d\tboot\t-\tinfo\trecent\t{}", recent))
		h.now += day // the next day: the daily clean-up runs
		h.agent()
		if rows := h.lines("traffic.tsv"); len(rows) != 1 || rows[0][2] != "2" {
			t.Errorf("traffic.tsv: %v", rows)
		}
		for _, r := range h.lines("sys-hour.tsv") {
			if r[0] == strconv.FormatInt(old400, 10) {
				t.Errorf("sys-hour.tsv still has the 401-day-old row")
			}
		}
		if rows := h.lines("sys-hour.tsv"); len(rows) < 1 || rows[0][2] != "2.0" {
			t.Errorf("sys-hour.tsv lost the recent row: %v", rows)
		}
		for _, r := range h.lines("sys.tsv") {
			if r[0] == strconv.FormatInt(old15, 10) {
				t.Errorf("sys.tsv still has the 15-day-old row")
			}
		}
		for _, e := range h.events() {
			if e.Summary == "old" {
				t.Errorf("events.tsv still has the 401-day-old row")
			}
		}
		if len(h.events("boot")) != 1 {
			t.Errorf("recent lshEvent lost: %+v", h.events())
		}
		for f, n := range before {
			if got := len(h.header(f)); got != n || n < 5 {
				t.Errorf("%s: header has %d lines after the clean-up, was %d", f, got, n)
			}
		}
		leftovers, _ := filepath.Glob(filepath.Join(h.data, "*.tmp"))
		if len(leftovers) != 0 {
			t.Errorf("temporary files left: %v", leftovers)
		}
	})
}

// The wording of the headers follows the scheduler recorded in meta.
func TestAgentHeaderNamesTheScheduler(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.write(filepath.Join(h.data, "meta"), "fmt=2\nversion=2\ninstall_id=abc\ninstalled_at=1\nscheduler=cron\n")
		h.setConf("internet_targets=\n")
		h.agent()
		j := strings.Join(h.header("events.tsv"), "\n")
		if !strings.Contains(j, "cron") || strings.Contains(j, "vpsmaster-agent.timer（") {
			t.Errorf("cron header:\n%s", j)
		}
		ev := h.events("agent_start")
		if len(ev) != 1 || ev[0].Detail["scheduler"] != "cron" {
			t.Errorf("agent_start: %+v", ev)
		}
	})
}

func TestAgentLockPreventsOverlap(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setConf("internet_targets=\n")
		os.MkdirAll(h.run, 0o755)
		h.write(filepath.Join(h.run, "agent.lock"), strconv.FormatInt(h.now-5, 10)+"\n")
		h.agent()
		if _, err := os.Stat(filepath.Join(h.data, "sys.tsv")); err == nil {
			t.Error("ran while a fresh lock was held")
		}
		h.write(filepath.Join(h.run, "agent.lock"), strconv.FormatInt(h.now-500, 10)+"\n")
		h.agent()
		if len(h.lines("sys.tsv")) != 1 {
			t.Error("a stale lock was not ignored")
		}
		if _, err := os.Stat(filepath.Join(h.run, "agent.lock")); err == nil {
			t.Error("lock left behind")
		}
	})
}

// ---------------------------------------------------------------- agent-read.sh

func TestReadNotInstalled(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		out, _ := h.command("agent-read.sh").CombinedOutput()
		r := lshParseRead(t, string(out))
		if r["installed"] != false || r["kind"] != "agent" || lshNum(r["v"]) != 1 || len(r) != 3 {
			t.Errorf("%v", r)
		}
	})
}

func TestReadCursorsAndTruncation(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.write(filepath.Join(h.data, "meta"), "# comment\nfmt=2\nversion=2\ninstall_id=3f9a0c1d2e3f4a5b\ninstalled_at=1763000000\nscheduler=systemd\n")
		h.setConf("internet_targets=\nsys_interval_s=60\n")
		h.agent()
		for i := 0; i < 5; i++ {
			h.step(60)
		}
		// extra hand-made rows: a replaced traffic row, an out-of-order (back-dated) lshEvent, junk lines
		app := func(f, text string) {
			fh, _ := os.OpenFile(filepath.Join(h.data, f), os.O_APPEND|os.O_WRONLY, 0o644)
			fh.WriteString(text)
			fh.Close()
		}
		app("traffic.tsv", "1763000400\teth0\t10\t20\n1763004000\teth0\t30\t40\n1763000400\teth0\t11\t21\n")
		app("events.tsv", "1763100000\tnet_up\tinternet\tinfo\tback\t{\"started\":1763099000,\"duration_s\":1000}\n1763099000\tnet_down\tinternet\tcritical\tdown\t{\"started\":1763099000}\ngarbage line\n1763099500\tx\ty\tz\tbroken detail\tnot json\n")
		app("sys.tsv", "not\ta\trow\n")
		out, err := h.command("agent-read.sh").CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		r := lshParseRead(t, string(out))
		if r["installed"] != true || r["install_id"] != "3f9a0c1d2e3f4a5b" || lshNum(r["fmt"]) != 2 || lshNum(r["version"]) != 2 || r["scheduler"] != "systemd" || lshNum(r["installed_at"]) != 1763000000 {
			t.Errorf("meta part: %v", r)
		}
		if lshNum(r["now"]) <= 0 || lshNum(r["last_sample"]) != h.now {
			t.Errorf("now/last_sample: %v %v", r["now"], r["last_sample"])
		}
		tr := r["traffic"].([]any)
		if len(tr) != 2 || lshNum(tr[0].([]any)[2]) != 11 || lshNum(tr[1].([]any)[0]) != 1763004000 {
			t.Errorf("traffic (the later row replaces the earlier): %v", tr)
		}
		evs := r["events"].([]any)
		// agent_start, then the hand-made ones in time order (the back-dated net_down comes before net_up);
		// the row with a broken detail reads as {}
		if len(evs) != 4 {
			t.Fatalf("events: %v", evs)
		}
		if evs[1].([]any)[1] != "net_down" || evs[2].([]any)[1] != "x" || evs[3].([]any)[1] != "net_up" {
			t.Errorf("events not in time order: %v", evs)
		}
		if d, ok := evs[2].([]any)[5].(map[string]any); !ok || len(d) != 0 {
			t.Errorf("broken detail: %v", evs[2])
		}
		if len(r["sys"].([]any)) != 6 {
			t.Errorf("sys: %v", r["sys"])
		}
		if r["truncated"] != false {
			t.Errorf("truncated")
		}
		// cursors: rows at or after the cursor
		out, _ = h.command("agent-read.sh", "SINCE_TRAFFIC=1763004000", "SINCE_SYS="+strconv.FormatInt(h.now, 10), "SINCE_EVENT=1763099500").CombinedOutput()
		r = lshParseRead(t, string(out))
		if len(r["traffic"].([]any)) != 1 || len(r["sys"].([]any)) != 1 || len(r["events"].([]any)) != 2 {
			t.Errorf("with cursors: traffic %v sys %v events %v", r["traffic"], r["sys"], r["events"])
		}
		// LIMIT: the oldest rows come first, truncated tells the app to read again with a newer cursor
		out, _ = h.command("agent-read.sh", "LIMIT=2").CombinedOutput()
		r = lshParseRead(t, string(out))
		if r["truncated"] != true || len(r["sys"].([]any)) != 2 || len(r["events"].([]any)) != 2 {
			t.Errorf("LIMIT=2: %v", r)
		}
		last := lshNum(r["sys"].([]any)[1].([]any)[0])
		out, _ = h.command("agent-read.sh", "LIMIT=2", "SINCE_SYS="+strconv.FormatInt(last+1, 10)).CombinedOutput()
		r = lshParseRead(t, string(out))
		if len(r["sys"].([]any)) != 2 || lshNum(r["sys"].([]any)[0].([]any)[0]) <= last {
			t.Errorf("continuing after the cursor: %v", r["sys"])
		}
		// nonsense arguments are ignored, not executed
		out, _ = h.command("agent-read.sh", "LIMIT=$(touch "+filepath.Join(h.dir, "X")+")", "SINCE_EVENT=abc").CombinedOutput()
		r = lshParseRead(t, string(out))
		if _, err := os.Stat(filepath.Join(h.dir, "X")); err == nil {
			t.Error("an argument was executed")
		}
		if len(r["events"].([]any)) != 4 {
			t.Errorf("bad cursor: %v", r["events"])
		}
	})
}

// ---------------------------------------------------------------- sysinfo.sh

func TestSysinfoAgentField(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		for _, tool := range []string{"hostname", "wc", "uname", "head", "grep", "sed", "cat", "awk", "tr"} {
			if p, err := exec.LookPath(tool); err == nil {
				os.Symlink(p, filepath.Join(h.dir, "base", tool))
			}
		}
		run := func() map[string]any {
			c := exec.Command(h.sh, filepath.Join(lshScriptDir(), "sysinfo.sh"))
			c.Env = h.env
			out, err := c.CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			return lshParseRead(t, string(out))
		}
		r := run()
		a, _ := r["agent"].(map[string]any)
		if a == nil || a["installed"] != false {
			t.Errorf("agent field when not installed: %v", r["agent"])
		}
		h.write(filepath.Join(h.data, "meta"), "fmt=2\nversion=2\ninstall_id=abc\ninstalled_at=1\nscheduler=cron\n")
		r = run()
		a, _ = r["agent"].(map[string]any)
		if a["installed"] != true || lshNum(a["version"]) != 2 || lshNum(a["fmt"]) != 2 {
			t.Errorf("agent field when installed: %v", r["agent"])
		}
		if r["kind"] != "sysinfo" || r["os"] == nil {
			t.Errorf("the rest of sysinfo: %v", r)
		}
	})
}

// ---------------------------------------------------------------- the files themselves

// The scripts the installer pastes into a template must not contain `{{`: the renderer would take it for a placeholder.
func TestAgentScriptsHaveNoPlaceholders(t *testing.T) {
	for _, f := range []string{"agent.sh", "agent-route.sh", "agent-read.sh"} {
		b, err := os.ReadFile(filepath.Join(lshScriptDir(), f))
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, bad := range []string{"{{", "VPSM_EOF"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s contains %q", f, bad)
			}
		}
		if !strings.HasPrefix(s, "#!/bin/sh\n") {
			t.Errorf("%s: no shebang", f)
		}
		for _, want := range []string{"为什么有它", "Why:", "Run by", "Writes", "Network", "Remove"} {
			if f != "agent-read.sh" && !strings.Contains(s, want) {
				t.Errorf("%s: self-description lacks %q", f, want)
			}
		}
		for _, bad := range []string{"eval ", "source ", "\n. /"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s uses %q", f, bad)
			}
		}
		if out, err := exec.Command("sh", "-n", filepath.Join(lshScriptDir(), f)).CombinedOutput(); err != nil {
			t.Errorf("%s: sh -n: %s", f, out)
		}
		if out, err := exec.Command("bash", "--posix", "-n", filepath.Join(lshScriptDir(), f)).CombinedOutput(); err != nil {
			t.Logf("%s: bash --posix -n: %s", f, out)
		}
	}
}
