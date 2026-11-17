package agent

// Route check tests (agent-route.sh). Same harness as scripts_test.go.

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const lshRouteConf = "route_targets=1.1.1.1\nroute_interval_min=10\ninternet_targets=\n"

func (h *lshHost) setTrace(name, target, fixtureName string) {
	h.t.Helper()
	h.write(filepath.Join(h.fake, name+"."+target), lshFixture(h.t, fixtureName))
	os.Remove(filepath.Join(h.fake, name+"."+target+".n"))
}

// routeAt runs the route check at the clock moved by `after` seconds.
func (h *lshHost) routeAfter(after int64, args ...string) string {
	h.now += after
	return h.route(args...)
}

func lshHopIPs(d map[string]any, key string) string {
	var ips []string
	for _, x := range d[key].([]any) {
		ips = append(ips, x.(map[string]any)["ip"].(string))
	}
	return strings.Join(ips, ",")
}

func TestRouteBaselineAndUnchanged(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.fakeCmd("traceroute", lshFakeTrace("traceroute"))
		h.setConf(lshRouteConf)
		h.setTrace("traceroute", "1.1.1.1", "traceroute-a.txt")
		h.route()
		ev := h.events()
		if len(ev) != 1 || ev[0].Kind != "route_baseline" || ev[0].Obj != "1.1.1.1" || ev[0].Level != "info" || ev[0].TS != h.now {
			t.Fatalf("events: %+v", ev)
		}
		d := ev[0].Detail
		if d["reached"] != true || d["tool"] != "traceroute" || lshHopIPs(d, "hops") != "192.168.1.1,10.20.0.1,203.0.113.1,198.51.100.7,1.1.1.1" {
			t.Errorf("baseline detail: %v", d)
		}
		h0 := d["hops"].([]any)[0].(map[string]any)
		if h0["rtt"].(float64) != 0.443 || lshNum(h0["n"]) != 1 {
			t.Errorf("first hop: %v", h0)
		}
		// header of a file the route check had to create
		if hs := strings.Join(h.header("events.tsv"), "\n"); !strings.Contains(hs, "格式版本 2") || !strings.Contains(hs, "agent-route.sh") {
			t.Errorf("events.tsv header:\n%s", hs)
		}
		// not due yet: nothing is run, even for a changed path
		h.setTrace("traceroute", "1.1.1.1", "traceroute-b.txt")
		h.routeAfter(60)
		if len(h.events()) != 1 {
			t.Errorf("ran before the interval: %+v", h.events())
		}
		// due, the same path again (a lost probe on hop 3 is a wildcard): nothing is written
		h.setTrace("traceroute", "1.1.1.1", "traceroute-star.txt")
		h.routeAfter(700)
		h.setTrace("traceroute", "1.1.1.1", "traceroute-a.txt")
		h.routeAfter(700)
		if len(h.events()) != 1 {
			t.Errorf("unchanged route wrote events: %+v", h.events())
		}
		// "now" skips the interval check
		h.setTrace("traceroute", "1.1.1.1", "traceroute-b.txt")
		h.routeAfter(5, "now")
		if len(h.events("route_change")) != 1 {
			t.Errorf("route now: %+v", h.events())
		}
	})
}

