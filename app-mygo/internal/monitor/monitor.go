// Package monitor polls servers with the shared collect script and turns the samples into
// snapshots for the UI: online state, rates, short CPU history and attention reasons.
package monitor

import (
	"context"
	"errors"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// Status summarizes a server for the card's status dot.
type Status string

const (
	Unknown Status = "unknown" // no sample yet
	OK      Status = "ok"
	Warn    Status = "warn"
	Offline Status = "bad"
	// NoCred means the server has no credential to log in with (no password, no private key): nothing is tried against
	// it until one is added. It is not "offline": the server may be fine, and it is not counted as online either.
	NoCred Status = "nocred"
)

// HistoryLen is how many CPU points the sparkline keeps.
const HistoryLen = 30

// Snapshot is the latest known state of one server. It is a value; the UI may keep it.
type Snapshot struct {
	ID        string
	Status    Status
	Reasons   []string // why Status is Warn/Offline, human readable
	CPU       float64  // percent
	CPUHist   []float64
	MemUsed   int64
	MemTotal  int64
	DiskUsed  int64
	DiskTotal int64
	RXBps     float64
	TXBps     float64
	Load      [3]float64
	Uptime    time.Duration
	NCPU      int
	Sysinfo   *remote.Sysinfo
	LastSeen  time.Time
	Failures  int
	Err       string
	Cred      string // "password" or "key" when Status is NoCred
	AuthFail  bool   // the last failure was the server refusing the credentials (not a network problem)
	HasRates  bool   // false until two samples exist
	Polls     uint64 // how many polls have finished (a reconnect waits for this to grow)
}

// Thresholds decide Warn. Zero values disable a check.
type Thresholds struct {
	CPU  float64 // percent, e.g. 70
	Mem  float64 // percent, e.g. 90
	Disk float64 // percent, e.g. 85
}

// Config wires the monitor to the rest of the app.
type Config struct {
	Pool      *sshx.Pool
	Resolve   func(ctx context.Context, id string) (sshx.Target, error) // builds the SSH target (reads the keychain)
	OnUpdate  func(Snapshot)                                            // called from monitor goroutines
	OnSysinfo func(id string, raw []byte)                               // persist sysinfo
	OnSample  func(id string, ts int64, r remote.Rates, load1 float64)  // persist samples
	// OnCollect receives every successful raw collect result (network counters included), synchronously and in
	// order per server, so traffic accounting never sees samples out of sequence. It must not block for long.
	OnCollect  func(id string, c remote.Collect)
	Background time.Duration // interval for servers not in focus (default 30s)
	Focus      time.Duration // interval for the focused server (default 5s)
	Thresholds Thresholds
	OfflineAt  int // consecutive failures before Offline (default 3)
}

// Monitor runs one polling loop per server.
type Monitor struct {
	cfg   Config
	mu    sync.Mutex
	loops map[string]*loop
	focus string
}

type loop struct {
	cancel context.CancelFunc
	wake   chan struct{}
	snap   Snapshot
	prev   *remote.Collect
	family remote.Family
	hot    hotState // which thresholds are crossed, with hysteresis (see judge)
	busy   bool     // a poll is running
}

// hotState remembers which warnings are on, so a value hovering around a threshold does not turn the warning on and
// off at every poll (and with it the overview's 需要处理 banner): a warning starts when the value reaches the threshold
// (CPU: on two samples in a row, as one busy moment is not a problem) and ends only when it drops clearly below it.
type hotState struct {
	cpu, mem, disk bool
	cpuRuns        int // consecutive samples at or above the CPU threshold
}

// How far below its threshold a value must drop before its warning ends, in percentage points.
const (
	cpuMargin  = 10
	memMargin  = 5
	diskMargin = 2
	cpuSamples = 2 // samples in a row at or above the CPU threshold before it warns
)

// judge updates the warnings from one sample. hasCPU is false when the sample has no CPU rate (the first one, a
// counter reset): the CPU warning then stays as it was.
func (h *hotState) judge(th Thresholds, hasCPU bool, cpu, mem, disk float64, hasMem, hasDisk bool) {
	if hasCPU && th.CPU > 0 {
		if cpu >= th.CPU {
			h.cpuRuns++
		} else {
			h.cpuRuns = 0
		}
		switch {
		case h.cpuRuns >= cpuSamples:
			h.cpu = true
		case h.cpu && cpu < th.CPU-cpuMargin:
			h.cpu = false
		}
	}
	h.mem = hasMem && th.Mem > 0 && crossed(h.mem, mem, th.Mem, memMargin)
	h.disk = hasDisk && th.Disk > 0 && crossed(h.disk, disk, th.Disk, diskMargin)
}

func crossed(on bool, v, th, margin float64) bool {
	if on {
		return v >= th-margin
	}
	return v >= th
}

// New creates a monitor; call Set to start watching servers.
func New(cfg Config) *Monitor {
	if cfg.Background == 0 {
		cfg.Background = 30 * time.Second
	}
	if cfg.Focus == 0 {
		cfg.Focus = 5 * time.Second
	}
	if cfg.OfflineAt == 0 {
		cfg.OfflineAt = 3
	}
	return &Monitor{cfg: cfg, loops: map[string]*loop{}}
}

// Server identifies a watched server and its OS family.
type Server struct {
	ID     string
	Family remote.Family
}

// Set replaces the watched set: new servers start polling at once, removed ones stop.
func (m *Monitor) Set(servers []Server) {
	m.mu.Lock()
	defer m.mu.Unlock()
	keep := map[string]bool{}
	for _, s := range servers {
		keep[s.ID] = true
		if l, ok := m.loops[s.ID]; ok {
			l.family = s.Family
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		l := &loop{cancel: cancel, wake: make(chan struct{}, 1), family: s.Family, snap: Snapshot{ID: s.ID, Status: Unknown}}
		m.loops[s.ID] = l
		go m.run(ctx, s.ID, l)
	}
	for id, l := range m.loops {
		if !keep[id] {
			l.cancel()
			delete(m.loops, id)
		}
	}
}

// SetFocus polls one server fast (the detail page). "" clears focus.
func (m *Monitor) SetFocus(id string) {
	m.mu.Lock()
	m.focus = id
	l := m.loops[id]
	m.mu.Unlock()
	if l != nil {
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}
}

// Refresh polls a server now.
func (m *Monitor) Refresh(id string) { m.SetFocusKeep(id) }

// Polling reports whether a poll of the server is running right now: its result predates a reconnect asked for now.
func (m *Monitor) Polling(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.loops[id]
	return ok && l.busy
}

// SetFocusKeep wakes a server's loop without changing focus.
func (m *Monitor) SetFocusKeep(id string) {
	m.mu.Lock()
	l := m.loops[id]
	m.mu.Unlock()
	if l != nil {
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}
}

// Snapshot returns the latest snapshot of a server.
func (m *Monitor) Snapshot(id string) (Snapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.loops[id]
	if !ok {
		return Snapshot{}, false
	}
	return clone(l.snap), true
}

// Stop ends every loop.
func (m *Monitor) Stop() { m.Set(nil) }

func (m *Monitor) interval(id string) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.focus == id {
		return m.cfg.Focus
	}
	return m.cfg.Background
}

func (m *Monitor) run(ctx context.Context, id string, l *loop) {
	// Spread the first polls a little so many servers do not connect in the same instant.
	jitter := time.Duration(len(id)%7) * 150 * time.Millisecond
	timer := time.NewTimer(jitter)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-l.wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		m.poll(ctx, id, l)
		timer.Reset(m.interval(id))
	}
}

