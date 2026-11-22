package gui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"runtime"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/termexec"
	"github.com/vpsmaster/app-mygo/internal/termlink"
)

// A terminal tab survives a dropped connection (another Wi-Fi, the machine sleeping): the keepalive notices the
// connection is gone (sshx.KeepAliveEvery), the tab's link dials a new shell for five minutes and carries on in the
// same terminal, and a strip under it says what is going on. With 设置 › 网络 › 终端 › 保持会话 the shell runs in a tmux
// session on the server that the new connection attaches to again, so what ran in it is still there.

func (t *termTab) setLink(l *termlink.Link) {
	t.mu.Lock()
	t.link = l
	t.mu.Unlock()
}

func (t *termTab) getLink() *termlink.Link {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.link
}

// linkStatus is the state of the tab's connection (Live when it has none yet).
func (t *termTab) linkStatus() termlink.State {
	if l := t.getLink(); l != nil {
		return l.Status().State
	}
	return termlink.Live
}

// shellDialer opens the shells of one tab: in the tab's tmux session when it has one.
func (a *App) shellDialer(serverID, keep string) termlink.Dial {
	return func(ctx context.Context, cols, rows int) (termlink.Conn, error) {
		// The tab paces its own attempts (termlink's backoff): the pool's backoff, which grows to a minute while the
		// network is down, must not hold back the first attempt after it is back. A change of Wi-Fi with a VPN on may
		// never show the system offline, so no network event clears that backoff.
		a.Core.Pool.Retry(serverID)
		var sh *sshx.Shell
		var err error
		if keep != "" {
			sh, err = a.Core.OpenKeptShell(ctx, serverID, cols, rows, keep, a.settingBool(keyTermTmuxInstall))
		} else {
			sh, err = a.Core.OpenShell(ctx, serverID, cols, rows)
		}
		if err != nil {
			log.Printf("terminal %s: open shell: %v", serverID, err)
			return nil, err // not a typed nil in the interface
		}
		return sh, nil
	}
}

// termSoftReset puts the terminal back to plain modes when the shell under it went away: cursor shown, mouse
// reporting and bracketed paste off, normal keys, default colours. The screen, its history and the cursor stay, so
// the notice that follows comes under the last line the shell printed.
const termSoftReset = "\x1b[0m\x1b[?25h\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[?1l\x1b>"

// termLeaveAlt leaves the alternate screen of a full-screen program (vim, top, tmux) and puts the cursor back where
// it was before the program started. It is sent only when such a program was on: at a plain prompt nothing was
// saved, and restoring the cursor would move it to the top left corner.
const termLeaveAlt = "\x1b[?1049l"

// dropNotice is what the terminal shows when its connection drops; fullscreen says a full-screen program was on.
func dropNotice(fullscreen bool) []byte {
	reset := termSoftReset
	if fullscreen {
		reset = termLeaveAlt + reset
	}
	return []byte(reset + "\r\n\x1b[33m── " + tr("连接已断开，正在自动重连…") + " ──\x1b[0m\r\n")
}

func newTermLink(first termlink.Conn, dial termlink.Dial, cols, rows int, mgr *termexec.Manager, changed func()) *termlink.Link {
	return termlink.New(first, termlink.Options{
		Dial: dial, Cols: cols, Rows: rows,
		// An attempt made while the network (or a VPN) is not carrying traffic yet hangs until this; a normal
		// handshake, even through a VPN, takes a few seconds.
		DialTimeout: 10 * time.Second,
		OnChange:    changed,
		OnDrop: func() {
			log.Printf("terminal: connection dropped; reconnecting")
			mgr.SetConnected(false)
		},
		OnBack: func() {
			log.Printf("terminal: reconnected")
			mgr.SetConnected(true)
		},
		DropText: func() []byte { return dropNotice(mgr.State().Fullscreen) }, // before OnDrop: the state is the old shell's
		BackText: func() []byte {
			return []byte("\x1b[32m── " + fmt.Sprintf(tr("已重新连接 %s"), time.Now().Format("15:04:05")) + " ──\x1b[0m\r\n")
		},
	})
}

