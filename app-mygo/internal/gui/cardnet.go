package gui

import (
	"context"
	"hash/fnv"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// The 三网 table at the bottom of a host card shows, for each of the three carriers, what the host's latest stored
// return-route test found: the premium backbone the route rides, the reply time and the loss at the last hop that
// answered. Nothing is probed for the card; a host that was never tested shows 未测试, and running the test from the
// card's table fills it in.

// netSeriesLen is how many earlier runs of a route the trend line draws.
const netSeriesLen = 16

// netHistoryLimit is the least number of stored route results read for a host: a run is one result per target, so
// with many targets the limit grows to cover netSeriesLen runs.
const netHistoryLimit = 60

// netCarriers is the order of the rows (the order the three networks are usually listed in).
var netCarriers = []string{"cu", "ct", "cm"}

// carrierStat is one row of the table.
type carrierStat struct {
	Carrier string  // ct | cu | cm
	Target  string  // the route target the figures come from, e.g. 上海电信
	Route   string  // the backbone's label, e.g. CN2 GIA; "" when the route rides no known backbone
	RTT     float64 // ms; 0 when nothing answered
	Loss    float64 // percent
	LossOK  bool    // Loss is a measurement (a ping, or a hop that answered), not a blank
	Series  []float64
	At      time.Time // when the reply time and loss were measured
	Has     bool      // false: no result for this carrier
}

// carrierStats picks each carrier's row out of a host's stored results (each kind newest first): the reply time, loss
// and trend from its pings, the backbone from its latest route trace. The row follows the first target of that carrier
// in the user's list that has a result, so it does not jump between cities from one run to the next. Without a ping the
// reply time and loss are those of the last hop of the route.
func carrierStats(targets []routeTarget, recs []testRecord) []carrierStat {
	out := make([]carrierStat, 0, len(netCarriers))
	for _, car := range netCarriers {
		var routes []*routeRes
		var pings []*nettest.CarrierPing
		for _, r := range recs {
			switch {
			case r.Kind == nettest.KindRoute && r.Route != nil && r.Route.Carrier == car:
				routes = append(routes, r.Route)
			case r.Kind == nettest.KindCarrierPing && r.Ping != nil && r.Ping.Carrier == car:
				pings = append(pings, r.Ping)
			}
		}
		out = append(out, carrierRow(car, pickTarget(car, targets, routes, pings), routes, pings, recs))
	}
	return out
}

// pickTarget is the name of the target a carrier's row follows ("" when it has no result).
func pickTarget(car string, targets []routeTarget, routes []*routeRes, pings []*nettest.CarrierPing) string {
	has := func(name string) bool {
		for _, r := range routes {
			if r.Name == name {
				return true
			}
		}
		for _, p := range pings {
			if p.Name == name {
				return true
			}
		}
		return false
	}
	for _, t := range targets {
		if t.Carrier == car && has(t.Name) {
			return t.Name
		}
	}
	switch { // results of a target that is no longer in the list
	case len(pings) > 0:
		return pings[0].Name
	case len(routes) > 0:
		return routes[0].Name
	}
	return ""
}

func carrierRow(car, name string, routes []*routeRes, pings []*nettest.CarrierPing, recs []testRecord) carrierStat {
	st := carrierStat{Carrier: car}
	if name == "" {
		return st
	}
	var runs []*routeRes // newest first
	for _, r := range routes {
		if r.Name == name {
			runs = append(runs, r)
		}
	}
	var mine []*nettest.CarrierPing // newest first
	for _, p := range pings {
		if p.Name == name {
			mine = append(mine, p)
		}
	}
	st.Has, st.Target = true, name
	if len(runs) > 0 {
		st.Route = routeLabel(runs[0].Hops)
	}
	if len(mine) > 0 {
		st.RTT, st.Loss, st.LossOK, st.At = mine[0].Avg, mine[0].LossPct, true, pingAt(recs, mine[0])
		st.Series = pingSeries(mine)
		return st
	}
	st.RTT, st.Loss = lastReply(runs[0].Hops)
	st.LossOK, st.At = st.RTT > 0, runs[0].At
	for i := min(len(runs), netSeriesLen) - 1; i >= 0; i-- { // oldest first
		if rtt, _ := lastReply(runs[i].Hops); rtt > 0 {
			st.Series = append(st.Series, rtt)
		}
	}
	return st
}

// pingSeries is the reply times of the runs that got an answer, oldest first, at most netSeriesLen.
func pingSeries(newestFirst []*nettest.CarrierPing) []float64 {
	var out []float64
	for i := min(len(newestFirst), netSeriesLen) - 1; i >= 0; i-- {
		if p := newestFirst[i]; p.Avg > 0 {
			out = append(out, p.Avg)
		}
	}
	return out
}

// pingAt is the time of a stored ping (the record that holds it).
func pingAt(recs []testRecord, p *nettest.CarrierPing) time.Time {
	for _, r := range recs {
		if r.Ping == p {
			return r.At
		}
	}
	return time.Time{}
}

// lastReply is the reply time and loss of the last hop that answered (0, 0 when none did).
func lastReply(hops []hopRes) (rtt, loss float64) {
	for i := len(hops) - 1; i >= 0; i-- {
		if h := hops[i]; !h.Private && h.RTT > 0 {
			return h.RTT, h.Loss
		}
	}
	return 0, 0
}

// routeLabel names the backbone of a route: the premium one it passes (CN2, 9929, CMIN2 …), else the standard one
// (163, 169 …). A route through neither gets "".
func routeLabel(hops []hopRes) string {
	standard := ""
	for _, h := range hops {
		n, err := strconv.Atoi(strings.TrimPrefix(h.ASN, "AS"))
		if err != nil {
			continue
		}
		t, ok := nettest.LookupASN(n)
		switch {
		case !ok:
		case t.Role == "premium":
			return labelOf(h, t)
		case t.Role == "standard" && standard == "":
			standard = labelOf(h, t)
		}
	}
	return standard
}

func labelOf(h hopRes, t nettest.ASNTag) string {
	if h.Tag != "" {
		return h.Tag
	}
	return t.Tag
}

// netLevel grades a reply time: ok under 100 ms, warn under 200, bad from there.
func netLevel(ms float64) int {
	switch {
	case ms < 100:
		return 0
	case ms < 200:
		return 1
	}
	return 2
}

// keyCardNet is the switch of the 三网 table (设置 › 外观 › 主机卡片); off until the user turns it on.
const keyCardNet = actions.KeyCardNet

// cardNetOn says whether the cards show the 三网 table (and the app tests the hosts for it).
func (a *App) cardNetOn() bool { return a.cardNet }

// netCacheTTL is how long a host's rows are kept: tests also run from the assistant and the command line, so the
// stored results are read again now and then instead of being watched for.
const netCacheTTL = 15 * time.Second

// netJitter spreads the hosts' expiry over a few seconds, so a large fleet does not read the database all at once.
func netJitter(id string) time.Duration {
	h := fnv.New32a()
	h.Write([]byte(id))
	return time.Duration(h.Sum32()%5000) * time.Millisecond
}

type netEntry struct {
	at   time.Time
	rows []carrierStat
}

// netStats are a host's rows, read from its stored results (the view calls it for every card, so it reads the
// database at most once per netCacheTTL).
func (a *App) netStats(id string) []carrierStat {
	if e, ok := a.netCache[id]; ok && time.Since(e.at) < netCacheTTL+netJitter(id) {
		return e.rows
	}
	if a.svc.tests == nil {
		return nil
	}
	if a.netCache == nil {
		a.netCache = map[string]netEntry{}
	}
	targets := a.svc.tests.Targets()
	recs := a.svc.tests.History(id, nettest.KindRoute, max(netHistoryLimit, len(targets)*netSeriesLen))
	recs = append(recs, a.svc.tests.History(id, nettest.KindCarrierPing, netSeriesLen*len(netCarriers)*2)...)
	rows := carrierStats(targets, recs)
	a.netCache[id] = netEntry{at: time.Now(), rows: rows}
	return rows
}

// dropNetStats forgets every host's rows, after the list of route targets changed.
func (a *App) dropNetStats() { a.netCache = nil }

// setCardNet switches the 三网 table and the tests behind it. Turning it on logs in to the hosts and installs a program,
// so the assistant cannot do it (the setting is not AIWritable) and the settings page asks first; this writes the
// setting directly.
func (a *App) setCardNet(on bool) {
	if err := a.Core.Store.SetSetting(context.Background(), keyCardNet, strconv.FormatBool(on)); err != nil {
		log.Printf("save %s: %v", keyCardNet, err)
		return
	}
	a.cardNet = on
}
