package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/ipc"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// --- the approval policy ---

// autoApprove says whether the settings approve this request without asking the user. source is "assistant" for
// the in-app assistant and anything else ("mcp", "cli") for an external caller. High-risk requests also need the
// separate high-risk switch.
func (a *App) autoApprove(source string, r actions.Request) bool {
	key := keyApproveExternal
	if source == "assistant" {
		if !actions.AssistantGlobalAuto {
			return false // the level of each conversation decides (assistant.Approval)
		}
		key = keyApproveAssistant
	}
	max := slices.Index(approveLevels, a.setting(key, "off")) - 1 // off -> -1 (nothing), read -> Low, …
	if max < 0 || int(r.Level) > max {
		return false
	}
	if r.Level == risk.High && !a.settingBool(keyApproveHighOK) {
		return false
	}
	return true
}

// --- questions to the user from other goroutines ---

const (
	askConfirm = iota
	askSecret
)

type askResult struct {
	err    error
	secret string
}

// ask is one question waiting for the user: an approval or a secret. typed is the input of the dialog (main
// thread only).
type ask struct {
	kind     int
	req      actions.Request
	prompt   string
	note     string // the explanation under the title of a secret question; "" is the one for external callers
	done     chan askResult
	answered bool // under extState.mu
	typed    string
	sent     time.Time
}

// finish answers a question once; later answers (a double click, the timeout) are ignored.
func (a *App) finish(k *ask, r askResult) {
	e := a.extS()
	e.mu.Lock()
	defer e.mu.Unlock()
	if k.answered {
		return
	}
	k.answered = true
	k.done <- r
}

const defaultAskTimeout = 5 * time.Minute

func (a *App) askTimeout() time.Duration {
	e := a.extS()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.timer > 0 {
		return e.timer
	}
	return defaultAskTimeout
}

// waitAsk queues a question, shows the window, and blocks until it is answered, the context ends or the time is up.
func (a *App) waitAsk(ctx context.Context, k *ask) (askResult, error) {
	e := a.extS()
	k.done = make(chan askResult, 1)
	k.sent = time.Now()
	e.mu.Lock()
	e.asks = append(e.asks, k)
	e.mu.Unlock()
	a.update(func() {
		if a.Win != nil {
			a.Win.Show()
			a.Win.Focus()
		}
	})
	t := time.NewTimer(a.askTimeout())
	defer t.Stop()
	var res askResult
	var err error
	select {
	case res = <-k.done:
	case <-ctx.Done():
		err = ctx.Err()
	case <-t.C:
		err = actions.ErrDenied
	}
	a.finish(k, askResult{}) // closes the question if it is still open
	e.mu.Lock()
	if i := slices.Index(e.asks, k); i >= 0 {
		e.asks = slices.Delete(e.asks, i, i+1)
	}
	e.mu.Unlock()
	a.update(func() {})
	return res, err
}

func (a *App) frontAsk() (*ask, int) {
	e := a.extS()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.asks) == 0 {
		return nil, 0
	}
	return e.asks[0], len(e.asks)
}

// confirmExternal asks the user to approve a request of an external caller and blocks until they answer. Refusal
// and the 5-minute timeout are actions.ErrDenied.
func (a *App) confirmExternal(ctx context.Context, r actions.Request) error {
	res, err := a.waitAsk(ctx, &ask{kind: askConfirm, req: r})
	if err != nil {
		return err
	}
	return res.err
}

// AskSecret asks the user to type a secret in a dialog of the window. The text is never logged.
func (a *App) AskSecret(ctx context.Context, prompt string) (string, error) {
	return a.askSecretNote(ctx, prompt, "")
}

// askSecretNote is AskSecret with an explanation of its own under the title.
func (a *App) askSecretNote(ctx context.Context, prompt, note string) (string, error) {
	res, err := a.waitAsk(ctx, &ask{kind: askSecret, prompt: prompt, note: note})
	if err != nil {
		return "", err
	}
	return res.secret, res.err
}

