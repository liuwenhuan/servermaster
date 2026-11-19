package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/geoip"
	"github.com/vpsmaster/app-mygo/internal/store"
)

var authTypes = []string{"password", "key", "agent"}

// serverForm is the add/edit sheet (F1). Credentials go to the keychain on save and are never shown again.
type serverForm struct {
	sv          store.Server
	editing     bool
	port        float64
	authIdx     int
	lastAuth    int      // the way to authenticate of the previous frame
	keysScanned bool     // ~/.ssh was read for key files
	keyFiles    []string // the private key files found there
	osIdx       int
	password    string
	passphrase  string
	jump        string // alias of the jump host, "" = none
	proxyID     string // proxy the SSH connection goes through, "" = none (excludes jump)
	proxyGone   bool   // the server's proxy no longer exists
	jumpSel     string // what the jump host list shows: a server alias or a proxy entry
	jumpPrev    string

	// Provider, country and city follow the address: once the user stops typing it, the IP database fills them in,
	// unless the user already wrote something of their own there.
	geoHost  string    // the host as last seen in the field
	geoSince time.Time // since when it has been that
	geoDone  string    // the host the database was asked about
	geoBusy  bool
	geoAuto  geoip.Info // what was filled in, to tell it from what the user typed
	geoNote  string

	keyAsked bool   // the type and fingerprint of the key in the keychain were asked for
	keyInfo  string // "ssh-ed25519 SHA256:…" of the key in the keychain, "" while unknown
	keyBusy  bool   // a key is being replaced

	busy      string // "", "probe", "save"
	probe     *core.ProbeResult
	probeErr  string
	err       string
	confirm   bool // delete confirmation shown
	bill      *billForm
	focusCred bool // opened by 去填写: the password box (or key path) takes the focus
}

func (a *App) openForm(id string) {
	if a.denyView() {
		return
	}
	f := &serverForm{port: 22, sv: store.Server{Port: 22, Username: "root", AuthType: "password"}}
	f.authIdx = 0 // a new server logs in with a password; a key is one click away
	if g := a.currentGroup(); g != "" {
		f.sv.Group = g
	}
	if s, ok := a.Core.Server(id); ok {
		f.sv, f.editing, f.port = s, true, float64(s.Port)
		for i, t := range authTypes {
			if t == s.AuthType {
				f.authIdx = i
			}
		}
		if s.OSFamily == "windows" {
			f.osIdx = 1
		}
		if j, ok := a.Core.Server(s.JumpID); ok {
			f.jump = j.Alias
		}
		a.pxgInitForm(f, s.ProxyID)
	}
	f.geoHost, f.geoDone = strings.TrimSpace(f.sv.Host), strings.TrimSpace(f.sv.Host) // an existing server is not looked up again
	a.takeSlot()
	a.initBillingForm(f)
	a.form = f
}

// formInnerWidth is the width of the form's fields: the sheet, or the window when that is narrower (a phone), less the
// padding of the body.
func (a *App) formInnerWidth() float32 {
	w := a.sheetWidth()
	if win := a.sizes().winW; win > 0 {
		w = min(w, win)
	}
	return w - 28
}

// openFormCred opens the edit form of a server that lacks its password or private key, with the credential box focused.
func (a *App) openFormCred(id string) {
	if a.denyView() {
		return
	}
	a.openForm(id)
	if a.form != nil {
		a.form.focusCred = true
	}
}

func (a *App) currentGroup() string {
	if a.groupIdx > 0 && a.groupIdx <= len(a.groups) {
		return a.groups[a.groupIdx-1]
	}
	return ""
}

