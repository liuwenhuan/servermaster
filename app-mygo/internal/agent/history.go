package agent

import (
	"context"
	"math"
	"time"
)

// History is what the charts of the history log show for a period: connectivity, CPU, memory, disk and traffic, cut
// into buckets. A bucket without data holds NaN (Net: -1), so a chart can leave a gap instead of drawing a zero.
type History struct {
	From, To time.Time
	// Step cuts the system figures; CoarseStep (at least an hour: traffic is recorded per hour) cuts connectivity
	// and traffic.
	Step, CoarseStep time.Duration

	// Connectivity: share of the recorded time with the internet reachable, from the outage events and the time the
	// service was recording (the same sources as the daily roll-ups, but exact to the second).
	HasNet       bool
	Recorded     time.Duration
	Availability float64
	Outages      int
	OutageSec    int64
	Net          []float64 // per CoarseStep bucket, 0..1; -1 where nothing was recorded
	NetDownSec   []int64   // per CoarseStep bucket

	// System figures per Step bucket: the mean, and the peak of the samples in it.
	CPU, CPUMax   []float64
	Mem, MemMax   []float64
	Disk, DiskMax []float64
	HasSys        bool

	// Traffic per CoarseStep bucket as bytes per second (mean over the bucket), and the totals of the period.
	RX, TX           []float64
	HasTraffic       bool
	RXTotal, TXTotal int64

	// Alert thresholds (percent) of the host's configuration; 0 when unknown. Filled in by the caller that knows the
	// configuration.
	ThCPU, ThMem, ThDisk float64
}

var niceSteps = []time.Duration{5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 6 * time.Hour,
	12 * time.Hour, 24 * time.Hour, 48 * time.Hour, 7 * 24 * time.Hour, 14 * 24 * time.Hour, 30 * 24 * time.Hour}

// StepFor is the smallest round step (5 minutes, 15 minutes, hour, 6 hours, day, week …) not shorter than min that
// cuts span into at most maxBuckets buckets.
func StepFor(span, min time.Duration, maxBuckets int) time.Duration {
	for _, s := range niceSteps {
		if s >= min && int(span/s)+1 <= maxBuckets {
			return s
		}
	}
	return niceSteps[len(niceSteps)-1]
}

// MetricBuckets and CoarseBuckets are how many buckets a history is cut into at most.
const (
	MetricBuckets = 96
	CoarseBuckets = 60
)