// maskedArgs is the arguments of a request as JSON with the values of secret parameters hidden.
func maskedArgs(r actions.Request) string {
	m := map[string]any{}
	for k, v := range r.Args {
		m[k] = v
	}
	for _, p := range r.Action.Params {
		if p.Type == actions.Secret {
			if _, ok := m[p.Name]; ok {
				m[p.Name] = "***"
			}
		}
	}
	b, _ := json.MarshalIndent(m, "", " ")
	return string(b)
}

func callerLabel(r actions.Request) string {
	who := tr("外部程序")
	switch r.Source {
	case "mcp":
		who = "MCP"
	case "cli":
		who = tr("命令行")
	case "assistant":
		who = tr("助手")
	}
	if r.Token != "" {
		return fmt.Sprintf(tr("%s · 令牌 %s"), who, r.Token)
	}
	return who
}

// extDialog draws the question at the front of the queue above everything.
func (a *App) extDialog(c *ui.Context, tk *Tokens, w float32) {
	k, n := a.frontAsk()
	if k == nil {
		return
	}
	w, h := safeSize(c) // the room the bars and the keyboard leave
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		back.Children(func() {
			panel := a.dialogSurface(ui.Column(c.Key(fmt.Sprintf("ext-ask-%p", k))).Width(min(480, w-32)).MaxHeight(h-32).Radius(14), tk).Border(1, tk.Line).Clip().
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn())
			panel.Children(func() {
				if k.kind == askSecret {
					a.secretBody(c, tk, k, n)
				} else {
					a.confirmBody(c, tk, k, n, h)
				}
			})
		})
	})
}

func askHeader(c *ui.Context, tk *Tokens, title, who string, n int) {
	ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
		ui.Icon(c, iShield).FontSize(16).TextColor(tk.Accent)
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, title).FontWeight(650).FontSize(14)
			ui.Text(c, who).FontSize(11.5).TextColor(tk.Muted).SingleLine()
		})
		if n > 1 {
			ui.Textf(c, tr("还有 %d 个在等待"), n-1).FontSize(11.5).TextColor(tk.Faint)
		}
	})
}

func (a *App) confirmBody(c *ui.Context, tk *Tokens, k *ask, n int, h float32) {
	r := k.req
	high := r.Level == risk.High
	askHeader(c, tk, tr("外部程序请求执行操作"), callerLabel(r), n)
	ui.Scroll(c).MaxHeight(max(min(380, h-170), 80)).Children(func() {
		ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				fg, bg, label := tk.Warn, tk.WarnWeak, tr("会修改数据")
				if high {
					fg, bg, label = tk.Bad, tk.BadWeak, tr("高风险")
				}
				ui.Text(c, label).FontSize(11.5).FontWeight(650).TextColor(fg).Background(bg).Padding(2, 8).Radius(999)
				ui.Text(c, r.Action.Name()).Font(fontMono).FontSize(12).TextColor(tk.Muted).SingleLine()
			})
			ui.Text(c, r.Describe).FontSize(13.5).FontWeight(600).Selectable()
			if len(r.Args) > 0 {
				ui.Text(c, maskedArgs(r)).Font(fontMono).FontSize(11.5).Padding(8, 10).Background(tk.Sunken).Radius(8).Selectable()
			}
			if high {
				ui.Text(c, fmt.Sprintf(tr("这是高风险操作。要批准，请输入动作名 %s："), r.Action.Name())).FontSize(12).TextColor(tk.Bad)
				ui.TextInput(c, &k.typed).Placeholder(r.Action.Name()).Font(fontMono).FontSize(12.5)
			}
		})
	})
	ok := !high || strings.TrimSpace(k.typed) == r.Action.Name()
	ui.Row(c).Padding(10, 16).Gap(8).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		if smallButton(c, tk, tr("拒绝"), nil).Clicked() {
			a.finish(k, askResult{err: actions.ErrDenied})
		}
		if ok {
			if accentButton(c, tk, tr("批准"), iCheck).Clicked() {
				a.finish(k, askResult{})
			}
		} else {
			smallButton(c, tk, tr("批准"), nil)
		}
	})
}