func TestRouteChangeNeedsTwoAgreeingMeasurements(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.fakeCmd("traceroute", lshFakeTrace("traceroute"))
		h.setConf(lshRouteConf)
		h.setTrace("traceroute", "1.1.1.1", "traceroute-a.txt")
		h.route()
		// first measurement differs, the second (taken at once) is the old path again: a blip
		h.write(filepath.Join(h.fake, "traceroute.1.1.1.1.1"), lshFixture(t, "traceroute-b.txt"))
		h.write(filepath.Join(h.fake, "traceroute.1.1.1.1.2"), lshFixture(t, "traceroute-a.txt"))
		os.Remove(filepath.Join(h.fake, "traceroute.1.1.1.1.n"))
		h.routeAfter(700)
		if len(h.events("route_change")) != 0 {
			t.Fatalf("a blip became a change: %+v", h.events())
		}
		// the two measurements differ from each other as well: not confirmed
		h.write(filepath.Join(h.fake, "traceroute.1.1.1.1.1"), lshFixture(t, "traceroute-b.txt"))
		h.write(filepath.Join(h.fake, "traceroute.1.1.1.1.2"), lshFixture(t, "traceroute-c.txt"))
		os.Remove(filepath.Join(h.fake, "traceroute.1.1.1.1.n"))
		h.routeAfter(700)
		if len(h.events("route_change")) != 0 {
			t.Fatalf("unconfirmed change recorded: %+v", h.events())
		}
		// two in a row: confirmed, with the differences spelled out
		for _, f := range []string{"traceroute.1.1.1.1.1", "traceroute.1.1.1.1.2"} {
			os.Remove(filepath.Join(h.fake, f))
		}
		os.Remove(filepath.Join(h.fake, "traceroute.1.1.1.1.n"))
		h.setTrace("traceroute", "1.1.1.1", "traceroute-b.txt")
		h.routeAfter(700)
		ch := h.events("route_change")
		if len(ch) != 1 {
			t.Fatalf("route_change: %+v", h.events())
		}
		e := ch[0]
		d := e.Detail
		if e.Level != "warn" || e.Obj != "1.1.1.1" || e.TS != h.now || d["reached"] != true || d["old_reached"] != true || lshNum(d["old_len"]) != 5 || lshNum(d["new_len"]) != 5 || lshNum(d["flaps"]) != 0 || d["tool"] != "traceroute" {
			t.Errorf("route_change %+v", e)
		}
		if lshHopIPs(d, "hops") != "192.168.1.1,10.20.0.1,203.0.113.99,198.51.100.8,1.1.1.1" || lshHopIPs(d, "old") != "192.168.1.1,10.20.0.1,203.0.113.1,198.51.100.7,1.1.1.1" {
			t.Errorf("hops %v / old %v", d["hops"], d["old"])
		}
		cs := d["changes"].([]any)
		if len(cs) != 2 {
			t.Fatalf("changes %v", cs)
		}
		c0 := cs[0].(map[string]any)
		if lshNum(c0["hop"]) != 3 || c0["from"] != "203.0.113.1" || c0["to"] != "203.0.113.99" {
			t.Errorf("change 0: %v", c0)
		}
		if !strings.Contains(e.Summary, "hop 3 203.0.113.1 -> 203.0.113.99") {
			t.Errorf("summary %q", e.Summary)
		}
		// the new path is the baseline now: the same path again is silent
		h.routeAfter(700)
		if len(h.events("route_change")) != 1 {
			t.Errorf("repeated: %+v", h.events())
		}
	})
}

func TestRouteLengthAndReachedChanges(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.fakeCmd("traceroute", lshFakeTrace("traceroute"))
		h.setConf(lshRouteConf)
		h.setTrace("traceroute", "1.1.1.1", "traceroute-a.txt")
		h.route()
		h.setTrace("traceroute", "1.1.1.1", "traceroute-longer.txt")
		h.routeAfter(700)
		ch := h.events("route_change")
		if len(ch) != 1 || lshNum(ch[0].Detail["old_len"]) != 5 || lshNum(ch[0].Detail["new_len"]) != 7 || !strings.Contains(ch[0].Summary, "hops 5 -> 7") {
			t.Fatalf("longer path: %+v", ch)
		}
		// the target stops answering: same prefix, destination no longer reached
		h.setTrace("traceroute", "1.1.1.1", "traceroute-unreached.txt")
		h.routeAfter(700)
		ch = h.events("route_change")
		if len(ch) != 2 || ch[1].Detail["reached"] != false || ch[1].Detail["old_reached"] != true || !strings.Contains(ch[1].Summary, "not reached") {
			t.Fatalf("unreached: %+v", ch)
		}
	})
}

