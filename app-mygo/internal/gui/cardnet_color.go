package gui

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// The colors of the 三网 strips. A reply time is on one continuous scale, not four fixed colors:
//
//	under 100 ms   low         green
//	100 – 200 ms   medium      green turning to light red
//	200 – 400 ms   high        light red turning to dark red
//	400 ms and up  unstable    dark red
//
// and a loss is the same scale at fixed steps (none green, under 2% yellowish green, under 5% light red, from 5% dark
// red). The squares and the figures next to them use the same color.

// Reply times that stand for the loss steps, and for a sample nothing answered.
const (
	lossFewMS     = 130
	lossSomeMS    = 200
	lossManyMS    = 400
	noReplyMS     = 400
	lowLatencyMS  = 100
	highLatencyMS = 200
	unstableMS    = 400
)

func mix(a, b, t float64) float64 { return a + (b-a)*t }

// latencyColor is the color of a reply time; dark says whether the window is dark (the lightness differs).
func latencyColor(ms float64, dark bool) ui.Color {
	pickL := func(d, l float64) float64 {
		if dark {
			return d
		}
		return l
	}
	var h, s, l float64
	switch {
	case ms <= lowLatencyMS:
		h, s, l = 150, 55, pickL(52, 38)
	case ms <= highLatencyMS:
		t := (ms - lowLatencyMS) / (highLatencyMS - lowLatencyMS)
		h, s, l = mix(150, 5, t), mix(55, 78, t), mix(pickL(52, 38), pickL(62, 52), t)
	default:
		t := math.Min((ms-highLatencyMS)/(unstableMS-highLatencyMS), 1)
		h, s, l = mix(5, 0, t), mix(78, 72, t), mix(pickL(62, 52), pickL(36, 27), t)
	}
	return hslColor(h, s, l)
}

// lossColor is the color of a loss in percent.
func lossColor(pct float64, dark bool) ui.Color {
	switch {
	case pct <= 0:
		return latencyColor(0, dark)
	case pct < 2:
		return latencyColor(lossFewMS, dark)
	case pct < 5:
		return latencyColor(lossSomeMS, dark)
	}
	return latencyColor(lossManyMS, dark)
}

// sampleLossColor colors the loss of one sample of ten pings: none green, one packet (10%) yellowish green, two or three
// light red, more dark red. A mean over many samples is colored by lossColor instead.
func sampleLossColor(pct float64, dark bool) ui.Color {
	switch {
	case pct <= 0:
		return latencyColor(0, dark)
	case pct <= 10:
		return latencyColor(lossFewMS, dark)
	case pct <= 30:
		return latencyColor(lossSomeMS, dark)
	}
	return latencyColor(lossManyMS, dark)
}

// sampleLatencyColor colors one sample: its reply time, or the worst color when nothing came back.
func sampleLatencyColor(ms float64, dark bool) ui.Color {
	if ms <= 0 {
		return latencyColor(noReplyMS, dark)
	}
	return latencyColor(ms, dark)
}

// hslColor converts h (degrees), s and l (percent) to a color.
func hslColor(h, s, l float64) ui.Color {
	s, l = s/100, l/100
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	m := l - c/2
	var r, g, b float64
	switch {
	case h < 60:
		r, g, b = c, x, 0
	case h < 120:
		r, g, b = x, c, 0
	case h < 180:
		r, g, b = 0, c, x
	case h < 240:
		r, g, b = 0, x, c
	case h < 300:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return ui.RGB(uint8(math.Round((r+m)*255)), uint8(math.Round((g+m)*255)), uint8(math.Round((b+m)*255)))
}
