package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// pasteDir is where a pasted picture is written before it is attached: a private folder in the user cache, emptied of
// old leftovers whenever a new picture comes, and of this conversation's own when its panel closes.
func pasteDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	d := filepath.Join(base, "vpsmaster", "paste")
	return d, os.MkdirAll(d, 0o700)
}

// aiPaste sees Ctrl+V in the input before the text is inserted. Files on the clipboard (copied in a file manager) and
// a picture with no text beside it become attachments, through the same path as dropped files (rejections, locked
// files and reading levels all apply); anything else is left to paste as text. It reports whether it took the paste.
func (a *App) aiPaste(p *aiPanel, svc ui.Services) bool {
	if p == nil || p.fx == nil || a.fileAPI() == nil { // no model (no session) still takes attachments, as the paper clip does
		return false
	}
	if paths := a.pasteFiles(svc); len(paths) > 0 {
		p.fgAdd(paths)
		return true
	}
	if len(svc.ReadClipboardData(transfer.Text).Items()) > 0 {
		if b, err := svc.ReadClipboardData(transfer.Text).Read(transfer.Text); err == nil && len(b) > 0 {
			return false // text wins: a spreadsheet cell or a page copied with its picture pastes as text
		}
	}
	d := svc.ReadClipboardData(transfer.PNG)
	if len(d.Items()) == 0 {
		return false
	}
	b, err := d.Read(transfer.PNG)
	if err != nil || len(b) == 0 {
		return false
	}
	path, err := a.savePastedImage(b)
	if err != nil {
		p.fx.errs = append(p.fx.errs, tr("粘贴的图片没能保存：")+err.Error())
		return true
	}
	p.fx.tmp = append(p.fx.tmp, path)
	p.fgAdd([]string{path})
	return true
}

func (a *App) pasteFiles(svc ui.Services) []string {
	d := svc.ReadClipboardData(transfer.FileList, transfer.URIList)
	if len(d.Items()) == 0 {
		return nil
	}
	paths, err := d.Files()
	if err != nil {
		return nil
	}
	return paths
}

func (a *App) savePastedImage(b []byte) (string, error) {
	dir, err := pasteDir()
	if err != nil {
		return "", err
	}
	sweepPaste(dir, 24*time.Hour)
	path := filepath.Join(dir, fmt.Sprintf("pasted-%s.png", time.Now().Format("20060102-150405.000")))
	return path, os.WriteFile(path, b, 0o600)
}

// sweepPaste deletes what earlier runs left behind.
func sweepPaste(dir string, age time.Duration) {
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > age {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
