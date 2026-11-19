package gui

import "github.com/egoist/mygo/ui"

// waitingForSample writes "waiting for the second sample" in the middle of a chart that has fewer than two points. The
// text is measured, not guessed: the English one is much longer than the Chinese, and it never starts left of the chart
// or runs past its right edge (the chart's width is what it has; a longer text is cut by the chart, not by the window).
func waitingForSample(p *ui.Painter, plot ui.Rect, col ui.Color) {
	const size = 12
	msg := tr("等待第二次采样…")
	w, h := p.MeasureText(1e5, ui.Span{Text: msg, Size: size})
	x := plot.X + (plot.W-w)/2
	x = max(x, plot.X+4)
	p.Text(x, plot.Y+plot.H/2-h/2, msg, size, col)
}
