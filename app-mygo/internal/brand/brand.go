// Package brand draws the app icon (a bolt on an accent tile) at any size, so no binary art is checked in.
// `go run ./internal/brand/cmd` writes resources/icon.png for packaging.
package brand

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// The bolt from the design's icon set (viewBox 16x16): M9 1.5 3.5 9H8l-1 5.5L12.5 7H8z
var bolt = [][2]float64{{9, 1.5}, {3.5, 9}, {8, 9}, {7, 14.5}, {12.5, 7}, {8, 7}}

var (
	accent  = color.NRGBA{0x2A, 0x46, 0xC4, 0xFF}
	accent2 = color.NRGBA{0x7B, 0x4B, 0xC9, 0xFF}
)

// Icon returns a PNG of size×size pixels. With tile=false only the bolt is drawn (for monochrome trays).
func Icon(size int, tile bool) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	r := s * 0.22 // tile corner radius
	const ss = 4  // supersampling per axis
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var inTile, inBolt int
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					px := float64(x) + (float64(sx)+0.5)/ss
					py := float64(y) + (float64(sy)+0.5)/ss
					if roundedRect(px, py, s, r) {
						inTile++
					}
					// Bolt is scaled to 70% of the tile and centered.
					bx := (px/s-0.15)/0.7*16 + 0
					by := (py/s-0.15)/0.7*16 + 0
					if pointIn(bx, by) {
						inBolt++
					}
				}
			}
			n := float64(ss * ss)
			ta, ba := float64(inTile)/n, float64(inBolt)/n
			var c color.NRGBA
			if tile {
				t := (float64(x) + float64(y)) / (2 * s)
				bg := mix(accent, accent2, t)
				c = blend(color.NRGBA{bg.R, bg.G, bg.B, uint8(255 * ta)}, color.NRGBA{255, 255, 255, 255}, ba)
			} else {
				c = color.NRGBA{0x2A, 0x46, 0xC4, uint8(255 * ba)}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func roundedRect(x, y, s, r float64) bool {
	cx := math.Max(r, math.Min(s-r, x))
	cy := math.Max(r, math.Min(s-r, y))
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= r*r
}

func pointIn(x, y float64) bool {
	in := false
	j := len(bolt) - 1
	for i := range bolt {
		xi, yi := bolt[i][0], bolt[i][1]
		xj, yj := bolt[j][0], bolt[j][1]
		if (yi > y) != (yj > y) && x < (xj-xi)*(y-yi)/(yj-yi)+xi {
			in = !in
		}
		j = i
	}
	return in
}

func mix(a, b color.NRGBA, t float64) color.NRGBA {
	l := func(p, q uint8) uint8 { return uint8(float64(p)*(1-t) + float64(q)*t) }
	return color.NRGBA{l(a.R, b.R), l(a.G, b.G), l(a.B, b.B), 255}
}

// blend paints fg with coverage a over bg, keeping bg's alpha (the bolt lies inside the tile).
func blend(bg, fg color.NRGBA, a float64) color.NRGBA {
	l := func(p, q uint8) uint8 { return uint8(float64(p)*(1-a) + float64(q)*a) }
	return color.NRGBA{l(bg.R, fg.R), l(bg.G, fg.G), l(bg.B, fg.B), bg.A}
}
