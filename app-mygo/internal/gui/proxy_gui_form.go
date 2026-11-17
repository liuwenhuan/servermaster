package gui

import (
	"github.com/egoist/mygo/ui"
)

// The jump host list of the server form also offers the proxies that are open to SSH. A server goes through a jump
// host or through a proxy, never both: choosing one clears the other.

// pxgInitForm reads the proxy of the server being edited.
func (a *App) pxgInitForm(f *serverForm, id string) {
	f.jumpSel, f.jumpPrev = f.jump, f.jump
	if id == "" {
		return
	}
	f.proxyID = id
	for _, p := range a.proxyAPI().List() {
		if p.ID == id {
			f.jumpSel, f.jumpPrev = pxgJumpLabel(p), pxgJumpLabel(p)
			f.jump = ""
			return
		}
	}
	f.proxyGone = true
}

// pxgJumpField is the 跳板机 row of the form.
func (a *App) pxgJumpField(c *ui.Context, tk *Tokens, f *serverForm, field func(label, hint string, build func())) {
	opts := []string{""}
	for _, s := range a.servers {
		if s.ID != f.sv.ID {
			opts = append(opts, s.Alias)
		}
	}
	labels := map[string]string{}
	for _, p := range a.pxgSSHProxies() {
		l := pxgJumpLabel(p)
		labels[l] = p.ID
		opts = append(opts, l)
	}
	if len(opts) == 1 {
		return
	}
	hint := ""
	if f.proxyGone && f.jumpSel == "" {
		hint = tr("该代理已不存在，将直连")
	}
	field(tr("跳板机"), hint, func() { ui.Combobox(c, &f.jumpSel, opts).Placeholder(tr("不使用")).MinWidth(0).FillWidth() })
	if f.jumpSel == f.jumpPrev {
		return
	}
	f.jumpPrev = f.jumpSel
	f.proxyGone = false
	if id, ok := labels[f.jumpSel]; ok {
		f.proxyID, f.jump = id, ""
	} else {
		f.proxyID, f.jump = "", f.jumpSel
	}
}
