package gui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// fgState is the attachments of one assistant conversation: the chips above the input and what has been said about them.
type fgState struct {
	sess     string // names the conversation to the file service
	atts     []fgAttachment
	kept     []fgAttachment // already sent with a message: still in the file service for the assistant, not in the strip
	adding   int            // files being read
	errs     []string       // what could not be attached, until dismissed
	askL3    string         // the attachment whose whole-text level waits for the second confirmation
	askL4    string         // the picture whose "let the assistant see it" waits for the second confirmation
	lvErr    map[string]string
	unsub    func()
	showVeil bool     // tests: paint the "drop here" veil
	tmp      []string // pasted pictures written for this conversation; removed when it closes
}

// fgInit gives a new panel its attachments and listens to the file service for it.
func (a *App) fgInit(p *aiPanel) {
	p.fx = &fgState{sess: newChatID(), lvErr: map[string]string{}}
	fb := a.fileAPI()
	if fb == nil {
		return
	}
	p.fx.unsub = fb.Subscribe(p.fx.sess, func(ev fgEvent) {
		if p.update != nil {
			p.update(func() { p.fgEvent(ev) })
		}
	})
}

// shutdown ends the conversation of a panel that goes away (a terminal tab closed): a turn in flight is cancelled and the
// attachments are let go. Nil-safe.
func (p *aiPanel) shutdown() {
	if p == nil {
		return
	}
	if p.cancel != nil {
		p.cancel()
	}
	p.fgClose()
}

// fgClose lets go of the conversation's attachments when its panel is closed.
func (p *aiPanel) fgClose() {
	if p.fx == nil || p.app == nil {
		return
	}
	if p.fx.unsub != nil {
		p.fx.unsub()
	}
	if fb := p.app.fileAPI(); fb != nil {
		fb.Forget(p.fx.sess)
	}
	for _, f := range p.fx.tmp {
		_ = os.Remove(f)
	}
	p.fx = nil
}

// fgHost is the one host the conversation is about ("" when it is about several).
func (p *aiPanel) fgHost() string { return p.server }

// fgAdd attaches files (from the paperclip or a drop). Reading and hashing take a while, so it runs aside.
func (p *aiPanel) fgAdd(paths []string) {
	if p.fx == nil || len(paths) == 0 || p.app == nil {
		return
	}
	fb := p.app.fileAPI()
	fx := p.fx
	fx.adding += len(paths)
	fx.errs = nil
	n := len(paths)
	go func() {
		added, rej := fb.Add(context.Background(), fx.sess, paths)
		p.update(func() {
			fx.adding -= n
			if p.fx != fx { // closed meanwhile
				return
			}
			for _, att := range added {
				if fx.has(att) {
					continue
				}
				att.Actions = fb.Suggest(att, p.fgHost())
				fx.atts = append(fx.atts, att)
			}
			for _, r := range rej {
				fx.errs = append(fx.errs, fgEscName(r.Name)+tr("：")+r.Why)
			}
			p.follow = true
		})
	}()
}

func (fx *fgState) has(a fgAttachment) bool {
	for _, o := range fx.atts {
		if o.ID == a.ID || a.Path != "" && o.Path == a.Path && o.SHA256 == a.SHA256 {
			return true
		}
	}
	return false
}

func (fx *fgState) find(id string) *fgAttachment {
	for i := range fx.atts {
		if fx.atts[i].ID == id {
			return &fx.atts[i]
		}
	}
	return nil
}

// fgRemove takes an attachment off the conversation.
func (p *aiPanel) fgRemove(id string) {
	fx := p.fx
	if fx == nil {
		return
	}
	if fb := p.app.fileAPI(); fb != nil {
		_ = fb.Remove(fx.sess, id)
	}
	for i := range fx.atts {
		if fx.atts[i].ID == id {
			fx.atts = append(fx.atts[:i:i], fx.atts[i+1:]...)
			break
		}
	}
	if fx.askL3 == id {
		fx.askL3 = ""
	}
	if fx.askL4 == id {
		fx.askL4 = ""
	}
	delete(fx.lvErr, id)
}