// formServer assembles the server from the form fields.
func (a *App) formServer(f *serverForm) store.Server {
	sv := f.sv
	sv.Port = int(f.port)
	sv.AuthType = authTypes[f.authIdx]
	sv.OSFamily = []string{"linux", "windows"}[f.osIdx]
	sv.JumpID, sv.ProxyID = "", f.proxyID
	if f.proxyGone {
		sv.ProxyID = "" // the proxy is gone: direct
	}
	for _, s := range a.servers {
		if f.proxyID == "" && s.Alias == f.jump && s.ID != sv.ID {
			sv.JumpID = s.ID
		}
	}
	for _, p := range []*string{&sv.Alias, &sv.Host, &sv.Username, &sv.KeyPath, &sv.Group, &sv.RenewURL, &sv.ConsoleURL, &sv.Provider, &sv.City, &sv.Country} {
		*p = strings.TrimSpace(*p)
	}
	sv.Country = strings.ToUpper(sv.Country)
	return sv
}

func (a *App) formSheet(c *ui.Context, tk *Tokens, width float32, docked bool) {
	f := a.form
	sheet := a.surface(ui.Column(c.Key("form")).Width(width).Shrink(0), tk)
	if docked {
		sheet.BorderWidth(0, 0, 0, 1).BorderColor(tk.Line).Transition(dockIn(true))
	} else {
		sheet.Grow(1).Transition(dockIn(false))
	}
	sheet.Children(func() {
		ui.Row(c).Height(48).Padding(0, 8, 0, 14).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
			title := tr("添加服务器")
			if f.editing {
				title = tr("编辑 ") + f.sv.Alias
			}
			ui.Text(c, title).FontWeight(650).FontSize(14).Grow(1).SingleLine()
			if a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
				a.form = nil
			}
		})
		ui.Scroll(c).Grow(1).Basis(0).Children(func() {
			ui.Column(c).Padding(14).Gap(12).Children(func() { a.formFields(c, tk, f) })
		})
		ui.Row(c).Padding(10, 14).GapX(8).GapY(8).Wrap().AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
			save := ui.PrimaryButton(c, tr("保存")).Disabled(f.busy != "")
			if save.Clicked() {
				a.saveForm(f)
			}
			probe := ui.Button(c, tr("测试连接")).Disabled(f.busy != "")
			if probe.Clicked() {
				a.probeForm(f)
			}
			if f.busy != "" {
				ui.Spinner(c)
			}
			a.formStatus(c, tk, f)
			ui.Spacer(c)
			if f.editing {
				label := tr("移除")
				if f.confirm {
					label = tr("确认移除")
				}
				del := ui.ButtonBase(c).Height(30).Padding(0, 14).Radius(7).Cursor(ui.CursorPointer).Center().Background(tk.Bad)
				if f.confirm || del.Hovered() {
					del.Background(tk.Bad.Alpha(0.82))
				}
				del.Children(func() { ui.Text(c, label).TextColor(ui.RGBA(1, 1, 1, 1)).FontWeight(600) })
				if del.Clicked() {
					if f.confirm {
						a.deleteServer(f.sv.ID)
					} else {
						f.confirm = true
					}
				}
			}
		})
	})
}