func (a *App) secretBody(c *ui.Context, tk *Tokens, k *ask, n int) {
	askHeader(c, tk, tr("需要输入密码或密钥"), k.prompt, n)
	ui.Column(c).Padding(14, 16).Gap(8).Children(func() {
		note := k.note
		if note == "" {
			note = tr("外部程序请求使用一个密码。它只在本机应用里输入，不会写入记录。")
		}
		ui.Text(c, note).FontSize(12).TextColor(tk.Muted).LineHeight(1.45)
		submitted := ui.TextInput(c, &k.typed).Password().AutoFocus().Submitted()
		if submitted && k.typed != "" {
			a.finish(k, askResult{secret: k.typed})
			k.typed = ""
		}
	})
	ui.Row(c).Padding(10, 16).Gap(8).Justify(ui.End).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		if smallButton(c, tk, tr("取消"), nil).Clicked() {
			k.typed = ""
			a.finish(k, askResult{err: actions.ErrDenied})
		}
		if accentButton(c, tk, tr("确定"), iCheck).Clicked() && k.typed != "" {
			a.finish(k, askResult{secret: k.typed})
			k.typed = ""
		}
	})
}

// --- the control channel ---

// controlPath is the socket path (tests set their own).
func (a *App) controlPath() string {
	e := a.extS()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sock != "" {
		return e.sock
	}
	return ipc.SocketPath()
}

// syncControl starts or stops the control server to match the mcp.enabled setting.
func (a *App) syncControl() {
	if a.Core == nil || a.Core.Store == nil {
		return
	}
	want := a.settingBool(keyMCPEnabled)
	e := a.extS()
	e.mu.Lock()
	srv := e.srv
	e.mu.Unlock()
	switch {
	case want && srv == nil:
		s := ipc.NewServer(extBackend{a})
		err := s.Listen(a.controlPath())
		e.mu.Lock()
		if err != nil {
			e.err = err.Error()
			log.Printf("control channel: %v", err)
		} else {
			e.err, e.srv = "", s
		}
		e.mu.Unlock()
	case !want && srv != nil:
		e.mu.Lock()
		e.srv, e.err = nil, ""
		e.mu.Unlock()
		srv.Close()
	case !want:
		e.mu.Lock()
		e.err = ""
		e.mu.Unlock()
	}
}

// StopControl closes the control channel (the app is quitting).
func (a *App) StopControl() {
	e := a.extS()
	e.mu.Lock()
	srv := e.srv
	e.srv = nil
	e.mu.Unlock()
	if srv != nil {
		srv.Close()
	}
}

// controlStatus says whether the channel is listening and, if not, why.
func (a *App) controlStatus() (listening bool, errMsg string) {
	e := a.extS()
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.srv != nil, e.err
}

// extBackend is the app as the control server sees it.
type extBackend struct{ a *App }

func (b extBackend) Registry() *actions.Registry { return b.a.actionRegistry() }

func (b extBackend) Caller(token string) (actions.Caller, error) {
	t, ok := b.a.tokenStore().Verify(token)
	if !ok {
		return actions.Caller{}, errors.New("unknown or revoked access token")
	}
	return actions.Caller{
		Source:  "mcp",
		Token:   t.Name,
		Allow:   t.Allow,
		Auto:    func(r actions.Request) bool { return b.a.autoApprove("mcp", r) },
		Approve: b.a.confirmExternal,
	}, nil
}

func (b extBackend) AllowSecrets() bool { return b.a.settingBool(keyMCPAllowSecrets) }
func (b extBackend) AskSecret(ctx context.Context, prompt string) (string, error) {
	return b.a.AskSecret(ctx, prompt)
}
