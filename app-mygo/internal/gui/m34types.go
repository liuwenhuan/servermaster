package gui

import (
	"context"
	"time"

	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/share"
)

// The M3/M4 seams. The gui talks to the network tests, billing and traffic cores through these
// small interfaces and gui-local value types; adapters (m34core.go) map the real packages onto
// them, tests use fakes. Nothing here touches the view.

// Test kinds, as stored in test_result.kind.
const (
	kindLatency = "latency"
	kindRoute   = "route"
	kindSpeed   = "speed"
	kindBench   = "bench"
)

type latencyRes struct {
	Sent, Recv, Lost      int
	Min, Avg, Max, Jitter float64 // ms
	At                    time.Time
}

type hopRes struct {
	N       int
	IP      string
	ASN     string // "AS4809" or ""
	Tag     string // short label: "CN2 GIA", "163", "内网" …
	TagKind string // colour class: cn2 | ct | cu | cm | pv | "" (see tagColors)
	Loc     string
	RTT     float64 // ms, 0 = no reply
	Loss    float64 // percent
	Private bool
}

type routeRes struct {
	Carrier string // ct | cu | cm
	Name    string // 上海电信
	Tool    string
	Verdict string
	Hops    []hopRes
	At      time.Time
}

type speedRes struct {
	URL     string
	Mbps    float64
	Seconds float64
	Bytes   int64
	Samples []float64
	At      time.Time
}

type benchRes struct {
	CPUSingle, CPUMulti int
	DiskWrite, DiskRead float64 // MB/s
	Disk4K              string
	MemMBps             float64
	At                  time.Time
}

// routeTarget is one editable route target (settings → 测试).
type routeTarget struct {
	Carrier string // ct | cu | cm
	Name    string // 上海电信
	Host    string
}

// testRecord is one stored result (newest first from History).
type testRecord struct {
	Kind  string
	At    time.Time
	Lat   *latencyRes
	Route *routeRes
	Ping  *nettest.CarrierPing // kind "carrier_ping": the host cards' reply time and loss
	Speed *speedRes
	Bench *benchRes
	Rep   *nettest.RepResult   // kind "reputation"
	Media *nettest.MediaResult // kind "media"
}

// testConfig is what the user confirmed in the sidebar.
type testConfig struct {
	Latency, Route, Speed, Bench bool
	Rep, Media                   bool     // third-party services: never on by default
	Version                      int      // IP family for Rep and Media: 4 (default) or 6
	MediaOnly                    []string // re-test just these services (empty: all)
	AllowDownload                bool     // let the route script fetch nexttrace (off by default)
	Count                        int      // latency probes
	SpeedURL                     string
	SpeedSeconds, SpeedMaxMB     int
}

// testBackend runs tests and reads their history. Every call honours ctx cancellation.
type testBackend interface {
	Targets() []routeTarget          // the user's list, or the shipped defaults
	SaveTargets([]routeTarget) error // an empty list restores the defaults
	LatencyCount() int
	DefaultSpeedURL() string
	// Latency runs n TCP connects from this machine. tick reports each probe (ok=false: lost).
	Latency(ctx context.Context, id string, n int, tick func(ms float64, ok bool)) (latencyRes, error)
	Route(ctx context.Context, id string, t routeTarget, allowDownload bool) (routeRes, error)
	// Speed downloads url on the server; prog reports the instantaneous rate every second.
	Speed(ctx context.Context, id, url string, seconds, maxMB int, prog func(mbps float64)) (speedRes, error)
	Bench(ctx context.Context, id string) (benchRes, error)
	History(id, kind string, limit int) []testRecord
	Report(id string) (share.TestReport, error)
}

// ---- billing ----

type billRow struct {
	ServerID, Alias, Provider string
	Price                     float64
	Currency                  string
	CycleMonths               int // 0 = one-off
	Due                       time.Time
	DaysLeft                  int // negative: overdue
	Auto                      bool
	Monthly                   float64 // in the base currency; 0 for one-offs and missing rates
	NoRate                    bool    // currency has no rate: left out of the totals
	RenewURL                  string
	Group                     string // expired | 7d | 30d | later (the core's grouping)
}

type billSummary struct {
	Base       string
	Month      float64 // monthly average total
	Year       float64
	OneOff     float64 // listed apart from the average
	MissingFor []string
	Rows       []billRow  // soonest due first
	ByCur      []billCur  // the costs per original currency, base first
	Rates      []billRate // the rates used, by currency code
	Fx         billFx
	NeedFx     bool // automatic rates are on and due (old, or a currency has none): fetch them in the background
}

// billCur is the cost of the servers billed in one currency.
type billCur struct {
	Cur         string
	Servers     int
	Monthly     float64 // in Cur
	OneOff      float64 // in Cur
	NoRate      bool
	Rate        float64 // units of the base per unit of Cur
	MonthlyBase float64
	Manual      bool // the rate is a manual one
}

// billRate is the rate a currency is converted with.
type billRate struct {
	Cur    string
	Rate   float64
	Manual bool
	Source string    // auto: the source's name
	At     time.Time // auto: when it was fetched
}

// billFx is where the automatic rates stand.
type billFx struct {
	Auto   bool
	Source string    // names of the sources of the cached rates
	At     time.Time // fetch time; zero: never fetched
	Err    string    // the last fetch failed
}

type billSettings struct {
	Base         string
	Rates        map[string]float64 // manual rates: they override the fetched ones
	AutoRates    bool               // fetch rates automatically
	RemindDays   []int              // default for new servers
	TrafficWarns []int              // percent steps
}

type billingBackend interface {
	Summary(now time.Time) (billSummary, error)
	CSV(now time.Time) ([]byte, error)
	Settings() billSettings
	SaveSettings(billSettings) error
	// RefreshRates fetches the exchange rates now (立即更新).
	RefreshRates(ctx context.Context) error
	// RefreshRatesIfStale fetches them when they are due; fetched says whether it did.
	RefreshRatesIfStale(ctx context.Context) (fetched bool, err error)
}

// ---- traffic ----

type trafficInfo struct {
	Used, Quota  int64
	RX, TX       int64 // received and sent in the current billing period (what the card's 本周期 line shows)
	Projected    int64 // 0 = no projection
	Source       string
	CalibratedAt time.Time
	Start, End   time.Time // current billing period
	Mode         string    // both | out | max
}

type trafficBackend interface {
	Traffic(id string) (trafficInfo, bool)
	Calibrate(id string, used int64) error
}

// guiServices bundles the backends; a nil member shows a "not ready" note instead of failing.
type guiServices struct {
	tests   testBackend
	billing billingBackend
	traffic trafficBackend
	ip      ipBackend // nil: the action registry is used (see ipSvc)
}
