package nettest

// Real-host QA harness (key auth via VPSM_QA_KEY). Skipped unless VPSM_QA_HOST is set.
// One SSH connection is reused for the whole test run.

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

type qaKeys struct {
	mu sync.Mutex
	m  map[string]string
}

func (k *qaKeys) Known(id string) string { k.mu.Lock(); defer k.mu.Unlock(); return k.m[id] }
func (k *qaKeys) Trust(id, _, fp string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.m[id] = fp
	return true
}

func qaRunner(t *testing.T) (remote.Runner, func()) {
	host := os.Getenv("VPSM_QA_HOST")
	if host == "" {
		t.Skip("VPSM_QA_HOST not set")
	}
	kb, err := os.ReadFile(os.Getenv("VPSM_QA_KEY"))
	if err != nil {
		t.Fatal(err)
	}
	pool := sshx.NewPool(&qaKeys{m: map[string]string{}})
	tg := sshx.Target{ID: "qa", Host: host, Port: 22, User: "root", Auth: sshx.AuthKey, Key: kb}
	run := func(ctx context.Context, sc remote.Script, on func([]byte)) ([]byte, int, error) {
		r, err := pool.Exec(ctx, tg, sc.Command, sc.Stdin, on)
		return r.Stdout, r.ExitCode, err
	}
	return run, pool.Close
}

// VPSM_QA_SCRIPTS=file1,file2 : run each file with `sh -s` and print stdout/stderr-free output.
func TestQAScripts(t *testing.T) {
	list := os.Getenv("VPSM_QA_SCRIPTS")
	if list == "" {
		t.Skip("VPSM_QA_SCRIPTS not set")
	}
	run, closeFn := qaRunner(t)
	defer closeFn()
	for _, f := range strings.Split(list, ",") {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		out, code, err := run(context.Background(), remote.Script{Command: "sh -s", Stdin: b}, nil)
		fmt.Printf("===== %s (exit %d, err %v, %.1fs)\n%s\n", f, code, err, time.Since(start).Seconds(), out)
	}
}

// VPSM_QA_MEDIA=4|6 : run all media probes with live timing; VPSM_QA_OUTDIR receives raw script output.
func TestQAMedia(t *testing.T) {
	v := os.Getenv("VPSM_QA_MEDIA")
	if v == "" {
		t.Skip("VPSM_QA_MEDIA not set")
	}
	ipv, _ := strconv.Atoi(v)
	run, closeFn := qaRunner(t)
	defer closeFn()
	start := time.Now()
	var firstChunk time.Duration
	var chunks int
	wrapped := func(ctx context.Context, sc remote.Script, on func([]byte)) ([]byte, int, error) {
		out, code, err := run(ctx, sc, func(b []byte) {
			if chunks == 0 {
				firstChunk = time.Since(start)
			}
			chunks++
			on(b)
		})
		if dir := os.Getenv("VPSM_QA_OUTDIR"); dir != "" {
			os.WriteFile(fmt.Sprintf("%s/media-raw-v%d.txt", dir, ipv), out, 0o600)
		}
		return out, code, err
	}
	ctx := context.Background()
	if os.Getenv("VPSM_QA_CANCEL") != "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		time.AfterFunc(6*time.Second, cancel)
		inner := wrapped
		wrapped = func(c context.Context, sc remote.Script, on func([]byte)) ([]byte, int, error) {
			sc.Command = "mkdir -p /tmp/vpsm-qa-net; export TMPDIR=/tmp/vpsm-qa-net; " + sc.Command
			return inner(c, sc, on)
		}
	}
	res, err := RunMedia(ctx, wrapped, remote.Linux, MediaOptions{IPVersion: ipv, OnItem: func(it MediaItem, d, n int) {
		fmt.Printf("[%5.1fs] %d/%d %-16s %-9s %-4s %s\n", time.Since(start).Seconds(), d, n, it.ID, it.Status, it.Region, it.Detail)
	}})
	fmt.Printf("err=%v ip=%s notes=%v chunks=%d firstChunk=%.1fs total=%.1fs\n", err, res.IP, res.Notes, chunks, firstChunk.Seconds(), time.Since(start).Seconds())
	for _, it := range res.Items {
		if it.Diag != "" {
			fmt.Printf("--- Diag %s\n%s\n", it.ID, it.Diag)
		}
	}
}

// VPSM_QA_REPIP=<ip> : run the reputation check from this machine and print every source.
func TestQARep(t *testing.T) {
	ip := os.Getenv("VPSM_QA_REPIP")
	if ip == "" {
		t.Skip("VPSM_QA_REPIP not set")
	}
	a, err := ParsePublicIP(ip)
	if err != nil {
		t.Fatal(err)
	}
	env := &RepEnv{Force: true}
	r := env.Check(context.Background(), a)
	fmt.Printf("score=%d level=%s nature=%s (%s) kind=%s\nASN=%s org=%q country=%s city=%s flags=%v\n", r.Score, r.Level, r.Nature, r.NatureLabel, r.Kind, r.ASN, r.Org, r.Country, r.City, r.Flags)
	for _, s := range r.Sources {
		sc := "-"
		if s.Score != nil {
			sc = strconv.Itoa(*s.Score)
		}
		fmt.Printf("  %-11s %-11s score=%-3s listed=%d/%d flags=%v | %s\n", s.ID, s.Status, sc, s.Listed, s.Total, s.Flags, s.Detail)
	}
	for _, w := range r.NatureWhy {
		fmt.Println("  why:", w)
	}
	fmt.Printf("Network: %+v\nNotes: %v\n", r.Network, r.Notes)
}