func (a *App) formFields(c *ui.Context, tk *Tokens, f *serverForm) {
	field := func(label string, hint string, build func()) {
		ui.Column(c.Key(label)).Gap(5).Children(func() {
			ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(tk.Muted)
			build()
			if hint != "" {
				ui.Text(c, hint).FontSize(11.5).TextColor(tk.Faint)
			}
		})
	}
	mono := func(e ui.Element) ui.Element { return e.Font(fontMono).FontSize(12.5) }
	a.autoGeo(c, f)

	groups := append([]string(nil), a.groups...)
	ui.Row(c.Key("name-group")).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			field(tr("名称"), "", func() { ui.TextInput(c, &f.sv.Alias).AutoFocus() })
		})
		ui.Column(c).Width(max(146, (a.sheetWidth()-28-10)/3)).Shrink(0).Children(func() { // about a third of the row, never narrower than its arrow needs
			field(tr("分组"), "", func() { ui.Combobox(c, &f.sv.Group, groups).Placeholder(tr("未分组")).FillWidth() })
		})
	})
	field(tr("系统"), "", func() { ui.Segmented(c, &f.osIdx, "Linux", "Windows (OpenSSH)") })
	ui.Row(c).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			field(tr("主机"), "", func() { mono(ui.TextInput(c, &f.sv.Host)).Placeholder(tr("请填写IP或域名")) })
		})
		ui.Column(c).Width(110).Children(func() {
			field(tr("端口"), "", func() { ui.NumberInput(c, &f.port, 1, 65535, 1) })
		})
	})
	// Row 1: the user name label beside the way to authenticate; row 2: the two inputs under them.
	// The way to authenticate is a Segmented that does not shrink, so it gets its own line when the width is short.
	ui.Row(c.Key("user-auth-head")).GapX(10).GapY(6).Wrap().AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("用户名")).FontSize(12).FontWeight(600).TextColor(tk.Muted).Width(96).Shrink(0)
		ui.Row(c).Grow(1).Basis(250).MinWidth(0).Children(func() {
			ui.Segmented(c, &f.authIdx, tr("密码"), tr("私钥"), "ssh-agent")
		})
	})
	if f.authIdx != f.lastAuth { // switched to a private key with no path yet: the usual key file is filled in
		f.lastAuth = f.authIdx
		if authTypes[f.authIdx] == "key" && strings.TrimSpace(f.sv.KeyPath) == "" {
			if !f.keysScanned {
				f.keysScanned, f.keyFiles = true, sshKeyFiles()
			}
			if len(f.keyFiles) > 0 {
				f.sv.KeyPath = f.keyFiles[0]
			}
		}
	}
	// What goes with the user name: the password, the private key (a path, or one picked from ~/.ssh) or the note about
	// ssh-agent.
	credential := func() {
		switch authTypes[f.authIdx] {
		case "password":
			pw := mono(ui.TextInput(c, &f.password).Password()) // the same height as the user name beside it
			if f.focusCred {
				pw.AutoFocus()
				f.focusCred = false
			}
		case "key":
			if f.keyInKeychain() {
				a.keychainKey(c, tk, f)
			} else {
				a.keyPathField(c, tk, f)
			}
		case "agent":
			ui.Text(c, tr("使用 ssh-agent 中已加载的密钥")).FontSize(12).TextColor(tk.Muted)
		}
	}
	if authTypes[f.authIdx] == "password" { // a short password box fits beside the user name
		ui.Row(c.Key("user-auth")).Gap(10).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Width(96).Shrink(0).Children(func() { mono(ui.TextInput(c, &f.sv.Username)) })
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(5).Children(credential)
		})
	} else { // a key path or a note needs the whole line: the user name goes above it
		ui.Column(c.Key("user-auth")).Gap(8).Children(func() {
			ui.Column(c.Key("user-only")).MaxWidth(220).Children(func() { mono(ui.TextInput(c, &f.sv.Username)) })
			ui.Column(c.Key("cred")).MinWidth(0).Gap(5).Children(credential)
		})
	}
	if authTypes[f.authIdx] == "key" {
		field(tr("私钥口令"), "", func() { ui.TextInput(c, &f.passphrase).Password() })
	}
	a.pxgJumpField(c, tk, f, field)

	// Host key status.
	if f.sv.HostKeyFP != "" || f.probe != nil {
		fp, state, col := f.sv.HostKeyFP, tr("已确认"), tk.OK
		if f.probe != nil && f.probe.Fingerprint != "" && f.probe.Fingerprint != f.sv.HostKeyFP {
			fp = f.probe.Fingerprint
			if f.sv.HostKeyFP == "" {
				state, col = tr("首次连接，保存后信任"), tk.Accent
			} else {
				state, col = tr("与已保存的不同！"), tk.Bad
			}
		}
		field(tr("主机指纹"), "", func() {
			ui.Row(c).Gap(8).Padding(7, 10).Radius(7).Background(tk.Sunken).Children(func() {
				ui.Text(c, fp).Font(fontMono).FontSize(11.5).Grow(1).MinWidth(0).SingleLine().Selectable()
				ui.Text(c, state).FontSize(11.5).TextColor(col).Shrink(0)
			})
		})
	}
	ui.Row(c.Key("geo-head")).Gap(8).Margin(6, 0, 0, 0).Children(func() {
		ui.Text(c, tr("服务商（可选）")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
		switch {
		case f.geoBusy:
			ui.Text(c, tr("正在根据 IP 识别…")).FontSize(11.5).TextColor(tk.Faint)
		case f.geoNote != "":
			ui.Text(c, f.geoNote).FontSize(11.5).TextColor(tk.Faint)
		}
	})
	ui.Row(c).Gap(10).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			field(tr("服务商"), "", func() { ui.TextInput(c, &f.sv.Provider) })
		})
		ui.Column(c).Width(70).Children(func() {
			field(tr("国家"), "", func() { ui.TextInput(c, &f.sv.Country) })
		})
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			field(tr("城市"), "", func() { ui.TextInput(c, &f.sv.City) })
		})
	})
	field(tr("续费页面"), "", func() { mono(ui.TextInput(c, &f.sv.RenewURL).Placeholder("https://")) })
	field(tr("控制台"), "", func() { mono(ui.TextInput(c, &f.sv.ConsoleURL).Placeholder("https://")) })
	a.billingFields(c, tk, f)
	field(tr("备注"), "", func() { ui.TextArea(c, &f.sv.Note).Height(60) })
}