// newKeepName is the tmux session a new tab of the server runs in, or "" when the setting is off or the server runs
// Windows.
func (a *App) newKeepName(serverID string) string {
	if a.Core == nil || !a.settingBool(keyTermKeep) || a.Core.Family(serverID) == remote.Windows {
		return ""
	}
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	name := sshx.KeepPrefix + hex.EncodeToString(b)
	a.keptReg.own(name)
	return name
}

// keptRegistry is the set of tmux sessions the open tabs run in: a session left by a closed tab is taken over only
// when no tab of this app has it (a tab whose connection dropped is detached from its session too).
type keptRegistry struct {
	mu    sync.Mutex
	owned map[string]bool

	// tests replace the server: the sessions left on it, and ending one
	list func(ctx context.Context, serverID string) ([]sshx.KeptSession, error)
	end  func(ctx context.Context, serverID, name string) error
}

// free is the sessions of list no open tab has.
func (r *keptRegistry) free(list []sshx.KeptSession) []sshx.KeptSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	var l []sshx.KeptSession
	for _, s := range list {
		if !r.owned[s.Name] {
			l = append(l, s)
		}
	}
	return l
}

func (r *keptRegistry) own(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owned == nil {
		r.owned = map[string]bool{}
	}
	r.owned[name] = true
}

func (r *keptRegistry) release(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.owned, name)
}

// take swaps mine for the first of names no tab has, and returns it; mine when every one is taken.
func (r *keptRegistry) take(mine string, names []string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, n := range names {
		if !r.owned[n] {
			delete(r.owned, mine)
			r.owned[n] = true
			return n
		}
	}
	return mine
}

// endKept ends the tmux session of a tab that is closed for good (in the background: the server may be gone). With
// 关闭标签页仍保持 tmux 连接 on the session stays, detached, for the next terminal of the server to take over (termpick.go); typing exit in
// it is what ends it then.
func (a *App) endKept(t *termTab) {
	keep := t.keepName()
	a.keptReg.release(keep)
	if keep == "" || a.Core == nil || a.settingBool(keyTermKeepOnClose) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := a.Core.EndKeptShell(ctx, t.serverID, keep); err != nil {
			log.Printf("end tmux session %s on %s: %v", keep, t.serverID, err)
		}
	}()
}

// EndKeptTerminals ends the tmux sessions of the tabs still open when the app quits, waiting at most d; with
// 关闭标签页仍保持 tmux 连接 on they stay for the next start.
func (a *App) EndKeptTerminals(d time.Duration) {
	if a.terms == nil || a.Core == nil || a.settingBool(keyTermKeepOnClose) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	var wg sync.WaitGroup
	for _, t := range a.terms.tabs {
		keep := t.keepName()
		if keep == "" {
			continue
		}
		wg.Add(1)
		go func(t *termTab) {
			defer wg.Done()
			_ = a.Core.EndKeptShell(ctx, t.serverID, keep)
		}(t)
	}
	wg.Wait()
}

