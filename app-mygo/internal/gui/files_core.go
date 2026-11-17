package gui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/files"
)

// fgCore is the file service the interface starts with: attachments are internal/files sets, one per conversation.
// The assistant engine and the transfer actions get the same set through Set, so what the chips show is what the
// assistant's file tools see. Transfer progress, confirmation details and generated files reach the screens through
// Emit, SetConfirm and OnCancel.
type fgCore struct {
	limits func() files.Limits

	mu      sync.Mutex
	sets    map[string]*files.Set
	subs    map[string]map[int]func(fgEvent)
	subID   int
	confirm map[string]fgConfirm // by confirmation id
	cancels map[string]func()    // by transfer id

	// ImportFn does the imports of files dropped on the window (ssh config, backup, command, bill, host list);
	// nil says they are not there yet.
	ImportFn func(ctx context.Context, kind fgImport, path string) (string, error)
}

func newFGCore(limits func() files.Limits) *fgCore {
	if limits == nil {
		limits = files.DefaultLimits
	}
	return &fgCore{limits: limits, sets: map[string]*files.Set{}, subs: map[string]map[int]func(fgEvent){},
		confirm: map[string]fgConfirm{}, cancels: map[string]func(){}}
}

// Set is the attachments of a conversation (created on first use).
func (c *fgCore) Set(sess string) *files.Set {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sets[sess]
	if s == nil {
		s = files.NewSet(c.limits())
		c.sets[sess] = s
	}
	return s
}

// Emit tells the conversation's screen about a transfer, a generated file or a note. Safe from any goroutine.
func (c *fgCore) Emit(sess string, ev fgEvent) {
	c.mu.Lock()
	var fns []func(fgEvent)
	for _, fn := range c.subs[sess] {
		fns = append(fns, fn)
	}
	c.mu.Unlock()
	for _, fn := range fns {
		fn(ev)
	}
}

// SetConfirm keeps the details the confirmation card with this id shows.
func (c *fgCore) SetConfirm(sess, id string, fc fgConfirm) {
	c.mu.Lock()
	c.confirm[sess+"/"+id] = fc
	c.mu.Unlock()
}

// OnCancel registers what stops a transfer when its line's cancel button is pressed.
func (c *fgCore) OnCancel(sess, transferID string, fn func()) {
	c.mu.Lock()
	c.cancels[sess+"/"+transferID] = fn
	c.mu.Unlock()
}

func fgFromKind(k files.Kind, name string) fgKind {
	low := strings.ToLower(name)
	bill := strings.Contains(low, "bill") || strings.Contains(low, "invoice") || strings.Contains(name, "账单")
	hosts := strings.Contains(low, "hosts") || strings.Contains(low, "servers") || strings.Contains(name, "主机")
	switch k {
	case files.KindText:
		return fgText
	case files.KindLog:
		return fgLog
	case files.KindCSV, files.KindJSON, files.KindYAML:
		switch {
		case bill && k == files.KindCSV:
			return fgBill
		case hosts:
			return fgHostList
		case k == files.KindYAML:
			return fgConfig
		}
		return fgData
	case files.KindArchive:
		return fgArchive
	case files.KindScript:
		return fgScript
	case files.KindPackage:
		return fgPackage
	case files.KindImage:
		return fgImage
	case files.KindPDF:
		if bill {
			return fgBill
		}
		return fgDoc
	case files.KindKey:
		return fgKey
	case files.KindConfig:
		return fgConfig
	case files.KindSSHConfig:
		return fgSSHConfig
	case files.KindBackup:
		return fgBackup
	case files.KindTemplate:
		return fgCmdYAML
	case files.KindDir:
		return fgFolder
	}
	return fgOther
}