// autoGeo looks the host up in the IP database once it has stopped changing, and fills the provider, country and
// city fields that are still empty or still hold what an earlier lookup put there.
func (a *App) autoGeo(c *ui.Context, f *serverForm) {
	host := strings.TrimSpace(f.sv.Host)
	if host != f.geoHost {
		f.geoHost, f.geoSince = host, c.Now()
	}
	if host == f.geoDone || f.geoBusy || !geoip.Lookupable(host) {
		return
	}
	if wait := geoDebounce - c.Now().Sub(f.geoSince); wait > 0 {
		c.After(wait)
		return
	}
	f.geoBusy = true
	lookup := a.geoLookup
	if lookup == nil {
		lookup = geoip.Lookup
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		info, err := lookup(ctx, host)
		a.update(func() {
			f.geoBusy, f.geoDone = false, host
			if err != nil || info.Empty() {
				f.geoNote = ""
				return
			}
			if strings.TrimSpace(f.sv.Host) != host {
				return // typed on meanwhile: the next frame asks about the new address
			}
			fill := func(dst *string, v, auto string) {
				if v != "" && (strings.TrimSpace(*dst) == "" || *dst == auto) {
					*dst = v
				}
			}
			fill(&f.sv.Provider, info.Provider, f.geoAuto.Provider)
			fill(&f.sv.Country, info.Country, f.geoAuto.Country)
			fill(&f.sv.City, info.City, f.geoAuto.City)
			f.geoAuto = info
			f.geoNote = tr("已根据 IP 识别，可以修改")
		})
	}()
}

const geoDebounce = 700 * time.Millisecond

