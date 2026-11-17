package gui

import "time"

// When the 需要处理 banner shows. It sits above the list, so every time it comes or goes the whole page moves by its
// height: a click aimed at a card lands somewhere else. The monitor already keeps its warnings from flapping (see
// monitor.hotState); on top of that the banner itself only changes when what it would show has been stable:
//
//   - it appears once there has been something to show for attnShowAfter, and goes once there has been nothing for
//     attnHideAfter (longer than a background poll, so a warning that clears for one poll does not take it away);
//     while it waits to go it keeps showing what it showed (there is no 都处理好了 note);
//   - while the pointer is over the list below (the user is about to click there) a due change waits a little longer,
//     up to attnHoldMax;
//   - what the user does in the banner (已处理, 忽略, 恢复提示) shows at once;
//   - the change itself slides (attentionBar), it does not jump.
const (
	attnShowAfter = 2 * time.Second
	attnHideAfter = 40 * time.Second
	attnHoldMax   = 8 * time.Second
	attnSlide     = 220 * time.Millisecond
)

type attnBanner struct {
	init   bool
	shown  bool
	want   bool
	since  time.Time // when want last changed
	urgent bool      // the user changed it: follow at once
	flips  int       // how many times shown changed (tests)
}

// step takes what the banner would show now (want) and whether the user is pointing at the list below (busy), and
// returns whether it shows, and when to look again for a change that is waiting (0: none).
func (b *attnBanner) step(now time.Time, want, busy bool) (bool, time.Duration) {
	if !b.init {
		b.init, b.shown, b.want, b.since = true, want, want, now
		return b.shown, 0
	}
	if want != b.want {
		b.want, b.since = want, now
	}
	if b.shown == b.want {
		b.urgent = false
		return b.shown, 0
	}
	delay := attnShowAfter
	if !b.want {
		delay = attnHideAfter
	}
	held := now.Sub(b.since)
	switch {
	case b.urgent:
	case held < delay:
		return b.shown, delay - held
	case busy && held < delay+attnHoldMax:
		return b.shown, min(500*time.Millisecond, delay+attnHoldMax-held)
	}
	b.shown, b.urgent = b.want, false
	b.flips++
	return b.shown, 0
}