// fgSetLevel changes how much of a file the assistant may read. Raising it leaves a line in the conversation; the
// whole-text level asks a second time first.
func (p *aiPanel) fgSetLevel(id string, lv fgLevel, confirmed bool) {
	fx := p.fx
	att := fx.find(id)
	if att == nil || att.Level == lv {
		return
	}
	delete(fx.lvErr, id)
	if (lv == fgL3 || lv == fgL4) && !confirmed {
		if lv == fgL3 {
			fx.askL3 = id
		} else {
			fx.askL4 = id
		}
		return
	}
	fx.askL3, fx.askL4 = "", ""
	if err := p.app.fileAPI().SetLevel(fx.sess, id, lv); err != nil {
		fx.lvErr[id] = err.Error()
		return
	}
	old := att.Level
	att.Level = lv
	name := fgEscName(att.Name)
	switch {
	case lv == fgL4:
		p.msgs = append(p.msgs, &aiMsg{kind: aiNote, text: fmt.Sprintf(tr("已允许助手查看图片 %s（图片无法脱敏）"), name)})
	case lv >= fgL2:
		p.msgs = append(p.msgs, &aiMsg{kind: aiNote, text: fmt.Sprintf(tr("已允许助手读取 %s（%s）"), name, lv)})
	case old == fgL4:
		p.msgs = append(p.msgs, &aiMsg{kind: aiNote, text: fmt.Sprintf(tr("已收回助手查看图片 %s 的权限"), name)})
	case old >= fgL2:
		p.msgs = append(p.msgs, &aiMsg{kind: aiNote, text: fmt.Sprintf(tr("已收回助手对 %s 的读取权限"), name)})
	}
	p.follow = true
	p.persist()
}

// fgAct presses a recommended action: it says the action's sentence to the assistant for the user.
func (p *aiPanel) fgAct(act fgAction, att fgAttachment) {
	if k := igKindOfAction(act.ID); k != fgImpNone && att.Path != "" && p.app != nil {
		p.app.igOpen(k, att.Path) // the import window: a look at the plan first, then the same actions
		return
	}
	if p.busy || p.sess == nil {
		return
	}
	p.send(act.Prompt)
}

// fgFlush puts the attachments of the message being sent into the stream as one card, just before that message, and
// empties the strip: they stay in the file service for the assistant but belong to this message from now on.
func (p *aiPanel) fgFlush() {
	fx := p.fx
	if fx == nil || p.app == nil {
		return
	}
	if fb := p.app.fileAPI(); fb != nil && len(fx.atts) > 0 {
		cur := map[string]fgAttachment{}
		for _, a := range fb.Revalidate(fx.sess) {
			cur[a.ID] = a
		}
		for i := range fx.atts {
			if c, ok := cur[fx.atts[i].ID]; ok {
				fx.atts[i].Invalid, fx.atts[i].Why = c.Invalid, c.Why
			}
		}
	}
	if len(fx.atts) > 0 {
		p.msgs = append(p.msgs, &aiMsg{kind: aiFiles, files: slices.Clone(fx.atts)})
		fx.kept = append(slices.DeleteFunc(fx.kept, func(k fgAttachment) bool { return fx.hasID(k.ID, fx.atts) }), fx.atts...)
		fx.atts, fx.askL3, fx.askL4, fx.errs = nil, "", "", nil // the strip is for the message being written
		clear(fx.lvErr)
	}
}

func (fx *fgState) hasID(id string, list []fgAttachment) bool {
	return slices.ContainsFunc(list, func(a fgAttachment) bool { return a.ID == id })
}