func fgToKind(k fgKind) files.Kind {
	switch k {
	case fgText:
		return files.KindText
	case fgLog:
		return files.KindLog
	case fgData:
		return files.KindCSV
	case fgHostList:
		return files.KindCSV
	case fgBill:
		return files.KindCSV
	case fgArchive:
		return files.KindArchive
	case fgScript:
		return files.KindScript
	case fgPackage:
		return files.KindPackage
	case fgImage:
		return files.KindImage
	case fgDoc:
		return files.KindPDF
	case fgKey:
		return files.KindKey
	case fgConfig:
		return files.KindConfig
	case fgSSHConfig:
		return files.KindSSHConfig
	case fgBackup:
		return files.KindBackup
	case fgCmdYAML:
		return files.KindTemplate
	case fgFolder:
		return files.KindDir
	}
	return files.KindOther
}

// fgAttFrom is an attachment as the screens show it.
func fgAttFrom(a files.Attachment) fgAttachment {
	lv := fgL0
	switch {
	case a.Level >= files.L4:
		lv = fgL4
	case a.Level == files.L3:
		lv = fgL3
	case a.Level == files.L2:
		lv = fgL2
	}
	out := fgAttachment{ID: a.ID, Name: a.Name, Path: a.Path, Size: a.Size, SHA256: a.SHA256, Kind: fgFromKind(a.Kind, a.Name), Level: lv,
		HardDeny: a.HardDeny, Invalid: a.Stale, Generated: a.Generated, Why: a.DenyWhy}
	if a.HardDeny {
		out.Kind = fgKey
	}
	if a.Dir != nil {
		out.Files = a.Dir.FileCount
	}
	if a.Stale {
		out.Why = tr("文件已不存在或已被修改")
	}
	return out
}

func fgAddMessage(err error) string {
	switch {
	case errors.Is(err, files.ErrNotExist):
		return tr("读不到这个文件")
	case errors.Is(err, files.ErrSpecial):
		return tr("不是普通文件（设备、管道或套接字）")
	case errors.Is(err, files.ErrTooLarge):
		return tr("超过单文件上限")
	case errors.Is(err, files.ErrTotalTooLarge):
		return tr("会话里的附件总大小超过上限")
	case errors.Is(err, files.ErrTooManyFiles):
		return tr("文件夹里的文件太多")
	}
	return files.Message(err)
}

func (c *fgCore) Add(ctx context.Context, sess string, paths []string) ([]fgAttachment, []fgReject) {
	added, errs := c.Set(sess).Add(paths...)
	var out []fgAttachment
	for _, a := range added {
		out = append(out, fgAttFrom(a))
	}
	var rej []fgReject
	for _, e := range errs {
		rej = append(rej, fgReject{Name: files.DisplayName(filepath.Base(e.Path)), Why: fgAddMessage(e.Err)})
	}
	return out, rej
}

func (c *fgCore) List(sess string) []fgAttachment {
	var out []fgAttachment
	for _, a := range c.Set(sess).List() {
		out = append(out, fgAttFrom(a))
	}
	return out
}

func (c *fgCore) Remove(sess, id string) error {
	if !c.Set(sess).Remove(id) {
		return files.ErrNoSuchAttachment
	}
	return nil
}

// SetLevel: the screens' L0 is the service's L1 (name, size and the structure summary made on this computer).
func (c *fgCore) SetLevel(sess, id string, lv fgLevel) error {
	var l files.Level
	switch lv {
	case fgL0:
		l = files.L1
	case fgL2:
		l = files.L2
	case fgL3:
		l = files.L3
	case fgL4:
		l = files.L4
	default:
		return errors.New(tr("没有这个读取等级"))
	}
	err := c.Set(sess).SetLevel(id, l)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, files.ErrHardDeny):
		return errors.New(tr("这类文件不会发给 AI，也不能开启读取"))
	case errors.Is(err, files.ErrLevel):
		return errors.New(tr("这个文件不是文本，不能读取内容；只有图片可以开启看图"))
	case errors.Is(err, files.ErrNoSuchAttachment):
		return errors.New(tr("没有这个附件"))
	}
	return err
}

func (c *fgCore) Revalidate(sess string) []fgAttachment {
	s := c.Set(sess)
	for _, a := range s.List() {
		_ = s.Recheck(a.ID)
	}
	return c.List(sess)
}

