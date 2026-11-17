package agent

import (
	"path/filepath"
	"testing"
)

// The first pass of agent-route.sh measures all targets at the same time. Each measurement used to write its raw
// trace to a file named after $$, which is the same in every parallel subshell: the traces overwrote each other, so a
// baseline could hold another target's hops (or none at all). Found on the dev/fleet alpine container with two real
// targets. The fake traceroute sleeps so that the runs really overlap.
func TestRouteParallelMeasurementsDoNotShareARawFile(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.fakeCmd("traceroute", "#!/bin/sh\nfor a; do T=$a; done\nsleep 1\ncat \"$FAKE/traceroute.$T\"\n")
		h.setConf("route_targets=1.1.1.1 223.5.5.5\nroute_interval_min=10\n")
		h.setTrace("traceroute", "1.1.1.1", "traceroute-a.txt")
		h.setTrace("traceroute", "223.5.5.5", "traceroute-longer.txt")
		h.route()
		got := map[string]string{}
		for _, e := range h.events("route_baseline") {
			got[e.Obj] = lshHopIPs(e.Detail, "hops")
		}
		want := map[string]string{}
		for tg, fx := range map[string]string{"1.1.1.1": "traceroute-a.txt", "223.5.5.5": "traceroute-longer.txt"} {
			solo := lshNewHost(t, h.kind)
			solo.fakeCmd("traceroute", lshFakeTrace("traceroute"))
			solo.setConf("route_targets=" + tg + "\nroute_interval_min=10\n")
			solo.setTrace("traceroute", tg, fx)
			solo.route()
			for _, e := range solo.events("route_baseline") {
				want[e.Obj] = lshHopIPs(e.Detail, "hops")
			}
		}
		if len(got) != 2 || got["1.1.1.1"] != want["1.1.1.1"] || got["223.5.5.5"] != want["223.5.5.5"] || want["1.1.1.1"] == want["223.5.5.5"] {
			t.Errorf("baselines %v, measured one at a time %v", got, want)
		}
		if left, _ := filepath.Glob(filepath.Join(h.run, "route.*")); len(left) > 1 { // route.last stays
			t.Errorf("temporary files left behind: %v", left)
		}
	})
}
