package gui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

// The wiring between the assistant engine and the file service of the interface: the engine session and the chips
// above the input share one files.Set, transfers report their progress to the conversation, the confirmation card
// shows what the actions computed on this machine, and saving asks the user through the save dialog.

type fgSessKey struct{}

// fgSessFrom is the file-service name of the conversation a session is being built for ("" when it has none).
func fgSessFrom(ctx context.Context) string {
	s, _ := ctx.Value(fgSessKey{}).(string)
	return s
}

// fgWire fills the file parts of an engine session's configuration.
func (a *App) fgWire(cfg *assistant.Config, sess string) {
	if c, ok := cfg.Model.(*llm.Client); ok { // whether pictures may go to this model (file.view)
		cfg.Vision = llm.ModelVision(c.Model, a.setting(llm.SettingVision, ""))
	}
	core, ok := a.fileAPI().(*fgCore)
	if !ok || sess == "" {
		return
	}
	cfg.Files = core.Set(sess)
	cfg.SaveDialog = func(ctx context.Context, suggest string) (string, error) {
		ch := make(chan string, 1)
		a.pickSaveAny(tr("保存到本机"), suggest, func(path string) { ch <- path })
		select {
		case p := <-ch:
			if p == "" {
				return "", errors.New(tr("用户取消了保存"))
			}
			return p, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	cfg.Progress = func(pr actions.Progress) {
		if g := pr.Gen; g != nil { // file.create: a card for the file the assistant wrote
			core.Emit(sess, fgEvent{Gen: &fgGenerated{ID: g.ID, Name: g.Name, Size: g.Size, Preview: g.Preview}})
			return
		}
		if pr.Note != "" {
			core.Emit(sess, fgEvent{Note: pr.Note})
			return
		}
		if pr.Cancel != nil {
			if pr.State == "running" {
				core.OnCancel(sess, pr.ID, pr.Cancel)
			} else {
				core.OnCancel(sess, pr.ID, nil)
			}
		}
		target := pr.Target
		core.Emit(sess, fgEvent{Prog: &fgProgress{ID: pr.ID, Op: pr.Op, Name: pr.Name, Target: target, Done: pr.Done, Total: pr.Total,
			Speed: pr.Speed, State: pr.State, Err: pr.Err}})
	}
}

// fgConfirmFrom turns the preview of an approval into what the confirmation card shows (false: not a file operation).
func fgConfirmFrom(pv *actions.Preview) (fgConfirm, bool) {
	if pv == nil || len(pv.Files) == 0 {
		return fgConfirm{}, false
	}
	op := ""
	switch pv.Kind {
	case "upload", "upload_dir":
		op = "upload"
	case "run", "pipe", "deploy", "download":
		op = pv.Kind
	default:
		return fgConfirm{}, false
	}
	f := pv.Files[0]
	fc := fgConfirm{Op: op, Name: f.Name, Size: f.Size, SHA256: f.SHA256, Target: strings.Join(pv.Targets, ", "), Path: pv.RemotePath,
		Overwrite: pv.Overwrite, Backup: pv.Backup, Mode: pv.Mode, SysDir: pv.PathRisk == "high" && !pv.Overwrite || hasSysNote(pv),
		VerifyCmd: pv.Validate, Rollback: pv.Rollback}
	if pv.Kind == "deploy" && pv.Validate == "" {
		fc.Unchecked = true
	}
	if pv.Kind == "upload_dir" && pv.Dir != nil {
		fc.Summary = fmt.Sprintf(tr("%d 个文件，%d 个文件夹，共 %s；已排除 %d 项，跳过 %d 个符号链接"), pv.Dir.Files, pv.Dir.Dirs, fgSize(pv.Dir.Bytes), pv.Dir.Excluded, pv.Dir.SkippedLinks)
	}
	if pv.Kind == "download" && len(pv.Notes) > 0 {
		fc.Summary = pv.Notes[len(pv.Notes)-1] // "保存位置：…"
		for _, n := range pv.Notes {
			if strings.HasPrefix(n, tr("保存位置：")) {
				fc.Summary = n
			}
		}
	}
	if pv.Kind == "pipe" && pv.Command != "" {
		fc.Summary = tr("命令：") + pv.Command
	}
	if s := pv.Script; s != nil {
		fc.Summary = fmt.Sprintf(tr("%d 行，解释器 %s，风险 %s"), s.Lines, s.Interpreter, s.Level)
		if s.CRLF {
			fc.Summary += tr("，含 CRLF 换行")
		}
		if !s.InterpreterOK {
			fc.Summary += tr("，解释器不在白名单")
		}
		for _, h := range s.Hits {
			fc.RiskHits = append(fc.RiskHits, fmt.Sprintf("%d: %s", h.Line, h.Text))
		}
	}
	return fc, true
}

func hasSysNote(pv *actions.Preview) bool {
	for _, n := range pv.Notes {
		if n == tr("目标在系统目录") {
			return true
		}
	}
	return false
}

// fgToolNote is the friendly line for a refused file call, shown under the tool row.
func fgToolNote(ev assistant.Event) string {
	if !ev.IsError {
		return ""
	}
	switch ev.ErrCode {
	case assistant.CodeFileChanged:
		return tr("文件在你批准之后被改动了，已中止，什么都没有传。请确认内容后重新发起。")
	case assistant.CodeNotPermitted:
		return tr("助手没有读取这个文件的权限。想让它看内容，请在附件上开启读取等级。")
	}
	return ""
}

var _ = files.L0
