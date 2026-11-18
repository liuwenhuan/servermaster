package gui

import (
	"context"
	"hash/fnv"
	"log"
	"strconv"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The 三网 table at the bottom of a host card: for each of the three carriers the backbone its route rides (traced once a
// day) and two strips of squares, the reply time and the loss of the last samples. The samples are taken at every
// monitor poll, the same beat as the CPU and the memory, while the switch in the settings is on.

// netSampleN is how many samples a strip shows (each is one square).
const netSampleN = 30

// netHistoryLimit is how many stored route results are read for a host: a run is one result per target.
const netHistoryLimit = 60

// netCarriers is the order of the rows (the order the three networks are usually listed in).
var netCarriers = []string{"cu", "ct", "cm"}

// carrierStat is one carrier of the table: the backbone of its route, and its latest ping samples.
type carrierStat struct {
	Carrier string    // ct | cu | cm
	Target  string    // the route target the figures come from, e.g. 上海电信
	Route   string    // the backbone's label, e.g. CN2 GIA; "" when the route rides no known backbone
	Lat     []float64 // reply time of the newest samples, oldest first; 0: nothing came back
	Loss    []float64 // the loss of the same samples, in percent
	Sent    int       // pings sent in those samples, and how many of them got no answer: the mean loss is over these
	Lost    int
	MinSent int       // the fewest pings a sample sent (a host that cannot space them sends three, not ten); 0 without samples
	At      time.Time // the newest sample
	Has     bool      // false: no sample and no route
	Silent  bool      // the target answered none of its last samples: it drops pings, which is not a loss on the line
}

// localCarrier is the Carrier of the row for this machine's own connects to the host.
const localCarrier = "local"

// silentMin is how many samples a target must have failed to answer, all of them, to be shown as not answering.
const silentMin = 5

// Cur is the reply time of the newest sample (0 when nothing came back); ok is false without any sample.
func (c carrierStat) Cur() (ms float64, ok bool) {
	if len(c.Lat) == 0 {
		return 0, false
	}
	return c.Lat[len(c.Lat)-1], true
}

// AvgLoss is the loss over all the pings of the samples shown, in percent.
func (c carrierStat) AvgLoss() float64 {
	if c.Sent <= 0 {
		return 0
	}
	return float64(c.Lost) * 100 / float64(c.Sent)
}

// carrierStats builds the rows of a host: the ping samples (newest first within a carrier, as the store gives them) and
// the latest route trace of the same target. The row follows the first target of that carrier in the user's list that
// has a sample or a trace, so it does not jump between cities.
func carrierStats(targets []routeTarget, routes []testRecord, samples []store.CarrierSample) []carrierStat {
	out := make([]carrierStat, 0, len(netCarriers))
	for _, car := range netCarriers {
		var rt []*routeRes // newest first
		for _, r := range routes {
			if r.Kind == nettest.KindRoute && r.Route != nil && r.Route.Carrier == car {
				rt = append(rt, r.Route)
			}
		}
		var sm []store.CarrierSample // newest first
		for _, x := range samples {
			if x.Carrier == car {
				sm = append(sm, x)
			}
		}
		out = append(out, carrierRow(car, pickTarget(car, targets, rt, sm), rt, sm))
	}
	return out
}

// localRow is the row for this machine's connects to the host: its samples, newest first.
func localRow(samples []store.LatencySample) carrierStat {
	st := carrierStat{Carrier: localCarrier, Has: len(samples) > 0}
	for i := min(len(samples), netSampleN) - 1; i >= 0; i-- { // oldest first
		x := samples[i]
		st.Lat = append(st.Lat, x.AvgMS)
		st.Loss = append(st.Loss, x.LossPct())
		st.Sent += x.Sent
		st.Lost += x.Sent - x.Recv
		if st.MinSent == 0 || x.Sent < st.MinSent {
			st.MinSent = x.Sent
		}
	}
	if len(samples) > 0 {
		st.At = time.Unix(samples[0].TS, 0)
	}
	return st
}

// pickTarget is the name of the target a carrier's row follows ("" when it has nothing): the one of its newest sample, which
// is the one in use (a target that does not answer is replaced by the next of its carrier), else the first of the user's
// list with a route trace, else a trace of a target that left the list.
func pickTarget(car string, targets []routeTarget, routes []*routeRes, samples []store.CarrierSample) string {
	if len(samples) > 0 {
		return samples[0].Target
	}
	for _, t := range targets {
		for _, r := range routes {
			if t.Carrier == car && r.Name == t.Name {
				return t.Name
			}
		}
	}
	if len(routes) > 0 {
		return routes[0].Name
	}
	return ""
}

func carrierRow(car, name string, routes []*routeRes, samples []store.CarrierSample) carrierStat {
	st := carrierStat{Carrier: car}
	if name == "" {
		return st
	}
	st.Has, st.Target = true, name
	for _, r := range routes {
		if r.Name == name {
			st.Route = routeLabel(car, r.Hops)
			break
		}
	}
	var mine []store.CarrierSample // newest first
	for _, x := range samples {
		if x.Target == name {
			mine = append(mine, x)
		}
	}
	st.Silent = len(mine) >= silentMin
	for i := min(len(mine), netSampleN) - 1; i >= 0; i-- { // oldest first
		x := mine[i]
		if x.Recv > 0 {
			st.Silent = false
		}
		st.Lat = append(st.Lat, x.AvgMS)
		st.Loss = append(st.Loss, x.LossPct())
		st.Sent += x.Sent
		st.Lost += x.Sent - x.Recv
		if st.MinSent == 0 || x.Sent < st.MinSent {
			st.MinSent = x.Sent
		}
	}
	if len(mine) > 0 {
		st.At = time.Unix(mine[0].TS, 0)
	}
	return st
}

// routeLabel names the line a route to a carrier's target rides (CN2 GIA, 9929, CMIN2 …); see nettest.RouteLabel.
func routeLabel(carrier string, hops []hopRes) string {
	hs := make([]nettest.Hop, len(hops))
	for i, h := range hops {
		hs[i] = nettest.Hop{N: h.N, IP: h.IP, ASN: h.ASN, Tag: h.Tag, RTTms: h.RTT, LossPct: h.Loss}
		if h.Private {
			hs[i].Tag = nettest.TagPrivate
		}
	}
	return nettest.RouteLabel(carrier, hs)
}

// keyCardNet is the switch of the 三网 table (设置 › 外观 › 主机卡片); off until the user turns it on.
const keyCardNet = actions.KeyCardNet

// cardNetOn says whether the cards show the 三网 table (and the app tests the hosts for it).
func (a *App) cardNetOn() bool { return a.cardNet }

// netCacheTTL is how long a host's rows are kept; a new sample arrives at every monitor poll, so the stored ones are read
// again every few seconds instead of being watched for.
const netCacheTTL = 4 * time.Second

// netJitter spreads the hosts' expiry over a couple of seconds, so a large fleet does not read the database all at once.
func netJitter(id string) time.Duration {
	h := fnv.New32a()
	h.Write([]byte(id))
	return time.Duration(h.Sum32()%2000) * time.Millisecond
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
	routes := a.svc.tests.History(id, nettest.KindRoute, max(netHistoryLimit, len(targets)*4))
	samples, err := a.Core.Store.CarrierSamples(context.Background(), id, netSampleN)
	if err != nil {
		log.Printf("carrier samples of %s: %v", id, err)
	}
	rows := carrierStats(targets, routes, samples)
	local, err := a.Core.Store.LatencySamples(context.Background(), id, netSampleN)
	if err != nil {
		log.Printf("latency samples of %s: %v", id, err)
	}
	rows = append(rows, localRow(local)) // after the three carriers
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
