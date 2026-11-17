package gui

import (
	"math"

	"github.com/egoist/mygo/ui"
)

// bigMove reports whether v is at least min away from the value last animated to under key on owner, and
// remembers v when it is. Motion is for changes that matter: a server polled every second moves its CPU,
// memory and traffic by a hair each time, and animating each hair keeps the window animating for good,
// every frame costing a full view build and a GPU present (measured on a real GPU: 43% of a core at a 1 s
// refresh with the detail open, 0.5% without the motion). Small moves update the view as they are; the
// reference then stays put, so a slow drift still animates once it adds up to min.
func bigMove(owner ui.Element, key string, v, min float64) bool {
	ref := ui.Local(owner, "calm-"+key, func() float64 { return v })
	if math.Abs(v-*ref) < min {
		return false
	}
	*ref = v
	return true
}

// held returns the value to show for v: the last one that moved at least min away from the one shown
// before. A meter with a transition on its width keeps the transition always, and shows held values, so a
// poll that moves it by a hair changes nothing and starts no animation, while a real move animates to
// completion (taking the transition off after the first frame of the move would cut it short).
func held(owner ui.Element, key string, v, min float64) float64 {
	ref := ui.Local(owner, "held-"+key, func() float64 { return v })
	if math.Abs(v-*ref) >= min {
		*ref = v
	}
	return *ref
}
