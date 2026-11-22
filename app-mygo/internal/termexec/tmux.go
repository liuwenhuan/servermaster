package termexec

import (
	"context"
	"time"
)

// Tmux reaches the tmux session a kept terminal runs in (Options.Tmux). What such a terminal receives is tmux's
// drawing of its pane, where the markers cannot be found, so a command's output is read from a tap instead: a copy
// of the raw output of the pane that the server keeps from just before the command is typed until it ended. A
// dropped connection does not end a command there (it goes on in tmux): the tap is read on from where it stopped.
type Tmux interface {
	// State reads the pane. InTmux false means the terminal runs a plain shell after all (no tmux on the server).
	State(ctx context.Context) (TmuxState, error)
	// Tap starts the tap named tap (the pane leaves copy mode first, so what is typed reaches the shell).
	Tap(ctx context.Context, tap string) error
	// Follow gives feed the tap's bytes from offset from on, until ctx ends or the tap is gone. err is a broken
	// connection (it may be tried again from where it stopped); nil means the tap ended.
	Follow(ctx context.Context, tap string, from int64, feed func([]byte)) error
	// Untap stops the tap and removes it.
	Untap(ctx context.Context, tap string) error
}

// TmuxState is what Tmux.State reads.
type TmuxState struct {
	InTmux     bool
	Starting   bool   // the server has tmux but the session is not there (yet): wait, do not type
	Fullscreen bool   // a full-screen program is on in the pane
	Screen     string // the lines the pane shows
}

// tmuxCallTimeout bounds one call of State, Tap and Untap.
const tmuxCallTimeout = 10 * time.Second

// tmuxRetry is the wait before the tap is read again after the connection broke (a Manager takes it when made).
var tmuxRetry = time.Second

// tmuxState reads the pane and remembers whether it is tmux and full screen (State shows that without asking).
func (m *Manager) tmuxState() (TmuxState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
	defer cancel()
	st, err := m.tmux.State(ctx)
	if err != nil {
		return st, err
	}
	m.mu.Lock()
	m.inTmux, m.tmuxAlt = st.InTmux || st.Starting, st.Fullscreen
	m.mu.Unlock()
	return st, nil
}

// tapped says whether commands are followed through a tap now (m.mu held).
func (m *Manager) tapped() bool { return m.tmux != nil && m.inTmux }

// waitUntapped waits for the tap of the previous run to be removed: a late removal would stop the next run's tap.
func (m *Manager) waitUntapped() {
	m.mu.Lock()
	ch := m.untapped
	m.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case <-ch:
	case <-time.After(tmuxCallTimeout):
	}
}

// follow reads the run's tap until the run ends, again after a broken connection, then removes the tap.
func (m *Manager) follow(r *Run, untapped chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-r.done
		cancel()
	}()
	var off int64
	feed := func(p []byte) {
		off += int64(len(p))
		m.mu.Lock()
		ch := r.feed(p)
		m.mu.Unlock()
		if ch {
			m.changed()
		}
	}
	for ctx.Err() == nil {
		if err := m.tmux.Follow(ctx, r.nonce, off, feed); err == nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(m.retry):
		}
	}
	if ctx.Err() == nil { // the tap ended under a running command: the session is gone
		m.mu.Lock()
		r.finish(Closed)
		m.mu.Unlock()
		m.changed()
	}
	cancel()
	go func() {
		defer close(untapped)
		m.untap(r.nonce) // when this fails, the end of the session removes what is left
	}()
}

// tap starts the tap of a run about to be typed, after the previous run's tap is gone.
func (m *Manager) tap(nonce string) error {
	m.waitUntapped()
	ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
	defer cancel()
	if err := m.tmux.Tap(ctx, nonce); err != nil {
		return &BusyError{BusyClosed, "the terminal's tmux session cannot be followed: " + err.Error()}
	}
	return nil
}

// untap removes the tap of a run that was not typed.
func (m *Manager) untap(nonce string) {
	ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
	defer cancel()
	_ = m.tmux.Untap(ctx, nonce)
}
