package nettest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/share"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/shared"
)

func jsonl(t *testing.T, name string, each func(raw []byte)) int {
	t.Helper()
	b, err := shared.TestData.ReadFile("testdata/tests/" + name)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		each(append([]byte(nil), sc.Bytes()...))
		n++
	}
	return n
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestRouteVectors(t *testing.T) {
	kinds := map[string]int{}
	n := jsonl(t, "route-cases.jsonl", func(raw []byte) {
		var v struct {
			Kind    string   `json:"kind"`
			Name    string   `json:"name"`
			Tool    string   `json:"tool"`
			File    string   `json:"file"`
			Hops    []Hop    `json:"hops"`
			ASNs    []string `json:"asns"`
			Carrier string   `json:"carrier"`
			Label   string   `json:"label"`
			Verdict string   `json:"verdict"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		kinds[v.Kind]++
		t.Run(v.Kind+"/"+v.Name, func(t *testing.T) {
			switch v.Kind {
			case "parse":
				text, err := shared.TestData.ReadFile("testdata/tests/" + v.File)
				if err != nil {
					t.Fatal(err)
				}
				hops, err := ParseRoute(v.Tool, string(text))
				if err != nil {
					t.Fatal(err)
				}
				if len(hops) != len(v.Hops) {
					t.Fatalf("%d hops, want %d: %+v", len(hops), len(v.Hops), hops)
				}
				for i, w := range v.Hops {
					g := hops[i]
					if g.N != w.N || g.IP != w.IP || g.ASN != w.ASN || g.Tag != w.Tag || g.Loc != w.Loc || !near(g.RTTms, w.RTTms) || !near(g.LossPct, w.LossPct) {
						t.Errorf("hop %d = %+v want %+v", i, g, w)
					}
				}
				if got := Verdict(hops); got != v.Verdict {
					t.Errorf("verdict %q want %q", got, v.Verdict)
				}
			case "verdict":
				var hops []Hop
				for i, a := range v.ASNs {
					hops = append(hops, Hop{N: i + 1, IP: "198.51.100.1", ASN: a})
				}
				if got := Verdict(hops); got != v.Verdict {
					t.Errorf("verdict %q want %q", got, v.Verdict)
				}
			case "verdict_hops": // hops with their reply times: the edge hand-over and the line label need them
				if got := Verdict(v.Hops); got != v.Verdict {
					t.Errorf("verdict %q want %q", got, v.Verdict)
				}
				if got := RouteLabel(v.Carrier, v.Hops); got != v.Label {
					t.Errorf("label %q want %q", got, v.Label)
				}
			default:
				t.Fatalf("kind %q", v.Kind)
			}
		})
	})
	if n < 25 || kinds["parse"] < 10 || kinds["verdict"] < 15 || kinds["verdict_hops"] < 5 {
		t.Fatalf("too few route vectors: %d %v", n, kinds)
	}
}

func TestLatencyVectors(t *testing.T) {
	n := jsonl(t, "latency-cases.jsonl", func(raw []byte) {
		var v struct {
			Name   string     `json:"name"`
			RTTs   []*float64 `json:"rtts"`
			Expect Latency    `json:"expect"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		in := make([]float64, len(v.RTTs))
		for i, r := range v.RTTs {
			if r == nil {
				in[i] = -1
			} else {
				in[i] = *r
			}
		}
		got, w := LatencyStats(in), v.Expect
		if got.Sent != w.Sent || got.Recv != w.Recv || got.Lost != w.Lost || !near(got.Min, w.Min) || !near(got.Avg, w.Avg) || !near(got.Max, w.Max) || !near(got.Jitter, w.Jitter) {
			t.Errorf("%s: %+v want %+v", v.Name, got, w)
		}
	})
	if n < 10 {
		t.Fatalf("only %d latency vectors", n)
	}
}

func TestBenchVectors(t *testing.T) {
	n := jsonl(t, "bench-cases.jsonl", func(raw []byte) {
		var v struct {
			Name   string      `json:"name"`
			Output string      `json:"output"`
			Expect BenchReport `json:"expect"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		b, err := ParseBench([]byte(v.Output))
		if err != nil {
			t.Fatalf("%s: %v", v.Name, err)
		}
		if got := b.Report(); got != v.Expect {
			t.Errorf("%s: %+v want %+v", v.Name, got, v.Expect)
		}
	})
	if n < 5 {
		t.Fatalf("only %d bench vectors", n)
	}
}

func TestRulesFilesLoad(t *testing.T) {
	if len(DefaultRouteTargets()) < 6 {
		t.Fatal("route targets")
	}
	carriers := map[string]bool{}
	for _, r := range DefaultRouteTargets() {
		if !ValidTarget(r.Host) || r.Name == "" {
			t.Errorf("bad target %+v", r)
		}
		carriers[r.Carrier] = true
	}
	if !carriers["ct"] || !carriers["cu"] || !carriers["cm"] {
		t.Errorf("carriers %v", carriers)
	}
	sp, secs := DefaultSpeedTargets()
	if len(sp) == 0 || secs != 10 {
		t.Fatalf("speed targets %v %d", sp, secs)
	}
	for _, s := range sp {
		if !ValidSpeedURL(s.URL) || s.MaxMB < 1 {
			t.Errorf("bad speed target %+v", s)
		}
	}
	if tg, ok := LookupASN(4809); !ok || tg.Tag != "CN2" || tg.Role != "premium" {
		t.Errorf("AS4809 = %+v", tg)
	}
}

func TestIsPrivateIP(t *testing.T) {
	for ip, want := range map[string]bool{"10.1.2.3": true, "172.16.0.1": true, "172.31.255.1": true, "172.32.0.1": false, "192.168.1.1": true,
		"100.64.0.1": true, "100.127.1.1": true, "100.128.0.1": false, "127.0.0.1": true, "169.254.1.1": true, "8.8.8.8": false, "59.43.1.1": false,
		"fd00::1": true, "fe80::1": true, "::1": true, "2001:db8::1": false} {
		if got := IsPrivateIP(ip); got != want {
			t.Errorf("IsPrivateIP(%s) = %v", ip, got)
		}
	}
}

func TestRunLatencyLocal(t *testing.T) {
	oldI, oldT := probeInterval, probeTimeout
	probeInterval, probeTimeout = time.Millisecond, 200*time.Millisecond
	defer func() { probeInterval, probeTimeout = oldI, oldT }()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback listener")
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	var probes int
	l, err := RunLatencyProgress(context.Background(), "127.0.0.1", port, 8, func(p Probe) {
		probes++
		if p.Of != 8 || p.MS < 0 {
			t.Errorf("probe %+v", p)
		}
	})
	if err != nil || l.Sent != 8 || l.Recv != 8 || l.Lost != 0 || l.Max > 200 || probes != 8 {
		t.Fatalf("latency %+v %v probes=%d", l, err, probes)
	}
	// closed port: everything is lost
	ln.Close()
	l, err = RunLatency(context.Background(), "127.0.0.1", port, 3)
	if err != nil || l.Sent != 3 || l.Lost != 3 || l.Recv != 0 {
		t.Fatalf("closed port: %+v %v", l, err)
	}
	// cancellation returns the partial statistics promptly
	probeInterval = 50 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	l, err = RunLatency(ctx, "127.0.0.1", port, 100)
	if err == nil || time.Since(start) > 2*time.Second || l.Sent >= 100 {
		t.Fatalf("cancel: %+v %v after %v", l, err, time.Since(start))
	}
}

// localRunner runs a script with the local POSIX shell: only used with loopback targets and temp directories.
func localRunner(t *testing.T) remote.Runner {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	return func(ctx context.Context, sc remote.Script, onOutput func([]byte)) ([]byte, int, error) {
		cmd := exec.CommandContext(ctx, "sh", "-c", sc.Command)
		cmd.Stdin = bytes.NewReader(sc.Stdin)
		var out bytes.Buffer
		if onOutput != nil {
			cmd.Stdout = writeFunc(func(p []byte) { out.Write(p); onOutput(p) })
		} else {
			cmd.Stdout = &out
		}
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code, err = ee.ExitCode(), nil
		}
		return out.Bytes(), code, err
	}
}

type writeFunc func([]byte)

func (f writeFunc) Write(p []byte) (int, error) { f(append([]byte(nil), p...)); return len(p), nil }

func TestRunRouteLocalScript(t *testing.T) {
	// route.sh also runs a nexttrace kept in ~/.vpsmaster/bin by an earlier run with ALLOW_DOWNLOAD=2: with another
	// home, what this machine happens to have kept cannot decide the test.
	t.Setenv("HOME", t.TempDir())
	run := localRunner(t)
	if _, err := exec.LookPath("traceroute"); err != nil {
		if _, err := exec.LookPath("tracepath"); err != nil {
			t.Skip("no route tool on this machine")
		}
	}
	r, err := RunRoute(context.Background(), run, remote.Linux, "127.0.0.1", false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Tool == "none" || len(r.Hops) == 0 || r.Hops[0].IP != "127.0.0.1" || !r.Hops[0].Private() || r.Verdict == "" || r.Private == 0 {
		t.Fatalf("route %+v", r)
	}
	if _, err := RunRoute(context.Background(), run, remote.Linux, "-oProxyCommand=x", false); err == nil {
		t.Fatal("option-looking target accepted")
	}
	if _, err := RunRoute(context.Background(), run, remote.Linux, "a b;rm", false); err == nil {
		t.Fatal("target with shell characters accepted")
	}
}

func TestRunSpeedLocalScript(t *testing.T) {
	run := localRunner(t)
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	srv, stop := slowServer(t, "127.0.0.1:0", 4<<20)
	defer stop()
	var prog []float64
	s, err := RunSpeed(context.Background(), run, remote.Linux, "http://"+srv+"/f", 3, 100, func(m float64) { prog = append(prog, m) })
	if err != nil {
		t.Fatal(err)
	}
	// ~4 MB/s = 32 Mbit/s, generous bounds: this checks plumbing, not the network
	if s.Seconds < 2 || len(s.Samples) < 2 || len(prog) < 2 || s.Mbps < 10 || s.Mbps > 80 || s.Bytes < 6<<20 {
		t.Fatalf("speed %+v progress %v", s, prog)
	}
	// max_mb stops the download early
	s, err = RunSpeed(context.Background(), run, remote.Linux, "http://"+srv+"/f", 10, 1, nil)
	if err != nil || s.Bytes > 4<<20 || s.Seconds > 3 {
		t.Fatalf("max_mb: %+v %v", s, err)
	}
	// errors are reported, bad urls refused before running anything
	if _, err := RunSpeed(context.Background(), run, remote.Linux, "http://"+srv+"/missing", 3, 1, nil); err == nil {
		t.Fatal("404 should be an error")
	}
	if _, err := RunSpeed(context.Background(), run, remote.Linux, "ftp://x/y", 3, 1, nil); err == nil {
		t.Fatal("ftp url accepted")
	}
}

func TestRunBenchLocalScript(t *testing.T) {
	run := localRunner(t)
	if _, err := os.Stat("/proc/uptime"); err != nil {
		t.Skip("needs /proc")
	}
	var stages []string
	b, err := runBench(context.Background(), run, remote.Linux, func(s string) { stages = append(stages, s) }, 16, 16)
	if err != nil {
		t.Fatal(err)
	}
	if b.NCPU < 1 || b.CPUSingle == nil || *b.CPUSingle <= 0 || b.MemMBps == nil {
		t.Fatalf("bench %+v", b)
	}
	if want := []string{"cpu_single", "cpu_multi", "disk_seq_write", "disk_seq_read", "disk_4k", "mem"}; !reflect.DeepEqual(stages, want) && len(stages) < 5 {
		t.Fatalf("stages %v", stages)
	}
	if r := b.Report(); r.CPUSingle <= 0 || r.Disk4K == "" {
		t.Fatalf("report %+v", r)
	}
}

func TestCompare(t *testing.T) {
	old := json.RawMessage(`{"sent":20,"recv":19,"lost":1,"min":30,"avg":40,"max":55,"jitter":2}`)
	cur := json.RawMessage(`{"sent":20,"recv":20,"lost":0,"min":30,"avg":36,"max":50,"jitter":2}`)
	ch, err := Compare("latency", old, cur)
	if err != nil || len(ch) != 3 {
		t.Fatal(err, ch)
	}
	if c := ch[0]; c.Metric != "latency_avg" || c.Pct != -10 || c.Better != 1 || !c.HasPct {
		t.Errorf("avg %+v", c)
	}
	if c := ch[1]; c.Better != 0 || c.Pct != 0 {
		t.Errorf("jitter %+v", c)
	}
	if c := ch[2]; c.Better != 1 || c.HasPct && c.Pct != -100 {
		t.Errorf("lost %+v", c)
	}
	ch, _ = Compare("speed", json.RawMessage(`{"mbps":200}`), json.RawMessage(`{"mbps":250.5}`))
	if len(ch) != 1 || ch[0].Pct != 25.3 || ch[0].Better != 1 {
		t.Errorf("speed %+v", ch)
	}
	ch, _ = Compare("bench", json.RawMessage(`{"cpu_single":1000,"cpu_multi":null,"disk_4k_mbps":10}`), json.RawMessage(`{"cpu_single":900,"cpu_multi":5000,"disk_4k_mbps":20}`))
	if len(ch) != 2 || ch[0].Better != -1 || ch[1].Better != 1 {
		t.Errorf("bench %+v", ch)
	}
	ch, _ = Compare("route", json.RawMessage(`{"verdict":"a","hops":[{},{}]}`), json.RawMessage(`{"verdict":"b","hops":[{}]}`))
	if len(ch) != 1 || ch[0].Note == "" || ch[0].Better != 0 {
		t.Errorf("route %+v", ch)
	}
	if _, err := Compare("nope", old, cur); err == nil {
		t.Error("unknown kind accepted")
	}
	if c := change("x", "x", 0, 5, true); c.HasPct || c.Better != 1 {
		t.Errorf("from zero %+v", c)
	}
}

func TestServiceStoreHistoryAndReport(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveServer(ctx, store.Server{ID: "s1", Alias: "hk-cn2-gia", City: "香港", Provider: "DMIT", Host: "203.0.113.9", Username: "root", AuthType: "agent"}); err != nil {
		t.Fatal(err)
	}
	_ = st.SaveSysinfo(ctx, "s1", []byte(`{"v":1,"os":{"name":"Ubuntu 24.04"}}`))
	clock := time.Date(2026, 11, 12, 10, 14, 0, 0, time.FixedZone("CST", 8*3600))
	tt := &Tester{Store: st, Now: func() time.Time { return clock }}

	// fake runner serving canned script output
	routeOut := func(name, tool, file string) remote.Runner {
		return func(ctx context.Context, sc remote.Script, _ func([]byte)) ([]byte, int, error) {
			raw, _ := shared.TestData.ReadFile("testdata/tests/" + file)
			js, _ := json.Marshal(map[string]any{"v": 1, "kind": "route", "tool": tool, "target": "x", "raw": string(raw)})
			return []byte("__VPSM__" + string(js) + "\n"), 0, nil
		}
	}
	if _, err := tt.Route(ctx, "s1", routeOut("", "nexttrace", "route-nexttrace-ct-cn2gia.txt"), remote.Linux, "上海电信", "202.96.209.133", false); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute)
	if _, err := tt.Route(ctx, "s1", routeOut("", "mtr", "route-mtr-cu-9929.txt"), remote.Linux, "上海联通", "210.22.97.1", false); err != nil {
		t.Fatal(err)
	}
	benchRun := func(ctx context.Context, sc remote.Script, on func([]byte)) ([]byte, int, error) {
		return []byte(`__VPSM_PROG__{"stage":"mem"}` + "\n" + `__VPSM__{"v":1,"kind":"bench","ncpu":4,"cpu_algo":"sha256","cpu_single":1182.3,"cpu_multi":2214.4,"disk_seq_write_mbps":1230.4,"disk_seq_read_mbps":2210.9,"disk_4k_mbps":186.3,"disk_4k_iops":45900,"mem_mbps":10311.2}` + "\n"), 0, nil
	}
	if _, err := tt.Bench(ctx, "s1", benchRun, remote.Linux, nil); err != nil {
		t.Fatal(err)
	}
	speedRun := func(ctx context.Context, sc remote.Script, on func([]byte)) ([]byte, int, error) {
		return []byte(`__VPSM__{"v":1,"kind":"speed","url":"http://mirror.example/100mb.bin","bytes":50000000,"seconds":5,"mbps":80.0,"samples":[70.1,85.2]}` + "\n"), 0, nil
	}
	if _, err := tt.Speed(ctx, "s1", speedRun, remote.Linux, "示例镜像", "http://mirror.example/100mb.bin", 5, 100, nil); err != nil {
		t.Fatal(err)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	probeInterval = time.Millisecond
	defer func() { probeInterval = 100 * time.Millisecond }()
	if _, err := tt.Latency(ctx, "s1", "127.0.0.1", ln.Addr().(*net.TCPAddr).Port, 5, nil); err != nil {
		t.Fatal(err)
	}

	hist, err := tt.History(ctx, "s1", "", 10)
	if err != nil || len(hist) != 5 {
		t.Fatalf("history %d %v", len(hist), err)
	}
	if r, _ := tt.History(ctx, "s1", KindRoute, 10); len(r) != 2 || strings.Contains(r[0].JSON, `"raw"`) || !strings.Contains(r[0].JSON, "联通") {
		t.Fatalf("route history: %+v", r)
	}
	if got := SummaryLine(KindRoute, hist[len(hist)-1].JSON); !strings.Contains(got, "CN2 GIA") {
		t.Fatalf("summary %q", got)
	}

	rep, err := tt.BuildReport(ctx, "s1", clock.Location())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Server.Alias != "hk-cn2-gia" || rep.Server.OS != "Ubuntu 24.04" || rep.Server.IP != "203.0.113.9" || rep.Time != "2026-11-12 10:15（UTC+8）" {
		t.Fatalf("report head %+v", rep)
	}
	if rep.Latency == nil || rep.Latency.Sent != 5 || len(rep.Routes) != 2 || rep.Speed == nil || rep.Bench == nil {
		t.Fatalf("report %+v", rep)
	}
	if rep.Routes[0].Target != "上海电信" || !strings.Contains(rep.Routes[0].Verdict, "CN2 GIA") || rep.Routes[0].Hops[0].ASN != "私有地址" || rep.Routes[0].Hops[0].Location != "内网" {
		t.Fatalf("route 0 %+v", rep.Routes[0])
	}
	if rep.Routes[0].Hops[2].IP != "*" {
		t.Fatalf("timeout hop %+v", rep.Routes[0].Hops[2])
	}
	if rep.Bench.CPUSingle != 1182 || rep.Bench.Disk4K != "186 MB/s" || rep.Bench.DiskSeq != "1.2 GB/s" || rep.Bench.Time != "11/12" {
		t.Fatalf("bench %+v", rep.Bench)
	}
	if rep.Speed.Rows[0].Node != "示例镜像" || rep.Speed.Rows[0].Down != 80 {
		t.Fatalf("speed %+v", rep.Speed)
	}
	md := share.Test(rep, share.Options{Format: "md", Latency: true, Route: true, Speed: true, Bench: true, HideIP: true, HideLAN: true})
	if !strings.Contains(md, "## hk-cn2-gia 网络测试") || !strings.Contains(md, "回程走 CN2 GIA") || strings.Contains(md, "203.0.113.9") {
		t.Fatalf("rendered:\n%s", md)
	}

	// comparing needs two runs
	if _, ok, _ := tt.CompareLatest(ctx, "s1", KindBench); ok {
		t.Fatal("one result cannot be compared")
	}
	if _, err := tt.Bench(ctx, "s1", benchRun, remote.Linux, nil); err != nil {
		t.Fatal(err)
	}
	if ch, ok, err := tt.CompareLatest(ctx, "s1", KindBench); err != nil || !ok || len(ch) != 6 || ch[0].Pct != 0 {
		t.Fatalf("compare %+v %v %v", ch, ok, err)
	}
}

func TestSettingsTargets(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got := RouteTargets(ctx, st); len(got) != len(DefaultRouteTargets()) {
		t.Fatal("defaults expected")
	}
	mine := []RouteTarget{{ID: "x", Carrier: "ct", Name: "我的节点", Host: "192.0.2.7"}}
	if err := SaveRouteTargets(ctx, st, mine); err != nil {
		t.Fatal(err)
	}
	if got := RouteTargets(ctx, st); !reflect.DeepEqual(got, mine) {
		t.Fatalf("saved list %v", got)
	}
	_ = SaveRouteTargets(ctx, st, nil)
	if got := RouteTargets(ctx, st); len(got) != len(DefaultRouteTargets()) {
		t.Fatal("empty list should restore defaults")
	}
	if LatencyCount(ctx, st) != 20 {
		t.Fatal("default count")
	}
	_ = st.SetSetting(ctx, KeyLatencyCount, "500")
	if LatencyCount(ctx, st) != 200 {
		t.Fatal("count limit")
	}
	_ = SaveSpeedTargets(ctx, st, []SpeedTarget{{ID: "l", Name: "本机", URL: "http://127.0.0.1:1/f", MaxMB: 5}})
	if got := SpeedTargets(ctx, st); len(got) != 1 || got[0].MaxMB != 5 {
		t.Fatalf("speed targets %v", got)
	}
}

func TestEnrichASN(t *testing.T) {
	hops := []Hop{{N: 1, IP: "192.168.1.1", Tag: TagPrivate}, {N: 2, IP: "1.2.3.4"}, {N: 3}, {N: 4, IP: "5.6.7.8"}}
	look := func(_ context.Context, ip string) int {
		if ip == "1.2.3.4" {
			return 4134
		}
		return 0
	}
	if !EnrichASN(context.Background(), hops, look) {
		t.Fatal("nothing filled")
	}
	if hops[1].ASN != "AS4134" || hops[0].ASN != "" || hops[2].ASN != "" || hops[3].ASN != "" {
		t.Fatalf("%+v", hops)
	}
	// hops that already have an AS number are left alone (the tool printed them)
	if EnrichASN(context.Background(), hops, func(context.Context, string) int { t.Fatal("looked up"); return 0 }) {
		t.Fatal("enriched twice")
	}
}

// A sample is ten connects: all answered by a listener, and all lost for a port nobody listens on, the latter fast.
func TestSampleLatency(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	start := time.Now()
	l := SampleLatency(context.Background(), "127.0.0.1", port, 0)
	if l.Sent != SampleProbes || l.Recv != SampleProbes || l.Lost != 0 || l.Avg <= 0 {
		t.Fatalf("a listening port: %+v", l)
	}
	if d := time.Since(start); d < 2*time.Second || d > 4*time.Second {
		t.Errorf("ten connects 250 ms apart take about 2.5 s, took %v", d)
	}
	ln.Close()
	l = SampleLatency(context.Background(), "127.0.0.1", port, 4)
	if l.Sent != 4 || l.Recv != 0 || l.Lost != 4 || l.Avg != 0 {
		t.Errorf("nobody listening: %+v", l)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if l := SampleLatency(ctx, "127.0.0.1", port, 3); l.Recv != 0 {
		t.Errorf("a cancelled sample answers nothing: %+v", l)
	}
}

// A nexttrace that dies from a signal ("Bus error") traced nothing: the script must go on to the next tool and not
// report the crash message as a route (a copy in the PATH, or one kept in ~/.vpsmaster/bin).
func TestRunRouteSkipsCrashingNexttrace(t *testing.T) {
	if _, err := exec.LookPath("traceroute"); err != nil {
		if _, err := exec.LookPath("tracepath"); err != nil {
			t.Skip("no route tool on this machine")
		}
	}
	crash := "#!/bin/sh\nkill -s BUS $$\n"
	t.Run("in the PATH", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "nexttrace"), []byte(crash), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		r, err := RunRoute(context.Background(), localRunner(t), remote.Linux, "127.0.0.1", false)
		if err != nil {
			t.Fatal(err)
		}
		if r.Tool == "nexttrace" || r.Tool == "none" || len(r.Hops) == 0 {
			t.Fatalf("the crash was reported as the route: %+v", r)
		}
	})
	t.Run("kept copy", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		keep := filepath.Join(home, ".vpsmaster", "bin")
		if err := os.MkdirAll(keep, 0o755); err != nil {
			t.Fatal(err)
		}
		kept := filepath.Join(keep, "nexttrace")
		if err := os.WriteFile(kept, []byte(crash), 0o755); err != nil {
			t.Fatal(err)
		}
		r, err := RunRoute(context.Background(), localRunner(t), remote.Linux, "127.0.0.1", false)
		if err != nil {
			t.Fatal(err)
		}
		if r.Tool == "nexttrace" || r.Tool == "none" || len(r.Hops) == 0 {
			t.Fatalf("the crash was reported as the route: %+v", r)
		}
		if got, err := os.ReadFile(kept); err != nil || string(got) != crash {
			t.Fatalf("the broken kept copy must be preserved unchanged: err=%v", err)
		}
	})
}