func TestRouteFlapsAreMerged(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.fakeCmd("traceroute", lshFakeTrace("traceroute"))
		h.setConf(lshRouteConf)
		h.setTrace("traceroute", "1.1.1.1", "traceroute-a.txt")
		h.route()
		paths := []string{"traceroute-b.txt", "traceroute-a.txt", "traceroute-b.txt", "traceroute-a.txt", "traceroute-b.txt"}
		var counts []int
		for _, p := range paths {
			h.setTrace("traceroute", "1.1.1.1", p)
			h.routeAfter(700)
			counts = append(counts, len(h.events("route_change")))
		}
		// two plain changes, the third swap becomes the "flapping" record, later swaps are silent
		if fmt.Sprint(counts) != "[1 2 3 3 3]" {
			t.Fatalf("route_change count after each swap: %v\n%+v", counts, h.events("route_change"))
		}
		f := h.events("route_change")[2]
		if lshNum(f.Detail["flaps"]) != 3 || !strings.Contains(f.Summary, "flapping") {
			t.Errorf("flap record: %+v", f)
		}
		// the route settles: a genuinely different third path is an ordinary change again
		h.setTrace("traceroute", "1.1.1.1", "traceroute-c.txt")
		h.routeAfter(700)
		last := h.events("route_change")
		if len(last) != 4 || lshNum(last[3].Detail["flaps"]) != 0 {
			t.Errorf("after the flapping: %+v", last)
		}
	})
}

func TestRouteOtherTools(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setConf(lshRouteConf)
		h.fakeCmd("tracepath", lshFakeTrace("tracepath"))
		h.setTrace("tracepath", "1.1.1.1", "tracepath.txt")
		h.route()
		b := h.events("route_baseline")
		if len(b) != 1 || b[0].Detail["tool"] != "tracepath" || lshHopIPs(b[0].Detail, "hops") != "192.168.1.1,10.20.0.1,*,198.51.100.7,1.1.1.1" || b[0].Detail["reached"] != true {
			t.Fatalf("tracepath: %+v", h.events())
		}
		// the "*" hop has no rtt
		if _, has := b[0].Detail["hops"].([]any)[2].(map[string]any)["rtt"]; has {
			t.Errorf("rtt on a silent hop")
		}
		// mtr (tracepath gone)
		os.Remove(filepath.Join(h.bin, "tracepath"))
		h.fakeCmd("mtr", lshFakeTrace("mtr"))
		h.setTrace("mtr", "1.1.1.1", "mtr.txt")
		os.Remove(filepath.Join(h.data, ".route-1.1.1.1"))
		h.routeAfter(700)
		b = h.events("route_baseline")
		if len(b) != 2 || b[1].Detail["tool"] != "mtr" || lshHopIPs(b[1].Detail, "hops") != "192.168.1.1,10.20.0.1,*,198.51.100.7,1.1.1.1" {
			t.Fatalf("mtr: %+v", h.events())
		}
		if len(h.events("route_change")) != 0 {
			t.Errorf("another tool, same path: %+v", h.events())
		}
		// hop-by-hop ping as the last resort
		os.Remove(filepath.Join(h.bin, "mtr"))
		h.withPing()
		h.write(filepath.Join(h.fake, "pingtrace.1.1.1.1"), lshFixture(t, "pingtrace.txt"))
		os.Remove(filepath.Join(h.data, ".route-1.1.1.1"))
		h.routeAfter(700)
		b = h.events("route_baseline")
		if len(b) != 3 || b[2].Detail["tool"] != "ping" || lshHopIPs(b[2].Detail, "hops") != "192.168.1.1,10.20.0.1,*,198.51.100.7,1.1.1.1" || b[2].Detail["reached"] != true {
			t.Fatalf("ping: %+v", h.events())
		}
	})
}