// VPSM_QA_ROUTE=<target>[,..] [VPSM_QA_ALLOWDL=1] : run the route test (TMPDIR confined to /tmp/vpsm-qa-net).
func TestQARoute(t *testing.T) {
	list := os.Getenv("VPSM_QA_ROUTE")
	if list == "" {
		t.Skip("VPSM_QA_ROUTE not set")
	}
	run, closeFn := qaRunner(t)
	defer closeFn()
	confined := func(ctx context.Context, sc remote.Script, on func([]byte)) ([]byte, int, error) {
		sc.Command = "mkdir -p /tmp/vpsm-qa-net; export TMPDIR=/tmp/vpsm-qa-net; " + sc.Command
		return run(ctx, sc, on)
	}
	for _, tg := range strings.Split(list, ",") {
		start := time.Now()
		r, err := RunRoute(context.Background(), confined, remote.Linux, tg, os.Getenv("VPSM_QA_ALLOWDL") == "1")
		fmt.Printf("== %s tool=%s err=%v hops=%d private=%d %.1fs\n   verdict: %s\n", tg, r.Tool, err, len(r.Hops), r.Private, time.Since(start).Seconds(), r.Verdict)
		for _, h := range r.Hops {
			fmt.Printf("   %+v\n", h)
		}
		if os.Getenv("VPSM_QA_RAW") != "" {
			fmt.Printf("   raw: %.3000s\n", r.Raw)
		}
	}
}

// VPSM_QA_PERF=latency|speed|bench|speedcancel|benchcancel : one performance test with TMPDIR confined to /tmp/vpsm-qa-net.
func TestQAPerf(t *testing.T) {
	what := os.Getenv("VPSM_QA_PERF")
	if what == "" {
		t.Skip("VPSM_QA_PERF not set")
	}
	host := os.Getenv("VPSM_QA_HOST")
	if what == "latency" {
		start := time.Now()
		l, err := RunLatencyProgress(context.Background(), host, 22, 20, func(p Probe) {})
		fmt.Printf("latency err=%v %+v %.1fs\n", err, l, time.Since(start).Seconds())
		return
	}
	run, closeFn := qaRunner(t)
	defer closeFn()
	confined := func(ctx context.Context, sc remote.Script, on func([]byte)) ([]byte, int, error) {
		sc.Command = "mkdir -p /tmp/vpsm-qa-net; export TMPDIR=/tmp/vpsm-qa-net; " + sc.Command
		return run(ctx, sc, on)
	}
	ctx := context.Background()
	if strings.HasSuffix(what, "cancel") {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		time.AfterFunc(4*time.Second, cancel)
	}
	start := time.Now()
	switch strings.TrimSuffix(what, "cancel") {
	case "speed":
		u := os.Getenv("VPSM_QA_URL")
		s, err := RunSpeed(ctx, confined, remote.Linux, u, 10, 100, func(m float64) { fmt.Printf("  [%.1fs] %.1f Mbps\n", time.Since(start).Seconds(), m) })
		fmt.Printf("speed err=%v %+v %.1fs\n", err, s, time.Since(start).Seconds())
	case "bench":
		b, err := RunBench(ctx, confined, remote.Linux, func(st string) { fmt.Printf("  [%.1fs] stage %s\n", time.Since(start).Seconds(), st) })
		fmt.Printf("bench err=%v %+v %.1fs\n", err, b.Report(), time.Since(start).Seconds())
	}
}

func TestQAEgress(t *testing.T) {
	if os.Getenv("VPSM_QA_EGRESS") == "" {
		t.Skip("VPSM_QA_EGRESS not set")
	}
	run, closeFn := qaRunner(t)
	defer closeFn()
	ips, err := EgressIPs(context.Background(), run, remote.Linux)
	fmt.Printf("egress %v err=%v\n", ips, err)
	for _, s := range []string{"10.0.0.1", "127.0.0.1", "192.168.1.5", "100.64.1.1", "169.254.1.1", "::1", "fe80::1", "fd00::1", "::ffff:10.1.1.1", "::ffff:8.8.8.8", "2001:db8::1", "224.0.0.1", "0.0.0.0", "198.51.100.7", "8.8.8.8", "2606:4700:4700::1111"} {
		a, err := ParsePublicIP(s)
		fmt.Printf("  %-22s -> %v err=%v\n", s, a, err)
	}
}
