package gui

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

// The speed gauge: a 270° dial on the design's non-linear scale. The needle and the big number are
// driven by one spring over the *value* (Mbps or ms), evaluated while painting from the time the
// target was set. Nothing is tweened inside the view, so animating costs paint frames only and
// never rebuilds the tree (spec/compare/M0.md).

var gaugeTicks = []float64{0, 5, 10, 50, 100, 250, 500, 750, 1000}

const (
	gaugeStart = -0.75 * math.Pi // radians clockwise from 12 o'clock
	gaugeSweep = 1.5 * math.Pi
	// Spring: damping ratio < 1 gives the small overshoot of a real needle.
	gaugeZeta  = 0.58
	gaugeOmega = 10.0 // rad/s
	gaugeLife  = 2200 * time.Millisecond
)

// gaugeFrac maps a value onto 0..1 along the ticks.
func gaugeFrac(v float64) float64 {
	v = math.Max(0, math.Min(1000, v))
	for i := 0; i < len(gaugeTicks)-1; i++ {
		if v <= gaugeTicks[i+1] {
			return (float64(i) + (v-gaugeTicks[i])/(gaugeTicks[i+1]-gaugeTicks[i])) / float64(len(gaugeTicks)-1)
		}
	}
	return 1
}

// gaugeAngle is the needle angle in degrees clockwise from 12 o'clock for a value.
func gaugeAngle(v float64) float64 {
	return (gaugeStart + gaugeSweep*gaugeFrac(v)) * 180 / math.Pi
}

// gaugeState is the dial's value over time. It lives in the test run, not in the element.
type gaugeState struct {
	from, to float64
	t0       time.Time
	Up       bool // upload colour
}

// Set retargets the spring from wherever it is now.
func (g *gaugeState) Set(v float64, now time.Time) {
	if v == g.to && !g.t0.IsZero() {
		return
	}
	g.from, g.to, g.t0 = g.At(now), v, now
}

// Snap jumps to v with no animation.
func (g *gaugeState) Snap(v float64, now time.Time) { g.from, g.to, g.t0 = v, v, now }

// At is the displayed value at time now: an under-damped step response from `from` to `to`.
func (g *gaugeState) At(now time.Time) float64 {
	if g.t0.IsZero() {
		return g.to
	}
	dt := now.Sub(g.t0).Seconds()
	if dt <= 0 {
		return g.from
	}
	if now.Sub(g.t0) >= gaugeLife {
		return g.to
	}
	wd := gaugeOmega * math.Sqrt(1-gaugeZeta*gaugeZeta)
	e := math.Exp(-gaugeZeta * gaugeOmega * dt)
	step := 1 - e*(math.Cos(wd*dt)+gaugeZeta*gaugeOmega/wd*math.Sin(wd*dt))
	return g.from + (g.to-g.from)*step
}

// Moving reports whether the spring still needs frames at now.
func (g *gaugeState) Moving(now time.Time) bool {
	return !g.t0.IsZero() && now.Sub(g.t0) < gaugeLife && g.from != g.to
}

// gaugeView paints the dial. unit and caption sit under the number; the needle is hidden while idle.
// A non-empty numText replaces the animated number (for steps that have no live value).
func gaugeView(c *ui.Context, tk *Tokens, g *gaugeState, unit, caption string, needle bool, numText string) ui.Element {
	box := ui.Box(c.Key("gauge")).Height(190).FillWidth().MaxWidth(280).AlignSelf(ui.Center).Label(tr("测速仪表盘"))
	return box.Draw(func(p *ui.Painter, r ui.Rect) {
		now := p.Now()
		v := g.At(now)
		frac := gaugeFrac(v)
		accent := tk.Accent
		if g.Up {
			accent = tk.C2
		}
		s := min(r.W/240, r.H/190)
		cx, cy := r.X+r.W/2, r.Y+r.H*0.6
		rad := 92 * s
		inner, outer := rad-6.5*s, rad+6.5*s
		full := chart.Slice{Start: gaugeStart, End: gaugeStart + gaugeSweep}
		p.FillPath(chart.Sector(cx, cy, inner, outer, full), tk.Sunken)
		// Dotted outer rail.
		p.FillPath(chart.Sector(cx, cy, rad+10*s, rad+10.8*s, full), tk.Line)
		if frac > 0.002 {
			p.FillPath(chart.Sector(cx, cy, inner, outer, chart.Slice{Start: gaugeStart, End: gaugeStart + gaugeSweep*frac}), accent)
			// Soft glow under the arc.
			p.FillPath(chart.Sector(cx, cy, inner-3*s, outer+3*s, chart.Slice{Start: gaugeStart, End: gaugeStart + gaugeSweep*frac}), accent.Alpha(0.12))
		}
		for i, t := range gaugeTicks {
			a := gaugeStart + gaugeSweep*float64(i)/float64(len(gaugeTicks)-1)
			lr := rad - 22*s
			x, y := cx+float32(math.Sin(a))*lr, cy-float32(math.Cos(a))*lr
			lab := fmt.Sprintf("%g", t)
			p.Text(x-float32(len(lab))*2.7*s, y-5*s, lab, 9*s, tk.Faint)
		}
		if needle {
			deg := float32(gaugeAngle(v))
			p.Transform(ui.Rotation(deg), cx, cy, func() {
				p.Line(cx, cy+9*s, cx, cy-(rad-26*s), 2.5*s, tk.Fg)
			})
			p.FillPath((&ui.Path{}).Circle(cx, cy, 6.5*s), tk.Fg)
			p.FillPath((&ui.Path{}).Circle(cx, cy, 2.4*s), tk.Panel)
		}
		// Big number.
		num := gaugeNumber(v)
		if numText != "" {
			num = numText
		}
		fs := 30 * s
		p.Text(cx-float32(len(num))*fs*0.31, cy+22*s, num, fs, tk.Fg)
		p.Text(cx-float32(len([]rune(unit)))*3*s, cy+22*s+fs+4*s, unit, 11*s, tk.Muted)
		if caption != "" {
			p.Text(cx-float32(len([]rune(caption)))*5.5*s, cy+22*s+fs+19*s, caption, 11*s, tk.Faint)
		}
		if g.Moving(now) {
			p.AnimationFrameRate(60) // a needle looks the same at 60 frames a second as at a 144 Hz display's
		}
	})
}

// gaugeNumber formats the dial value: whole numbers from 100 up, one decimal below.
func gaugeNumber(v float64) string {
	if v >= 100 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}