func (c *fgCore) Restore(ctx context.Context, sess string, recs []fgRec) []fgAttachment {
	s := c.Set(sess)
	var ms []files.Meta
	for _, r := range recs {
		ms = append(ms, files.Meta{ID: r.ID, Name: r.Name, Path: r.Path, SHA256: r.SHA, Size: r.Size, Kind: fgToKind(fgKind(r.Kind)), Level: files.L1})
	}
	s.Restore(ms)
	out := make([]fgAttachment, 0, len(recs))
	for _, r := range recs {
		a, ok := s.Get(r.ID)
		if !ok { // the id was taken by another attachment of this conversation
			g := r.attachment()
			g.Invalid, g.Why = true, tr("文件已不存在或已被修改")
			out = append(out, g)
			continue
		}
		g := fgAttFrom(a)
		g.Kind = fgKind(r.Kind) // keep what the screens knew (host list, bill …)
		if a.HardDeny {
			g.Kind = fgKey
		}
		out = append(out, g)
	}
	return out
}

func (c *fgCore) Suggest(att fgAttachment, host string) []fgAction { return fgSuggest(att, host) }

func (c *fgCore) Subscribe(sess string, fn func(fgEvent)) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.subs[sess] == nil {
		c.subs[sess] = map[int]func(fgEvent){}
	}
	c.subID++
	id := c.subID
	c.subs[sess][id] = fn
	return func() {
		c.mu.Lock()
		delete(c.subs[sess], id)
		c.mu.Unlock()
	}
}

func (c *fgCore) ConfirmInfo(sess, id string) (fgConfirm, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fc, ok := c.confirm[sess+"/"+id]
	return fc, ok
}

func (c *fgCore) Cancel(sess, id string) {
	c.mu.Lock()
	fn := c.cancels[sess+"/"+id]
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// SaveGenerated writes what the assistant generated to the place the user chose.
func (c *fgCore) SaveGenerated(sess, id, dest string) error {
	b, err := c.Set(sess).Content(id)
	if err != nil {
		return fmt.Errorf("%s: %w", tr("没有这个生成的文件"), err)
	}
	return os.WriteFile(dest, b, 0o600)
}

func (c *fgCore) Forget(sess string) {
	c.mu.Lock()
	var stop []func()
	for k, fn := range c.cancels {
		if strings.HasPrefix(k, sess+"/") && fn != nil {
			stop = append(stop, fn)
		}
	}
	defer func() {
		for _, fn := range stop { // transfers still running end with the conversation
			fn()
		}
	}()
	delete(c.sets, sess)
	delete(c.subs, sess)
	for k := range c.confirm {
		if strings.HasPrefix(k, sess+"/") {
			delete(c.confirm, k)
		}
	}
	for k := range c.cancels {
		if strings.HasPrefix(k, sess+"/") {
			delete(c.cancels, k)
		}
	}
	c.mu.Unlock()
}

// Probe looks at a file dropped outside the assistant without attaching it.
func (c *fgCore) Probe(path string) fgProbe {
	p := fgProbe{Name: files.DisplayName(filepath.Base(path))}
	st, err := os.Stat(path)
	if err != nil {
		return p
	}
	if st.IsDir() {
		p.Kind = fgFolder
		return p
	}
	p.Size = st.Size()
	var head []byte
	if f, err := os.Open(path); err == nil {
		head = make([]byte, 1<<20)
		n, _ := f.Read(head)
		head = head[:n]
		f.Close()
	}
	k := files.DetectKind(filepath.Base(path), head)
	_, p.Hard = files.CheckHardDeny(path, head)
	p.Kind = fgFromKind(k, filepath.Base(path))
	if p.Hard {
		p.Kind = fgKey
		return p
	}
	switch p.Kind {
	case fgSSHConfig:
		p.Import = fgImpSSH
	case fgHostList:
		p.Import = fgImpHosts
	case fgBackup:
		p.Import = fgImpBackup
	case fgCmdYAML:
		p.Import = fgImpCmd
	case fgBill:
		p.Import = fgImpBill
	}
	return p
}

func (c *fgCore) Import(ctx context.Context, kind fgImport, path string) (string, error) {
	if c.ImportFn == nil {
		return "", errors.New(tr("尚未实现"))
	}
	return c.ImportFn(ctx, kind, path)
}