// formStatus is what the last probe, save or check said, right of the buttons it came from: green when the
// connection worked, red otherwise.
func (a *App) formStatus(c *ui.Context, tk *Tokens, f *serverForm) {
	if f.busy != "" {
		return
	}
	msg, col := "", tk.Bad
	switch {
	case firstNonEmpty(f.probeErr, f.err) != "":
		msg = firstNonEmpty(f.probeErr, f.err)
	case f.probe != nil:
		msg, col = fmt.Sprintf(tr("连接成功 · %s · %d ms"), orDash(f.probe.OS), f.probe.Elapsed.Milliseconds()), tk.OK
	}
	if msg == "" {
		return
	}
	ui.Icon(c.Key("fs-i"), map[bool]*ui.SVG{true: iCheck, false: iInfo}[col == tk.OK]).FontSize(14).TextColor(col).Shrink(0)
	ui.Text(c.Key("fs-t"), msg).FontSize(12.5).TextColor(col).MaxLines(2).Shrink(1).MinWidth(0).Tooltip(msg)
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

func (a *App) validate(sv store.Server) string {
	switch {
	case sv.Alias == "":
		return tr("请填写名称")
	case sv.Host == "":
		return tr("请填写主机")
	case sv.Username == "":
		return tr("请填写用户名")
	case sv.AuthType == "key" && sv.KeyPath == "":
		return tr("请填写私钥文件")
	case sv.AuthType == "key" && sv.KeyPath == core.KeyInKeychain && sv.ID == "":
		return tr("请填写私钥文件") // a new server has no key in the keychain yet
	}
	for _, s := range a.servers {
		if s.Alias == sv.Alias && s.ID != sv.ID {
			return fmt.Sprintf(tr("已有名为「%s」的服务器"), sv.Alias)
		}
	}
	return ""
}

func (a *App) probeForm(f *serverForm) {
	sv := a.formServer(f)
	if msg := a.validate(sv); msg != "" {
		f.err = msg
		return
	}
	f.busy, f.err, f.probeErr, f.probe = "probe", "", "", nil
	cred := core.Credentials{Password: f.password, Passphrase: f.passphrase}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		res, err := a.Core.Probe(ctx, sv, cred)
		a.update(func() {
			f.busy = ""
			f.probe = &res
			if err != nil {
				f.probeErr = tr("连接失败：") + shortErr(err.Error())
			}
		})
	}()
}

func (a *App) saveForm(f *serverForm) {
	if a.denyView() {
		return
	}
	sv := a.formServer(f)
	if msg := a.validate(sv); msg != "" {
		f.err = msg
		return
	}
	if sv.ID == "" {
		sv.ID = core.NewID(sv.Alias) // the billing row needs the id before SaveServer would make one
	}
	if f.bill != nil {
		if msg := f.bill.validate(); msg != "" {
			f.err = msg
			return
		}
	}
	if f.probe != nil && f.probe.Fingerprint != "" && (sv.HostKeyFP == "" || !f.editing) {
		sv.HostKeyFP = f.probe.Fingerprint // the user saw it in the form: trust on first use
	}
	f.busy, f.err = "save", ""
	cred := core.Credentials{Password: f.password, Passphrase: f.passphrase}
	go func() {
		list, err := a.Core.SaveServer(context.Background(), sv, cred)
		if err == nil {
			err = a.saveBilling(f, sv.ID)
		}
		a.update(func() {
			f.busy = ""
			if err != nil {
				f.err = err.Error()
				return
			}
			a.setServers(list)
			a.refreshBilling()
			a.form = nil
		})
	}()
}

func (a *App) deleteServer(id string) {
	if a.denyView() {
		return
	}
	go func() {
		list, err := a.Core.DeleteServer(context.Background(), id)
		a.update(func() {
			if err != nil {
				if a.form != nil {
					a.form.err = err.Error()
				}
				return
			}
			delete(a.snaps, id)
			delete(a.trafficCache, id)
			a.setServers(list)
			a.refreshBilling()
			a.form = nil
			if a.detail == id {
				a.detail = ""
			}
		})
	}()
}

// update runs fn on the main thread and rebuilds the view (directly in tests).
func (a *App) update(fn func()) {
	if a.Win != nil {
		a.Win.Update(fn)
		return
	}
	if a.testUpdate != nil {
		a.testUpdate(fn)
	}
}

// keyInKeychain says the server's private key is kept in the system keychain (not a file path).
func (f *serverForm) keyInKeychain() bool { return f.editing && f.sv.KeyPath == core.KeyInKeychain }

