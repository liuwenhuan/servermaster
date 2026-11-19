package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The file window's own questions (a new folder, a rename, overwrite or skip, how to copy) and the upload dialog keep their
// buttons and fields in the room the bars and the keyboard leave.
func TestPhoneFileDialogsStayInsideTheSafeArea(t *testing.T) {
	bothPhones(t, func(t *testing.T) {
		cases := []struct {
			name  string
			open  func(a *App, fw *fmWin)
			input bool
		}{
			{"new folder", func(a *App, fw *fmWin) {
				fw.input = &fmInput{title: "新建文件夹", label: "名称", ok: func(string) string { return "" }}
			}, true},
			{"conflict", func(a *App, fw *fmWin) {
				fw.asks = []*fmAsk{{title: "文件已存在", text: "index.html 已经在目标文件夹里。", conflict: true, more: 3, yes: "覆盖"}}
			}, false},
			{"copy mode", func(a *App, fw *fmWin) {
				fw.copyAsk = &fmCopyAsk{srcName: "tokyo-web-01", dstName: "fra-db-01", dstDir: "/root", count: 3, mode: "direct", avail: true}
			}, false},
		}
		for _, cs := range cases {
			for _, kb := range []bool{false, true} {
				if kb && !cs.input {
					continue
				}
				a, _, _ := fmRig(t)
				a.openFiles("tokyo-web-01")
				fw := a.fm.wins["tokyo-web-01"]
				if fw == nil {
					t.Fatal("no file window")
				}
				tt := ui.NewTesterWith(fw.view, phoneStageW, phoneH, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
				setBars(tt, kb)
				cs.open(a, fw)
				settle(tt)
				if bad := outside(tt, kb); len(bad) > 0 {
					t.Errorf("%s (kb=%v) outside the room: %q", cs.name, kb, bad)
				}
				if len(tt.AccessAll()) < 3 {
					t.Errorf("%s: the dialog is not on screen: %q", cs.name, tt.Texts())
				}
			}
		}
	})
}

// The upload dialog (files dropped on a host) has a field for the folder.
func TestPhoneUploadDialogStaysInsideTheSafeArea(t *testing.T) {
	bothPhones(t, func(t *testing.T) {
		for _, kb := range []bool{false, true} {
			a, tt := phoneStage(t, kb)
			a.fm.drop = &fmDropDialog{host: "tokyo-web-01", dir: "/root", home: "/root", total: 30,
				items: []fmDropItem{{path: "/tmp/a.txt", name: "a.txt", size: 10}, {path: "/tmp/b.txt", name: "b.txt", size: 20}}}
			settle(tt)
			if bad := outside(tt, kb); len(bad) > 0 {
				t.Errorf("upload dialog (kb=%v) outside the room: %q", kb, bad)
			}
			if len(tt.AccessAll()) < 5 {
				t.Errorf("the dialog is not on screen: %q", tt.Texts())
			}
		}
	})
}
