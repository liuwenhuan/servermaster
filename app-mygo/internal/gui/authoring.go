package gui

import (
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// The writing assistants: the settings pages 指令 and 插件 each have a button that opens the assistant in a mode that
// only writes and tests the user's own commands (or plugins). The engine limits the tools (assistant/author.go); here
// are the entry points and the words the panel shows. The conversations are kept under their own key
// (authorTemplateKey, authorPluginKey), apart from every host's, and the record page names them 编写指令 / 编写插件.

// openAuthoring opens (or brings back) the writing assistant of a kind. From the settings it opens beside them: the
// settings stay, so the user sees the list while writing (authorBeside); a window too narrow for both shows the
// assistant over the settings, and closing it goes back to them. Without the settings it opens where the assistant
// always opens.
func (a *App) openAuthoring(kind assistant.ScopeKind) {
	if a.denyView() {
		return
	}
	sc := assistant.Scope{Kind: kind}
	if a.settings == nil {
		a.openAssistant(sc)
		return
	}
	key := scopeKey(sc)
	if a.ai != nil && scopeKey(a.ai.scope) == key {
		return
	}
	a.parkAI() // another conversation (a writing one of the other kind) is set aside alive, as everywhere
	// The settings cover the docked terminals, but closing them would show the terminals beside this assistant: they
	// are set aside like everywhere an assistant opens (termswap.go). The settings decide the width here.
	a.stowTerminals()
	if back := a.aiParked[key]; back != nil {
		delete(a.aiParked, key)
		back.slotW = 0
		a.ai = back
		return
	}
	a.ai = a.newAIPanel(sc, a.update, nil, nil)
}

// minSettingsBeside is the narrowest the settings may get with the writing assistant docked beside them.
const minSettingsBeside = 520

// authorWithSettings says whether the assistant is open together with the settings (only a writing assistant
// opened from them is: every other opener closes the settings).
func (a *App) authorWithSettings() bool { return a.settings != nil && a.ai != nil }

// authorBeside says whether the writing assistant is docked beside the settings in a window w wide; when it is open
// with the settings but this is false, it covers them (the narrow-window rule of every panel).
func (a *App) authorBeside(w float32) bool {
	return a.authorWithSettings() && w >= layout.DockBreakpoint && w-a.sheetWidth() >= minSettingsBeside
}

// settingsWithAuthor is the settings page with, when it fits, the writing assistant docked at its right. Closing the
// settings leaves the assistant open, docked beside the servers like any assistant (nothing of the conversation is
// lost); closing the assistant leaves the settings as they were.
func (a *App) settingsWithAuthor(c *ui.Context, tk *Tokens, w float32) {
	if !a.authorBeside(w) {
		a.settingsPage(c, tk, w)
		return
	}
	sw := a.sheetWidth()
	ui.Row(c.Key("settings-author")).Grow(1).Basis(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() { a.settingsPage(c, tk, w-sw) })
		ui.Row(c.Key("sheetwrap")).Shrink(0).AlignItems(ui.Stretch).Children(func() {
			a.panel(c, tk, sw, true)
			a.sheetGrip(c, tk)
		})
	})
}

// templatesChanged has the 指令 page read the list again after an action changed the commands (the writing assistant
// saved one, or MCP, the command line …).
func (a *App) templatesChanged(ev actions.Event) {
	if ev.Err != "" || ev.Verdict == "denied" {
		return
	}
	switch ev.Action {
	case "template.save", "template.create", "template.delete", "template.restore":
	default:
		return
	}
	a.update(func() {
		if a.settings != nil && a.settings.tpl != nil {
			a.settings.tpl.loaded = false
		}
	})
}

// authorButton is the button at the top of the 指令 and 插件 pages.
func (a *App) authorButton(c *ui.Context, tk *Tokens, kind assistant.ScopeKind) {
	tip := tr("打开只用来编写和测试指令的 AI 助手")
	if kind == assistant.ScopeAuthorPlugin {
		tip = tr("打开只用来编写插件的 AI 助手")
	}
	if smallButton(c, tk, tr("用 AI 助手编写"), iChat).Tooltip(tip).Clicked() {
		a.openAuthoring(kind)
	}
}

// aiTitle is the title of the assistant panel.
func aiTitle(p *aiPanel) string {
	switch p.scope.Kind {
	case assistant.ScopeAuthorTemplate:
		return tr("指令编写助手")
	case assistant.ScopeAuthorPlugin:
		return tr("插件编写助手")
	}
	return tr("助手")
}

// authorTip is the tooltip of the scope chip of a writing assistant ("" for the others).
func authorTip(k assistant.ScopeKind) string {
	switch k {
	case assistant.ScopeAuthorTemplate:
		return tr("这个助手只能编写、检查和试运行指令；在服务器上试运行要你指定主机并确认")
	case assistant.ScopeAuthorPlugin:
		return tr("这个助手只能编写和检查插件，不能操作服务器")
	}
	return ""
}

// authorIntro is the first line of an empty conversation of a writing assistant.
func authorIntro(k assistant.ScopeKind) string {
	if k == assistant.ScopeAuthorPlugin {
		return tr("我只帮你编写插件：按规范写好文件、检查，再交给你确认导入。安装和启用由你在插件页完成，我不能操作服务器。")
	}
	return tr("我只帮你编写和测试指令：按规范写好、检查、试渲染，你确认后保存；要在服务器上试运行时，由你指定一台测试主机并确认。其他运维操作请用普通的 AI 助手。")
}

// authorHint is the line under a page's description that says the assistant can write this for the user.
func authorHint(c *ui.Context, tk *Tokens, text string) {
	ui.Row(c.Key("author-hint")).Gap(6).AlignItems(ui.Start).Children(func() {
		ui.Icon(c, iChat).FontSize(13).TextColor(tk.Accent).Shrink(0).Margin(2, 0, 0, 0)
		ui.Text(c, text).FontSize(12.5).TextColor(tk.Muted).Grow(1).Basis(0).MinWidth(0)
	})
}
