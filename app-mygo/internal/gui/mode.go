package gui

import (
	"crypto/subtle"
	"errors"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/core"
)

// The window has two modes. In 查看 (the eye) it only shows the hosts and how they are doing: nothing that runs on a
// server, opens a terminal or the assistant, tests the network, or changes anything works, and those controls are grey.
// In 管理 (the wrench) everything does. Switching to 管理 asks for the management password when one is set (it is kept
// in the keychain, because exports are encrypted with it); switching to 查看 needs nothing. Which mode the app starts
// in is a setting. The mode guards this window and the assistant inside it, not the external command line and MCP,
// which have their own switches and tokens.

const (
	modeMaxFails = 5                // wrong passwords in a row before the switch waits
	modeWait     = 30 * time.Second // how long it waits
)

var iWrench = icon(`<path d="M10.6 2.4a3.1 3.1 0 0 0-2.9 4.2L2.8 11.5a1.4 1.4 0 0 0 2 2L9.7 8.6a3.1 3.1 0 0 0 4.2-2.9L11.8 7.8 10 7.4l-.4-1.8z"/>`, ``)

// modeAsk is the question the mode button is waiting on.
type modeAsk struct {
	kind string // "password" | "hint" | "close"
	pw   string
	err  string
}

// viewOnly says whether the window is in 查看 mode. It may be asked from any goroutine (the assistant's calls do).
func (a *App) viewOnly() bool { return a.viewMode.Load() }

// denyView refuses what 查看 mode does not allow: it tells the user so and reports true.
func (a *App) denyView() bool {
	if !a.viewOnly() {
		return false
	}
	a.toastMsg = tr("查看模式下不能进行这个操作；点工具栏上的眼睛切换到管理模式")
	return true
}

// errViewOnly is what an operation that reports errors returns in 查看 mode.
func errViewOnly() error { return errors.New(tr("查看模式下不能进行这个操作")) }

// localGate is the check the action registry makes of every call from this window and the assistant in it.
func (a *App) localGate(act actions.Action) error {
	if a.viewOnly() && !actions.ReadOnly(act.Name()) {
		return errors.New(tr("查看模式下不能执行这个操作"))
	}
	return nil
}

// loadMode sets the mode the app starts in, once.
func (a *App) loadMode() {
	if a.modeLoaded {
		return
	}
	a.modeLoaded = true
	a.viewMode.Store(a.setting(actions.KeyDefaultMode, actions.ModeManage) == actions.ModeView)
}

// managePassword is the management password ("" when none is set).
func (a *App) managePassword() string {
	if a.Secrets == nil {
		return ""
	}
	b, err := a.Secrets.Get(actions.ManagePwSecret)
	if err != nil {
		if !errors.Is(err, core.ErrNoSecret) {
			a.toastMsg = tr("读取管理密码失败：") + shortErr(err.Error())
		}
		return ""
	}
	return string(b)
}

// setManagePassword stores the management password, or removes it when pw is empty.
func (a *App) setManagePassword(pw string) error {
	if a.Secrets == nil {
		return errors.New(tr("没有可用的系统钥匙串"))
	}
	if pw == "" {
		if err := a.Secrets.Delete(actions.ManagePwSecret); err != nil && !errors.Is(err, core.ErrNoSecret) {
			return err
		}
		return nil
	}
	return a.Secrets.Set(actions.ManagePwSecret, []byte(pw))
}

// checkManagePassword compares a typed password with the stored one. After modeMaxFails wrong ones in a row it refuses
// everything for modeWait, so the switch cannot be guessed at; wait is how long is left then.
func (a *App) checkManagePassword(typed string) (ok bool, wait time.Duration) {
	if d := time.Until(a.modeLockedUntil); d > 0 {
		return false, d
	}
	pw := a.managePassword()
	if pw == "" || subtle.ConstantTimeCompare([]byte(typed), []byte(pw)) == 1 {
		a.modeFails = 0
		return true, 0
	}
	a.modeFails++
	if a.modeFails >= modeMaxFails {
		a.modeFails = 0
		a.modeLockedUntil = time.Now().Add(modeWait)
		return false, modeWait
	}
	return false, 0
}

// toggleMode is what the mode button does.
func (a *App) toggleMode() {
	if !a.viewOnly() {
		if a.liveSessions() > 0 {
			a.modeAsk = &modeAsk{kind: "close"}
			return
		}
		a.enterView()
		return
	}
	switch {
	case a.managePassword() != "":
		a.modeAsk = &modeAsk{kind: "password"}
	case a.setting(actions.KeyModeHint, "") != "true":
		a.modeAsk = &modeAsk{kind: "hint"}
	default:
		a.enterManage()
	}
}

func (a *App) enterManage() { a.viewMode.Store(false); a.modeAsk = nil }

// enterView switches to 查看 mode and closes what would still let the user operate: terminals, assistant
// conversations, file windows, running tests and commands, open forms and the settings.
func (a *App) enterView() {
	a.modeAsk = nil
	a.closeLiveSessions()
	a.viewMode.Store(true)
	a.toastMsg = tr("已切换到查看模式")
}

// liveSessions counts what switching to 查看 mode would close.
func (a *App) liveSessions() int {
	n := len(a.aiParked)
	if a.terms != nil {
		n += len(a.terms.tabs)
	}
	if a.ai != nil {
		n++
	}
	if a.test != nil && a.test.cancel != nil {
		n++
	}
	if a.batch != nil {
		n++
	}
	return n + len(a.fm.wins)
}

func (a *App) closeLiveSessions() {
	if tw := a.terms; tw != nil {
		for i := len(tw.tabs) - 1; i >= 0; i-- {
			tw.closeTab(i)
		}
		tw.waiting = false
	}
	a.closeAI()
	for k, p := range a.aiParked {
		p.stop()
		p.fgClose()
		delete(a.aiParked, k)
	}
	for _, fw := range a.fm.wins {
		fw.mu.Lock()
		w := fw.win
		fw.mu.Unlock()
		if w != nil {
			w.Close()
		}
	}
	a.closeTest()
	if a.batch != nil {
		a.closeBatch()
	}
	a.form, a.settings, a.shr, a.newGrp, a.delHost = nil, nil, nil, nil, nil
	clear(a.sel)
}

// modeButton is the toolbar's eye / wrench: the eye while the window only looks, the wrench while it manages.
func (a *App) modeButton(c *ui.Context, tk *Tokens) {
	svg, tip := iWrench, tr("管理模式：可以进行所有操作。点击切换到查看模式")
	if a.viewOnly() {
		svg, tip = iEye, tr("查看模式：只能查看主机和运行状态。点击切换到管理模式")
	}
	if a.iconButtonCore(c, tk, svg, "", tip, a.viewOnly(), 0, false, true).Clicked() {
		a.toggleMode()
	}
}

// ops greys a control that operates on a server (or changes anything) while the window is in 查看 mode.
func (a *App) ops(el ui.Element) ui.Element {
	if a.viewOnly() {
		el.Disabled(true).Opacity(0.4)
	}
	return el
}