// Found on a real Debian host with GNU inetutils ping: "-t" is not the TTL there, and the answer of a hop contains
// "bytes from", which used to be taken for the destination.
func TestRouteHopPingWithInetutils(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setConf(lshRouteConf)
		h.fakeCmd("ping", lshFakePingInetutils)
		h.write(filepath.Join(h.fake, "pingtrace.1.1.1.1"), lshFixture(t, "pingtrace.txt"))
		h.route()
		b := h.events("route_baseline")
		if len(b) != 1 || b[0].Detail["tool"] != "ping" || lshHopIPs(b[0].Detail, "hops") != "192.168.1.1,10.20.0.1,*,198.51.100.7,1.1.1.1" || b[0].Detail["reached"] != true {
			t.Fatalf("inetutils ping: %+v", h.events())
		}
	})
}

func TestRouteNoToolWritesNothing(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setConf(lshRouteConf)
		h.route()
		if len(h.events()) != 0 {
			t.Errorf("%+v", h.events())
		}
	})
}

func TestRouteTargetsAreFiltered(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.fakeCmd("traceroute", lshFakeTrace("traceroute"))
		marker := filepath.Join(h.dir, "PWNED")
		h.setConf("route_targets=-w9 1.1.1.1; touch " + marker + "\nroute_interval_min=10\n")
		h.setTrace("traceroute", "1.1.1.1", "traceroute-a.txt")
		h.route()
		if _, err := os.Stat(marker); err == nil {
			t.Fatal("executed")
		}
		// the broken line is ignored as a whole: the default targets are used (1.1.1.1 and 223.5.5.5)
		h.write(filepath.Join(h.fake, "traceroute.223.5.5.5"), lshFixture(t, "traceroute-a.txt"))
		os.Remove(filepath.Join(h.data, ".route-1.1.1.1"))
		h.setConf("route_targets=-w9 1.1.1.1 2.2.2.2 3.3.3.3 4.4.4.4 5.5.5.5 6.6.6.6 7.7.7.7\nroute_interval_min=10\n")
		for _, tg := range []string{"1.1.1.1", "2.2.2.2", "3.3.3.3", "4.4.4.4", "5.5.5.5", "6.6.6.6"} {
			h.write(filepath.Join(h.fake, "traceroute."+tg), lshFixture(t, "traceroute-a.txt"))
		}
		h.routeAfter(700)
		var objs []string
		for _, e := range h.events("route_baseline") {
			objs = append(objs, e.Obj)
		}
		// at most 5 targets, no option-like one
		if len(objs) < 5 { // a loaded machine can make the script give up early; say so instead of panicking
			t.Fatalf("only %d baselines: %v", len(objs), objs)
		}
		if got := strings.Join(objs[len(objs)-5:], " "); !strings.Contains(got, "1.1.1.1") || strings.Contains(got, "6.6.6.6") || strings.Contains(strings.Join(objs, " "), "-w9") {
			t.Errorf("baselines for %v", objs)
		}
	})
}

func TestRouteLock(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.fakeCmd("traceroute", lshFakeTrace("traceroute"))
		h.setConf(lshRouteConf)
		h.setTrace("traceroute", "1.1.1.1", "traceroute-a.txt")
		lock := filepath.Join(h.run, "route.lock")
		os.MkdirAll(lock, 0o755)
		h.write(filepath.Join(lock, "t"), strconv.FormatInt(h.now-30, 10)+"\n")
		h.route()
		if len(h.events()) != 0 {
			t.Fatalf("ran with a fresh lock held: %+v", h.events())
		}
		// a stale lock (older than 15 minutes) is removed
		h.write(filepath.Join(lock, "t"), strconv.FormatInt(h.now-3600, 10)+"\n")
		h.route()
		if len(h.events("route_baseline")) != 1 {
			t.Fatalf("stale lock not cleared: %+v", h.events())
		}
		if _, err := os.Stat(lock); err == nil {
			t.Errorf("lock left behind")
		}
	})
}
