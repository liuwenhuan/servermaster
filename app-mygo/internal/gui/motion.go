package gui

import "github.com/egoist/mygo/ui"

// The app's motion, from shared/design/tokens.json (see spec/design/motion.md). Everything comes in and nothing
// plays on the way out, as in the design; every duration, offset and threshold below is read from the tokens, so
// the Go and nsh builds move the same way.

// ease is the curve every motion shares.
func ease() ui.Easing { return ui.CubicBezier(0.2, 0.8, 0.2, 1) }

// enterOnly is a transition that plays when the element appears and nothing when it goes.
func enterOnly(name, duration string) ui.ElementTransition {
	f := motion.from(name)
	return ui.ElementTransition{
		Duration: motion.ms(duration), Ease: ease(),
		Enter: &ui.Motion{X: f.X, Y: f.Y, Scale: f.Scale, Opacity: f.Opacity},
	}
}

// dockIn is how a right-hand sheet comes in: sliding from the right beside the overview, rising from below as
// a full-screen sheet on a narrow window.
func dockIn(docked bool) ui.ElementTransition {
	if docked {
		return enterOnly("dock", "sheet")
	}
	return enterOnly("dockNarrow", "dockNarrow")
}

// riseIn is how a bar or a toast rises into place.
func riseIn() ui.ElementTransition { return enterOnly("rise", "rise") }

// popIn is how a modal arrives.
func popIn() ui.ElementTransition { return enterOnly("pop", "pop") }