// keychainKey is the key row of a server whose private key lives in the keychain: what it is, and how to replace it or
// to use a key file instead. The key itself is never shown.
func (a *App) keychainKey(c *ui.Context, tk *Tokens, f *serverForm) {
	a.askKeyInfo(f)
	ui.Row(c.Key("kc-row")).Gap(8).Padding(7, 10).Radius(7).Background(tk.Sunken).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iCheck).FontSize(14).TextColor(tk.OK).Shrink(0)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			ui.Text(c, tr("私钥已保存在系统钥匙串")).FontSize(12.5).SingleLine()
			if f.keyInfo != "" {
				ui.Text(c, f.keyInfo).Font(fontMono).FontSize(11).TextColor(tk.Faint).SingleLine().Selectable()
			}
		})
	})
	ui.Row(c.Key("kc-btns")).Gap(8).Children(func() {
		if ui.Button(c.Key("kc-replace"), tr("替换私钥…")).Disabled(f.keyBusy || f.busy != "").Clicked() {
			a.replaceKey(f)
		}
		if ui.Button(c.Key("kc-path"), tr("改用私钥文件路径")).Disabled(f.keyBusy).Clicked() {
			f.sv.KeyPath, f.keyInfo, f.keyAsked = "~/.ssh/id_ed25519", "", false
		}
	})
}

// askKeyInfo reads the kind and fingerprint of the stored key once, through the same action the assistant uses.
func (a *App) askKeyInfo(f *serverForm) {
	if f.keyAsked {
		return
	}
	f.keyAsked = true
	cur, ok := a.Core.Server(f.sv.ID)
	if !ok {
		return
	}
	go func() {
		m, err := a.formAction("server.get", map[string]any{"alias": cur.Alias})
		a.update(func() {
			if err == nil && igStr(m, "key_fingerprint") != "" {
				f.keyInfo = igStr(m, "key_type") + " " + igStr(m, "key_fingerprint")
			}
		})
	}()
}

// formAction runs an action as the window: the click is the approval.
func (a *App) formAction(name string, args map[string]any) (map[string]any, error) {
	return a.formActionCtx(context.Background(), name, args)
}

func (a *App) formActionCtx(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	raw, _ := json.Marshal(args)
	c := actions.Caller{Source: "gui", Approve: func(context.Context, actions.Request) error { return nil }}
	res, err := a.actionRegistry().Call(ctx, c, name, raw)
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	if res.Data != nil {
		b, _ := json.Marshal(res.Data)
		_ = json.Unmarshal(b, &m)
	}
	return m, nil
}

// replaceKey asks for a key file and stores it in the keychain with server.update (key_file): the same action, risk
// and audit as when the assistant does it. The file is read here, on this machine.
func (a *App) replaceKey(f *serverForm) {
	cur, ok := a.Core.Server(f.sv.ID)
	if !ok {
		return
	}
	// Every file: private keys have no extension of their own (id_ed25519, *.pem, *.key, *.ppk), and the picker of
	// configuration files offered "*.vpsm;*.json" first.
	a.pickOpenKinds(tr("选择私钥文件"), []mygo.FileFilter{{Name: tr("所有文件"), Extensions: []string{"*"}}}, func(path string) {
		if path == "" {
			return
		}
		f.keyBusy, f.err = true, ""
		args := map[string]any{"alias": cur.Alias, "key_file": path}
		if f.passphrase != "" {
			args["passphrase"] = f.passphrase
		}
		go func() {
			_, err := a.formAction("server.update", args)
			a.update(func() {
				f.keyBusy = false
				if err != nil {
					f.err = tr("替换私钥失败：") + shortErr(err.Error())
					return
				}
				f.sv.KeyPath, f.authIdx = core.KeyInKeychain, 1
				f.passphrase, f.keyInfo, f.keyAsked, f.probe, f.probeErr = "", "", false, nil, ""
				f.err = ""
			})
		}()
	})
}
