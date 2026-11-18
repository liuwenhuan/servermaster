package nettest

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// Settings of the three-carrier table on the host cards (设置 › 外观 › 主机卡片). While the switch is on the app tests
// every host on its own: the return route once a day and the reply time and loss once an hour. The switch is the
// user's alone to turn on: it logs in to the hosts and installs a program, so the assistant may not change it.
const (
	KeyCardNet            = "ui.card_net"              // "true" shows the table and starts the tests; off by default
	KeyCardNetRouteHours  = "ui.card_net_route_hours"  // how often the return route is traced
	KeyCardNetPingMinutes = "ui.card_net_ping_minutes" // how often the reply time and loss are measured
	DefaultRouteHours     = 24                         //
	DefaultPingMinutes    = 60                         //
	MinRouteHours         = 1                          //
	MaxRouteHours         = 168                        // a week
	MinPingMinutes        = 5                          //
	MaxPingMinutes        = 1440                       // a day
)

// KV is the part of the store the settings are read through.
type KV interface {
	Setting(ctx context.Context, key, def string) string
}

// CarrierEnabled says whether the three-carrier table (and with it the scheduled tests) is on. It is off until the user
// turns it on, and turning it on is also the consent to install the route tool (nexttrace) on hosts that lack it.
func CarrierEnabled(ctx context.Context, kv KV) bool {
	return strings.TrimSpace(kv.Setting(ctx, KeyCardNet, "false")) == "true"
}

func settingInt(ctx context.Context, kv KV, key string, def, lo, hi int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(kv.Setting(ctx, key, ""))); err == nil && n >= lo && n <= hi {
		return n
	}
	return def
}

// CarrierIntervals are how often the return route and the ping run for each host.
func CarrierIntervals(ctx context.Context, kv KV) (route, ping time.Duration) {
	route = time.Duration(settingInt(ctx, kv, KeyCardNetRouteHours, DefaultRouteHours, MinRouteHours, MaxRouteHours)) * time.Hour
	ping = time.Duration(settingInt(ctx, kv, KeyCardNetPingMinutes, DefaultPingMinutes, MinPingMinutes, MaxPingMinutes)) * time.Minute
	return route, ping
}

// CarrierTargets picks the target the table follows for each carrier: the first one of that carrier in the list, in the
// order ct, cu, cm. A carrier without a target is left out.
func CarrierTargets(all []RouteTarget) []RouteTarget {
	var out []RouteTarget
	for _, car := range []string{"ct", "cu", "cm"} {
		for _, t := range all {
			if t.Carrier == car {
				out = append(out, t)
				break
			}
		}
	}
	return out
}