// History reads the cache for the period [from, to] (zero from: since the service was installed; zero to: now).
// metricBuckets / coarseBuckets bound the number of buckets (0: MetricBuckets / CoarseBuckets).
func (s *Service) History(ctx context.Context, serverID string, from, to time.Time, metricBuckets, coarseBuckets int) (History, error) {
	if to.IsZero() {
		to = s.now()
	}
	if metricBuckets <= 0 {
		metricBuckets = MetricBuckets
	}
	if coarseBuckets <= 0 {
		coarseBuckets = CoarseBuckets
	}
	st, row, err := s.State(ctx, serverID)
	if err != nil {
		return History{}, err
	}
	if from.IsZero() {
		from = st.InstalledAt
		if from.IsZero() {
			from = to.Add(-24 * time.Hour)
		}
	}
	if !to.After(from) {
		to = from.Add(time.Hour)
	}
	h := History{From: from, To: to}
	span := to.Sub(from)
	h.Step = StepFor(span, 5*time.Minute, metricBuckets)
	h.CoarseStep = StepFor(span, time.Hour, coarseBuckets)

	// buckets are aligned to the step in absolute time so they stay put between reads
	align := func(t time.Time, step time.Duration) int64 {
		return t.Unix() / int64(step/time.Second) * int64(step/time.Second)
	}
	nb := func(step time.Duration) (int64, int) {
		b0 := align(from, step)
		st := int64(step / time.Second)
		n := int((to.Unix() - b0 + st - 1) / st)
		n = max(n, 1)
		return b0, n
	}
	newF := func(n int) []float64 {
		v := make([]float64, n)
		for i := range v {
			v[i] = math.NaN()
		}
		return v
	}

	// system figures
	pts, err := s.Samples(ctx, serverID, from)
	if err != nil {
		return History{}, err
	}
	sb0, sn := nb(h.Step)
	stepS := int64(h.Step / time.Second)
	h.CPU, h.CPUMax, h.Mem, h.MemMax, h.Disk, h.DiskMax = newF(sn), newF(sn), newF(sn), newF(sn), newF(sn), newF(sn)
	cnt := make([]int, sn)
	sums := make([][3]float64, sn)
	for _, p := range pts {
		if p.TS.After(to) {
			continue
		}
		i := int((p.TS.Unix() - sb0) / stepS)
		if i < 0 || i >= sn {
			continue
		}
		if cnt[i] == 0 {
			h.CPUMax[i], h.MemMax[i], h.DiskMax[i] = p.CPU, p.Mem, p.Disk
		} else {
			h.CPUMax[i], h.MemMax[i], h.DiskMax[i] = math.Max(h.CPUMax[i], p.CPU), math.Max(h.MemMax[i], p.Mem), math.Max(h.DiskMax[i], p.Disk)
		}
		cnt[i]++
		sums[i][0] += p.CPU
		sums[i][1] += p.Mem
		sums[i][2] += p.Disk
	}
	for i, n := range cnt {
		if n > 0 {
			h.HasSys = true
			h.CPU[i], h.Mem[i], h.Disk[i] = sums[i][0]/float64(n), sums[i][1]/float64(n), sums[i][2]/float64(n)
		}
	}

	// traffic: recorded per hour, so a bucket is a whole number of hours
	cb0, cn := nb(h.CoarseStep)
	cstepS := int64(h.CoarseStep / time.Second)
	h.RX, h.TX = newF(cn), newF(cn)
	trows, err := s.Store.AgentTraffic(ctx, serverID, align(from, time.Hour), to.Unix()+1)
	if err != nil {
		return History{}, err
	}
	rxB, txB := make([]int64, cn), make([]int64, cn)
	have := make([]bool, cn)
	for _, r := range trows {
		i := int((r.Hour - cb0) / cstepS)
		if i < 0 || i >= cn {
			continue
		}
		rxB[i] += r.RX
		txB[i] += r.TX
		have[i] = true
		h.RXTotal += r.RX
		h.TXTotal += r.TX
		h.HasTraffic = true
	}
	for i := range have {
		if !have[i] {
			continue
		}
		// the bucket may be cut off by the period or by now: divide by the time it really covers
		lo, hi := max(cb0+int64(i)*cstepS, align(from, time.Hour)), min(cb0+int64(i+1)*cstepS, align(to, time.Hour)+3600)
		d := float64(max(hi-lo, 3600))
		h.RX[i], h.TX[i] = float64(rxB[i])/d, float64(txB[i])/d
	}

	// connectivity
	h.Net = make([]float64, cn)
	h.NetDownSec = make([]int64, cn)
	for i := range h.Net {
		h.Net[i] = -1
	}
	installed, last := row.InstalledAt, row.LastSample
	if installed > 0 && last <= 0 {
		last = to.Unix()
	}
	if installed > 0 && last >= installed {
		netEvents, err := s.Store.AgentEventsOf(ctx, serverID, []string{EvNetDown, EvNetUp}, 0, 0)
		if err != nil {
			return History{}, err
		}
		outs := outages(netEvents, last)
		boots, err := s.Store.AgentEventsOf(ctx, serverID, []string{EvBoot}, 0, 0)
		if err != nil {
			return History{}, err
		}
		var gaps [][2]int64
		for _, b := range boots {
			if g := bootGap(b); g > 0 {
				gaps = append(gaps, [2]int64{max(b.TS-g, installed), min(b.TS, last)})
			}
		}
		f0, f1 := from.Unix(), to.Unix()
		var online, down int64
		for i := range h.Net {
			b0, b1 := max(cb0+int64(i)*cstepS, f0), min(cb0+int64(i+1)*cstepS, f1)
			if b1 <= b0 {
				continue
			}
			on := overlap(installed, last, b0, b1)
			for _, g := range gaps {
				on -= overlap(g[0], g[1], b0, b1)
			}
			if on <= 0 {
				continue
			}
			var dn int64
			for _, o := range outs {
				dn += overlap(o.start, o.end, b0, b1)
			}
			dn = min(dn, on)
			h.NetDownSec[i] = dn
			h.Net[i] = 1 - float64(dn)/float64(on)
			online += on
			down += dn
		}
		for _, o := range outs {
			if o.start >= f0 && o.start < f1 {
				h.Outages++
			}
		}
		if online > 0 {
			h.HasNet = true
			h.Recorded = time.Duration(online) * time.Second
			h.OutageSec = down
			h.Availability = max(0, min(1, 1-float64(down)/float64(online)))
		}
	}
	return h, nil
}

// SeriesStats is the mean of the buckets with data, their peak (and the index of the bucket it is in) and the last value.
func SeriesStats(vals, peaks []float64) (avg, peak, last float64, peakAt int, ok bool) {
	var sum float64
	var n int
	peakAt = -1
	for i, v := range vals {
		if math.IsNaN(v) {
			continue
		}
		sum += v
		n++
		last = v
		pk := v
		if peaks != nil && !math.IsNaN(peaks[i]) {
			pk = peaks[i]
		}
		if peakAt < 0 || pk > peak {
			peak, peakAt = pk, i
		}
	}
	if n == 0 {
		return 0, 0, 0, -1, false
	}
	return sum / float64(n), peak, last, peakAt, true
}