func (m *Monitor) poll(ctx context.Context, id string, l *loop) {
	pctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	m.mu.Lock()
	family := l.family
	needSys := l.snap.Sysinfo == nil
	l.busy = true
	m.mu.Unlock()

	err := func() error {
		t, err := m.cfg.Resolve(pctx, id)
		if err != nil {
			return err
		}
		if needSys {
			sc, err := remote.Shared("sysinfo", family)
			if err != nil {
				return err
			}
			res, err := m.cfg.Pool.Exec(pctx, t, sc.Command, sc.Stdin, nil)
			if err != nil {
				return err
			}
			si, err := remote.ParseSysinfo(res.Stdout)
			if err != nil {
				return fmt.Errorf("sysinfo: %w", err)
			}
			if raw, err := remote.Result(res.Stdout); err == nil && m.cfg.OnSysinfo != nil {
				m.cfg.OnSysinfo(id, raw)
			}
			m.mu.Lock()
			l.snap.Sysinfo = &si
			m.mu.Unlock()
		}
		sc, err := remote.Shared("collect", family)
		if err != nil {
			return err
		}
		res, err := m.cfg.Pool.Exec(pctx, t, sc.Command, sc.Stdin, nil)
		if err != nil {
			return err
		}
		c, err := remote.ParseCollect(res.Stdout)
		if err != nil {
			return fmt.Errorf("collect: %w", err)
		}
		m.apply(id, l, c)
		return nil
	}()
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		m.fail(id, l, err)
	}
	m.mu.Lock()
	l.busy = false
	l.snap.Polls++
	snap := clone(l.snap)
	m.mu.Unlock()
	if m.cfg.OnUpdate != nil {
		m.cfg.OnUpdate(snap)
	}
}

