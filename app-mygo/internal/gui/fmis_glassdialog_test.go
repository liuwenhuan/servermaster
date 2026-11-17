package gui

import (
	"math"
	"sort"
	"testing"

	"github.com/egoist/mygo/ui"
)

func fmisLum(r, g, b uint8) float64 {
	f := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*f(r) + 0.7152*f(g) + 0.0722*f(b)
}

// fmisContrast measures the contrast of the text called name against what is behind it: the median luminance of the
// text's box is the background, the furthest luminance from it is the ink.
func fmisContrast(t *testing.T, tt *ui.Tester, name string) float64 {
	t.Helper()
	info, ok := tt.Access(name)
	if !ok {
		t.Fatalf("%q not on screen", name)
	}
	img := tt.Image()
	sc := float64(img.Bounds().Dx()) / 1100
	b := info.Bounds
	var ls []float64
	for y := int(float64(b.Y) * sc); y < int(float64(b.Y+b.H)*sc); y++ {
		for x := int(float64(b.X) * sc); x < int(float64(b.X+b.W)*sc); x++ {
			o := img.PixOffset(x, y)
			ls = append(ls, fmisLum(img.Pix[o], img.Pix[o+1], img.Pix[o+2]))
		}
	}
	if len(ls) == 0 {
		t.Fatalf("%q has an empty box", name)
	}
	sort.Float64s(ls)
	bg := ls[len(ls)/2]
	ink := ls[0]
	if bg < 0.5 {
		ink = ls[len(ls)-1]
	}
	hi, lo := math.Max(bg, ink), math.Min(bg, ink)
	return (hi + 0.05) / (lo + 0.05)
}

func TestFmisGlassDialogsReadable(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, lvl := range []int{glassOff, glassRegular, glassClear} {
			a := fixture(t)
			tt := ui.NewTester(a.View, 1100, 760)
			if dark {
				a.setTheme(ThemeDark)
				tt.SetDark(true)
			}
			a.setGlass(lvl)
			a.delHost = &delHostDialog{id: "la-backup", name: "la-backup"}
			settle(tt)
			name := map[bool]string{false: "light", true: "dark"}[dark] + "-" + glassNames[lvl]
			shot(t, tt, "fmis-delhost-"+name)
			if c := fmisContrast(t, tt, "删除主机"); c < 4.5 {
				t.Errorf("delete-host title contrast %.2f (%s)", c, name)
			}
			a.delHost = nil
			a.openShare(a.test, "hk-cn2-gia")
			settle(tt)
			shot(t, tt, "fmis-share-"+name)
			a.shr = nil
			a.openSettings("外观")
			settle(tt)
			shot(t, tt, "fmis-settings-"+name)
		}
	}
}
