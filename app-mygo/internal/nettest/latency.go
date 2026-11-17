package nettest

import (
	"context"
	"math"
	"net"
	"strconv"
	"time"
)

// Latency is the result of the connect-latency test (test_result kind "latency"). Times are milliseconds with one decimal.
type Latency struct {
	Sent   int     `json:"sent"`
	Recv   int     `json:"recv"`
	Lost   int     `json:"lost"`
	Min    float64 `json:"min"`
	Avg    float64 `json:"avg"`
	Max    float64 `json:"max"`
	Jitter float64 `json:"jitter"` // mean absolute difference of consecutive successful RTTs
}

// LatencyStats summarises probes: a negative value marks a failed probe.
func LatencyStats(rtts []float64) Latency {
	l := Latency{Sent: len(rtts)}
	var ok []float64
	for _, r := range rtts {
		if r >= 0 {
			ok = append(ok, r)
		}
	}
	l.Recv = len(ok)
	l.Lost = l.Sent - l.Recv
	if l.Recv == 0 {
		return l
	}
	lo, hi, sum := ok[0], ok[0], 0.0
	for _, r := range ok {
		lo, hi, sum = math.Min(lo, r), math.Max(hi, r), sum+r
	}
	var jit float64
	if l.Recv > 1 {
		for i := 1; i < len(ok); i++ {
			jit += math.Abs(ok[i] - ok[i-1])
		}
		jit /= float64(l.Recv - 1)
	}
	l.Min, l.Avg, l.Max, l.Jitter = round1(lo), round1(sum/float64(l.Recv)), round1(hi), round1(jit)
	return l
}

// Probe timing, variables so tests can shorten them.
var (
	probeTimeout  = 2 * time.Second
	probeInterval = 100 * time.Millisecond
)

// Probe is one latency attempt reported to the progress callback.
type Probe struct {
	Index int     // 0-based
	Of    int     // total probes
	MS    float64 // round-trip time in milliseconds, -1 when it failed
}

// RunLatency measures the TCP connect time from this machine to host:port, n times (timeout 2 s, 100 ms apart). It never
// uses ICMP and never goes through a jump host. Cancelling ctx returns the statistics of the probes so far and ctx.Err().
func RunLatency(ctx context.Context, host string, port, n int) (Latency, error) {
	return RunLatencyProgress(ctx, host, port, n, nil)
}

// RunLatencyProgress is RunLatency with a callback after every probe.
func RunLatencyProgress(ctx context.Context, host string, port, n int, onProbe func(Probe)) (Latency, error) {
	if n < 1 {
		n = DefaultLatencyN
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	rtts := make([]float64, 0, n)
	for i := 0; i < n; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return LatencyStats(rtts), ctx.Err()
			case <-time.After(probeInterval):
			}
		}
		if ctx.Err() != nil {
			return LatencyStats(rtts), ctx.Err()
		}
		d := net.Dialer{Timeout: probeTimeout}
		start := time.Now()
		c, err := d.DialContext(ctx, "tcp", addr)
		ms := -1.0
		if err == nil {
			ms = float64(time.Since(start).Microseconds()) / 1000
			c.Close()
		} else if ctx.Err() != nil {
			return LatencyStats(rtts), ctx.Err()
		}
		rtts = append(rtts, ms)
		if onProbe != nil {
			onProbe(Probe{Index: i, Of: n, MS: ms})
		}
	}
	return LatencyStats(rtts), nil
}