func (m *Monitor) apply(id string, l *loop, c remote.Collect) {
	if m.cfg.OnCollect != nil {
		m.cfg.OnCollect(id, c)
	}
	r := remote.ComputeRates(l.prev, c)
	m.mu.Lock()
	defer m.mu.Unlock()
	cc := c
	l.prev = &cc
	s := &l.snap
	s.Failures, s.Err, s.LastSeen = 0, "", time.Now()
	s.Cred, s.AuthFail = "", false
	s.MemUsed, s.MemTotal, s.DiskUsed, s.DiskTotal = r.MemUsed, r.MemTotal, r.DiskUsed, r.DiskTotal
	s.Load, s.Uptime, s.NCPU = c.Load, time.Duration(c.Uptime)*time.Second, c.NCPU
	if !r.Reset {
		s.HasRates = true
		s.CPU, s.RXBps, s.TXBps = *r.CPU, *r.RXBps, *r.TXBps
		s.CPUHist = append(s.CPUHist, s.CPU)
		if len(s.CPUHist) > HistoryLen {
			s.CPUHist = s.CPUHist[len(s.CPUHist)-HistoryLen:]
		}
	}
	s.Status, s.Reasons = OK, nil
	var memPct, diskPct float64
	if s.MemTotal > 0 {
		memPct = pct(s.MemUsed, s.MemTotal)
	}
	if s.DiskTotal > 0 {
		diskPct = pct(s.DiskUsed, s.DiskTotal)
	}
	l.hot.judge(m.cfg.Thresholds, !r.Reset, s.CPU, memPct, diskPct, s.MemTotal > 0, s.DiskTotal > 0)
	if l.hot.cpu {
		s.Reasons = append(s.Reasons, i18n.Tr("CPU 偏高"))
	}
	if l.hot.mem {
		s.Reasons = append(s.Reasons, i18n.Tr("内存偏高"))
	}
	if l.hot.disk {
		s.Reasons = append(s.Reasons, i18n.Tr("磁盘将满"))
	}
	if len(s.Reasons) > 0 {
		s.Status = Warn
	}
	if m.cfg.OnSample != nil && !r.Reset {
		go m.cfg.OnSample(id, c.TS, r, c.Load[0])
	}
}

func (m *Monitor) fail(id string, l *loop, err error) {
	if errors.Is(err, sshx.ErrDropped) { // the user reset the connection (重连) while it was being made: not the server's
		return // failure; the poll that reset asks for follows at once
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := &l.snap
	var nc *sshx.ErrNoCredential
	if errors.As(err, &nc) { // nothing to try: no connection, no log, no failure count
		s.Status, s.Reasons, s.Cred, s.Failures, s.Err, s.AuthFail = NoCred, []string{noCredText(nc.Kind)}, nc.Kind, 0, "", false
		l.prev, l.hot = nil, hotState{}
		return
	}
	s.Cred = ""
	var bo *sshx.ErrBackoff
	if !errors.As(err, &bo) {
		s.Failures++
		s.AuthFail = strings.Contains(err.Error(), "unable to authenticate")
	}
	s.Err = err.Error()
	var changed *sshx.ErrHostKeyChanged
	if errors.As(err, &changed) {
		s.Status, s.Reasons = Offline, []string{i18n.Tr("主机密钥已变化")}
		return
	}
	if s.Failures >= m.cfg.OfflineAt {
		s.Status, s.Reasons = Offline, []string{i18n.Tr("离线")}
		if s.AuthFail {
			s.Reasons = []string{i18n.Tr("认证失败")}
		}
		l.prev, l.hot = nil, hotState{}
	}
}

func noCredText(kind string) string {
	if kind == "key" {
		return i18n.Tr("缺少私钥")
	}
	return i18n.Tr("缺少密码")
}

func pct(a, b int64) float64 { return float64(a) / float64(b) * 100 }

func clone(s Snapshot) Snapshot {
	s.CPUHist = append([]float64(nil), s.CPUHist...)
	s.Reasons = append([]string(nil), s.Reasons...)
	return s
}