// linkStrip is the line under a terminal whose connection dropped: reconnecting (with the attempt), or given up,
// with a button to try now.
func (tw *TermWindow) linkStrip(c *ui.Context, tk *Tokens, t *termTab) {
	l := t.getLink()
	if l == nil {
		return
	}
	st := l.Status()
	if st.State != termlink.Reconnecting && st.State != termlink.Stopped {
		return
	}
	ui.Row(c.Key("link")).Padding(6, 12).Gap(8).Background(tk.TermLine).AlignItems(ui.Center).Children(func() {
		var msg string
		if st.State == termlink.Reconnecting {
			ui.Spinner(c).Size(12, 12)
			msg = tr("连接已断开，正在自动重连")
			if st.Attempt > 1 {
				msg = fmt.Sprintf(tr("连接已断开，正在自动重连（第 %d 次）"), st.Attempt)
			}
		} else {
			msg = fmt.Sprintf(tr("%s 断开，自动重连 5 分钟未成功"), st.Since.Format("15:04"))
		}
		ui.Column(c).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, msg).TextColor(tk.TermFg)
			if st.Err != nil {
				ui.Text(c, st.Err.Error()).FontSize(11).TextColor(tk.TermDim).SingleLine().Tooltip(st.Err.Error())
			}
		})
		ui.Spacer(c)
		label := tr("立即重试")
		if st.State == termlink.Stopped {
			label = tr("重新连接")
		}
		if ui.Button(c, label).Height(24).Shrink(0).Clicked() {
			id := t.serverID
			go func() {
				if tw.app.Core != nil {
					tw.app.Core.Pool.Retry(id) // the pool may be waiting out its backoff
				}
				l.RetryNow()
			}()
		}
	})
}

// netWatch routes the system's hints that connections may have died (the network changed, the machine woke up, a
// phone app came back to the front) to the open connections and terminals. It is registered once per process.
var netWatch struct {
	once sync.Once
	mu   sync.Mutex
	app  *App
}

// watchNetwork makes a the app the hints go to.
func (a *App) watchNetwork() {
	netWatch.mu.Lock()
	netWatch.app = a
	netWatch.mu.Unlock()
	netWatch.once.Do(func() {
		hint := func() {
			netWatch.mu.Lock()
			app := netWatch.app
			netWatch.mu.Unlock()
			if app != nil {
				app.connectionsInDoubt()
			}
		}
		mygo.Network.OnChanged(func(mygo.NetworkStatus) { hint() })
		mygo.Power.OnResume(hint)
		if runtime.GOOS == "android" || runtime.GOOS == "ios" {
			mygo.App.OnDidBecomeActive(hint) // a phone may have cut the network while the app was in the background
		}
	})
}

// connectionsInDoubt probes every connection now, forgets the reconnect backoffs (what failed may work on the new
// network), and makes reconnecting terminals try at once. Main thread.
func (a *App) connectionsInDoubt() {
	var links []*termlink.Link
	if a.terms != nil {
		for _, t := range a.terms.tabs {
			if l := t.getLink(); l != nil {
				links = append(links, l)
			}
		}
	}
	go func() {
		sshx.CheckRoutes() // a connection left on the old network reconnects at once
		sshx.ProbeAll()
		if a.Core != nil {
			a.Core.Pool.Retry("")
		}
		for _, l := range links {
			if l.Status().State == termlink.Reconnecting {
				l.RetryNow()
			}
		}
	}()
}

// keptTmux is how the executor of the assistant's commands reaches the tmux session of a kept tab (termexec.Tmux).
type keptTmux struct {
	a              *App
	serverID, keep string
}

// keptTmuxOf is the tab's session for termexec.Options.Tmux, nil for a plain shell.
func (a *App) keptTmuxOf(t *termTab) termexec.Tmux {
	keep := t.keepName()
	if keep == "" || a.Core == nil {
		return nil
	}
	return keptTmux{a, t.serverID, keep}
}

func (k keptTmux) State(ctx context.Context) (termexec.TmuxState, error) {
	st, err := k.a.Core.KeptState(ctx, k.serverID, k.keep)
	return termexec.TmuxState{InTmux: st.Tmux, Starting: st.Starting, Fullscreen: st.Alt, Screen: st.Screen}, err
}

func (k keptTmux) Tap(ctx context.Context, tap string) error {
	return k.a.Core.KeptTap(ctx, k.serverID, k.keep, tap)
}

func (k keptTmux) Follow(ctx context.Context, tap string, from int64, feed func([]byte)) error {
	return k.a.Core.KeptFollow(ctx, k.serverID, k.keep, tap, from, feed)
}

func (k keptTmux) Untap(ctx context.Context, tap string) error {
	return k.a.Core.KeptUntap(ctx, k.serverID, k.keep, tap)
}
