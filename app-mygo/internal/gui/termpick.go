package gui

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// With 设置 › 网络 › 终端 › 关闭标签页仍保持 tmux 连接 on, closed tabs leave their tmux sessions on the server. The
// first connect of a new tab of that server lists the ones no open tab has and lets the user take one over, start a
// new session, or end the ones not wanted (keptPicker), instead of the tab silently taking one.

// keptPick is the choice a tab shows before it connects.
type keptPick struct {
	list   []sshx.KeptSession
	ending map[string]bool // the sessions being ended
	err    string
}

func (p *keptPick) remove(name string) {
	l := p.list[:0:0]
	for _, s := range p.list {
		if s.Name != name {
			l = append(l, s)
		}
	}
	p.list = l
}

// keptLeft is, on a tab's first connect, the sessions closed tabs left on its server that no open tab has (the
// latest first); nil when there are none or the setting is off.
func (a *App) keptLeft(t *termTab) []sshx.KeptSession {
	t.mu.Lock()
	keep, tried := t.keep, t.adoptTried
	t.adoptTried = true
	t.mu.Unlock()
	if keep == "" || tried || !a.settingBool(keyTermKeepOnClose) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	list, err := a.keptList(ctx, t.serverID)
	if err != nil {
		log.Printf("terminal %s: list tmux sessions: %v", t.serverID, err)
		return nil
	}
	return a.keptReg.free(list)
}

func (a *App) keptList(ctx context.Context, serverID string) ([]sshx.KeptSession, error) {
	if f := a.keptReg.list; f != nil {
		return f(ctx, serverID)
	}
	if a.Core == nil {
		return nil, nil
	}
	return a.Core.KeptDetached(ctx, serverID)
}

func (a *App) keptEnd(ctx context.Context, serverID, name string) error {
	if f := a.keptReg.end; f != nil {
		return f(ctx, serverID, name)
	}
	return a.Core.EndKeptShell(ctx, serverID, name)
}

// keptPicker is the tab's content while it waits for the choice. A click is only noted while the list is drawn and
// carried out after it: taking a session over ends the picker (t.pick = nil), and the rows after the clicked one are
// still drawn in that frame.
func (tw *TermWindow) keptPicker(c *ui.Context, tk *Tokens, t *termTab) {
	p := t.pick
	now := time.Now()
	var take, end string
	newSession := false
	ui.Scroll(c.Key("kp")).Grow(1).Basis(0).MinHeight(0).Children(func() {
		ui.Row(c).Justify(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).MaxWidth(620).Padding(24, 20).Gap(12).Children(func() {
				ui.Text(c, tr("这台服务器上有保留的终端会话")).FontSize(15).FontWeight(600).TextColor(tk.TermFg)
				ui.Text(c, tr("选一个接回，或开一个新会话；不要的会话可以直接结束")).FontSize(12.5).TextColor(tk.TermDim)
				if p.err != "" {
					ui.Text(c, p.err).FontSize(12.5).TextColor(tk.Bad).Selectable()
				}
				for _, s := range p.list {
					switch keptRow(c, tk, p, s, now) {
					case "take":
						take = s.Name
					case "end":
						end = s.Name
					}
				}
				ui.Row(c).Children(func() {
					newSession = ui.Button(c.Key("kp-new"), tr("新会话")).Clicked()
				})
			})
		})
	})
	switch {
	case take != "":
		tw.keptTake(t, take)
	case end != "":
		tw.keptEndOne(t, end)
	case newSession:
		tw.keptNew(t)
	}
}

// keptRow draws one session of the picker p and says which of its buttons was clicked ("take", "end" or "").
func keptRow(c *ui.Context, tk *Tokens, p *keptPick, s sshx.KeptSession, now time.Time) string {
	clicked := ""
	ui.Row(c.Key("kp-"+s.Name)).Padding(10, 12).Gap(12).Radius(8).Border(1, tk.TermLine).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, firstNonEmpty(s.Command, "—")).FontSize(13.5).FontWeight(600).TextColor(tk.TermFg).SingleLine()
			ui.Text(c, s.Path).Font(fontMono).FontSize(11.5).TextColor(tk.TermDim).SingleLine()
			ui.Text(c, fmt.Sprintf(tr("最后活动：%s"), agoText(s.Activity, now))).FontSize(11.5).TextColor(tk.TermDim)
		})
		if p.ending[s.Name] {
			ui.Text(c, tr("正在结束…")).FontSize(12).TextColor(tk.TermDim)
			return
		}
		if ui.Button(c.Key("take-"+s.Name), tr("接回")).Clicked() {
			clicked = "take"
		}
		if ui.Button(c.Key("end-"+s.Name), tr("结束")).Clicked() {
			clicked = "end"
		}
	})
	return clicked
}

// keptTake connects the tab to the session name, unless another tab took it meanwhile.
func (tw *TermWindow) keptTake(t *termTab, name string) {
	mine := t.keepName()
	if got := tw.app.keptReg.take(mine, []string{name}); got != name {
		t.pick.err = tr("这个会话已被另一个标签接回")
		t.pick.remove(name)
		return
	}
	t.mu.Lock()
	t.keep = name
	t.mu.Unlock()
	t.pick = nil
	t.started = time.Now()
	go tw.connect(t)
}

// keptNew connects the tab to a session of its own.
func (tw *TermWindow) keptNew(t *termTab) {
	t.pick = nil
	t.started = time.Now()
	go tw.connect(t)
}

// keptEndOne ends a session left on the server; with none left the tab goes on with a new session.
func (tw *TermWindow) keptEndOne(t *termTab, name string) {
	p := t.pick
	if p.ending == nil {
		p.ending = map[string]bool{}
	}
	p.ending[name], p.err = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := tw.app.keptEnd(ctx, t.serverID, name)
		tw.update(func() {
			if t.pick != p {
				return // chosen or closed meanwhile
			}
			delete(p.ending, name)
			if err != nil {
				p.err = fmt.Sprintf(tr("结束会话失败：%v"), err)
				return
			}
			p.remove(name)
			if len(p.list) == 0 {
				tw.keptNew(t)
			}
		})
	}()
}