// fgReset empties the strip and lets the file service forget every attachment of the conversation: a new
// conversation starts with no files.
func (p *aiPanel) fgReset() {
	fx := p.fx
	if fx == nil {
		return
	}
	if p.app != nil {
		if fb := p.app.fileAPI(); fb != nil {
			for _, a := range append(slices.Clone(fx.atts), fx.kept...) {
				_ = fb.Remove(fx.sess, a.ID)
			}
		}
	}
	fx.atts, fx.kept, fx.askL3, fx.askL4, fx.errs = nil, nil, "", "", nil
	clear(fx.lvErr)
}

// fgEvent applies what the file service reports: progress lines, generated files, notes.
func (p *aiPanel) fgEvent(ev fgEvent) {
	switch {
	case ev.Prog != nil:
		pr := *ev.Prog
		for i := len(p.msgs) - 1; i >= 0; i-- {
			if m := p.msgs[i]; m.kind == aiProgress && m.prog != nil && m.prog.ID == pr.ID {
				m.prog = &pr
				if pr.State != "running" {
					p.persist()
				}
				return
			}
		}
		p.msgs = append(p.msgs, &aiMsg{kind: aiProgress, prog: &pr})
	case ev.Gen != nil:
		g := *ev.Gen
		p.msgs = append(p.msgs, &aiMsg{kind: aiGen, gen: &g})
		p.persist()
	case ev.Note != "":
		p.msgs = append(p.msgs, &aiMsg{kind: aiNote, text: ev.Note})
		p.persist()
	}
	p.follow = true
}

// fgCancel stops a transfer.
func (p *aiPanel) fgCancel(m *aiMsg) {
	if p.fx == nil || m.prog == nil {
		return
	}
	p.app.fileAPI().Cancel(p.fx.sess, m.prog.ID)
	m.prog.State, m.prog.Err = "cancelled", ""
}

// fgSaveGen asks where to save a generated file and writes it there.
func (p *aiPanel) fgSaveGen(m *aiMsg) {
	if p.fx == nil || m.gen == nil {
		return
	}
	g := m.gen
	p.app.pickSaveAny(tr("保存到本机"), g.Name, func(dest string) {
		if dest == "" {
			return
		}
		if err := p.app.fileAPI().SaveGenerated(p.fx.sess, g.ID, dest); err != nil {
			p.msgs = append(p.msgs, &aiMsg{kind: aiErr, text: err.Error()})
			return
		}
		g.Saved = filepath.Base(dest)
		p.persist()
	})
}

// fgRestore gives the assistant the files a stored conversation had again, if they are still the same (the strip stays
// empty: they belong to the messages they were sent with), and marks the cards of the others "已失效". It runs aside because the files are read again.
func (p *aiPanel) fgRestore() {
	fx := p.fx
	if fx == nil || p.app == nil {
		return
	}
	var recs []fgRec
	seen := map[string]int{}
	for _, m := range p.msgs {
		if m.kind != aiFiles {
			continue
		}
		for _, f := range m.files {
			if f.Generated {
				continue
			}
			r := f.rec()
			key := f.Path + "|" + f.SHA256
			if i, ok := seen[key]; ok {
				recs[i] = r
				continue
			}
			seen[key] = len(recs)
			recs = append(recs, r)
		}
	}
	if len(recs) == 0 {
		return
	}
	fb := p.app.fileAPI()
	go func() {
		out := fb.Restore(context.Background(), fx.sess, recs)
		p.update(func() {
			if p.fx != fx {
				return
			}
			byKey := map[string]fgAttachment{}
			for i, r := range recs {
				if i < len(out) {
					byKey[r.Path+"|"+r.SHA] = out[i]
				}
			}
			for _, m := range p.msgs {
				if m.kind != aiFiles {
					continue
				}
				for i := range m.files {
					if o, ok := byKey[m.files[i].Path+"|"+m.files[i].SHA256]; ok {
						m.files[i].Invalid, m.files[i].Why = o.Invalid, o.Why
					}
				}
			}
			for _, o := range out {
				if o.Invalid {
					continue
				}
				o.Actions = fb.Suggest(o, p.fgHost())
				fx.kept = append(fx.kept, o) // back in the conversation for the assistant, not in the strip
			}
		})
	}()
}
