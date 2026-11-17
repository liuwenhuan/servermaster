package gui

// file.create and file.download in the interface: the card of a file the assistant wrote (preview, save to this
// computer through the save dialog, upload), and the confirmation card of a download. The E2E tests use the dev fleet
// (alpine on 2204) and are skipped without it.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

// What file.create reports reaches the conversation as a generated card, and a download's preview becomes the details
// of the confirmation card.
func TestDlcWireGeneratedCardAndDownloadConfirm(t *testing.T) {
	a := fixture(t)
	core := newFGCore(nil)
	a.files = core
	var cfg assistant.Config
	a.fgWire(&cfg, "s1")
	var got []fgEvent
	core.Subscribe("s1", func(ev fgEvent) { got = append(got, ev) })
	cfg.Progress(actions.Progress{Gen: &actions.GenFile{ID: "f3", Name: "nginx.conf", Size: 42, Preview: "events {}"}})
	if len(got) != 1 || got[0].Gen == nil || got[0].Gen.ID != "f3" || got[0].Gen.Name != "nginx.conf" || got[0].Gen.Preview != "events {}" || got[0].Prog != nil {
		t.Fatalf("events %+v", got)
	}

	pv := &actions.Preview{Kind: "download", Targets: []string{"web-1", "db-1"}, RemotePath: "/etc/nginx/nginx.conf", PathRisk: "high",
		Files: []actions.PreviewFile{{Name: "nginx.conf", Size: 4096}}, Notes: []string{"文件在系统目录", "保存位置：你在保存对话框里选择的位置"}}
	fc, ok := fgConfirmFrom(pv)
	if !ok || fc.Op != "download" || fc.Name != "nginx.conf" || fc.Target != "web-1, db-1" || fc.Path != "/etc/nginx/nginx.conf" || !fc.SysDir ||
		!strings.Contains(fc.Summary, "保存位置") {
		t.Fatalf("confirm %+v %v", fc, ok)
	}
}

// The assistant writes a file: the card shows a preview; "保存到本机" asks for the place in the (fake) save dialog and
// writes the file there; "上传" asks the assistant to upload it.
func TestFilesE2EGeneratedCardSaveAndUpload(t *testing.T) {
	const conf = "events {}\nhttp {\n  server {\n    listen 8080;\n  }\n}\n"
	var seen []llm.Message
	a, tt := fgE2EApp(t,
		call("c1", "file", map[string]any{"op": "create", "name": "nginx.conf", "content": conf}, ""),
		say("写好了，在上面的卡片里。"),
		func(msgs []llm.Message) llm.Message {
			seen = msgs
			return llm.Message{Role: "assistant", Content: "要传到哪里？"}
		})
	typeAndSend(t, tt, "帮我写一份监听 8080 的 nginx.conf")
	pumpUntil(t, a, tt, "card", func() bool { return tt.HasText("保存到本机") })
	settle(tt)
	for _, s := range []string{"助手生成", "nginx.conf", "listen 8080;", "上传"} {
		if !tt.HasText(s) {
			t.Errorf("the card lacks %q in %q", s, tt.Texts())
		}
	}
	pumpUntil(t, a, tt, "answer", func() bool { return !a.ai.busy })
	shot(t, tt, "files-create-card-light")

	// save: the dialog proposes the file name
	dest := filepath.Join(t.TempDir(), "mine.conf")
	var proposed string
	a.saveDialog = func(name string) string { proposed = name; return dest }
	if err := tt.Click("保存到本机"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if proposed != "nginx.conf" {
		t.Errorf("the dialog proposed %q", proposed)
	}
	if b, err := os.ReadFile(dest); err != nil || string(b) != conf {
		t.Fatalf("saved file %q %v", b, err)
	}
	if !tt.HasText("已保存为 mine.conf") {
		t.Errorf("saved mark: %q", tt.Texts())
	}
	// a cancelled dialog changes nothing
	a.saveDialog = func(string) string { return "" }
	other := filepath.Join(t.TempDir(), "never.conf")
	if err := tt.Click("保存到本机"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if _, err := os.Stat(other); err == nil {
		t.Fatal("written although the dialog was cancelled")
	}

	// upload: it asks the assistant, naming the attachment, and says which place to ask about
	if err := tt.Click("上传"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "upload asked", func() bool { return seen != nil })
	last := seen[len(seen)-1]
	if last.Role != "user" || !strings.Contains(last.Content, "f1") || !strings.Contains(last.Content, "nginx.conf") || !strings.Contains(last.Content, "上传") {
		t.Fatalf("the assistant was told %q", last.Content)
	}
	if set := a.ai.sess.(*assistant.Session).Files(); set == nil {
		t.Fatal("no attachments in the session")
	} else if att, ok := set.Get("f1"); !ok || !att.Generated {
		t.Fatalf("attachment %+v %v", att, ok)
	}
}

// file.download with the save dialog: the confirmation card says where it goes, and the file lands where the user chose,
// byte for byte.
func TestFilesE2EDownloadThroughSaveDialog(t *testing.T) {
	dir := "/tmp/gui-dl-" + strings.ReplaceAll(t.Name(), "/", "_")
	a, tt := fgE2EApp(t,
		call("c1", "file", map[string]any{"op": "download", "servers": []string{"alpine"}, "remote_path": dir + "/report.txt", "save_to": "@save"}, ""),
		say("取回来了。"))
	t.Cleanup(func() { fgRemote(t, a, "rm -rf "+dir) })
	if _, code := fgRemote(t, a, "mkdir -p "+dir+" && printf 'line1\\nline2\\n' > "+dir+"/report.txt"); code != 0 {
		t.Fatal("cannot prepare the file on the server")
	}
	dest := filepath.Join(t.TempDir(), "report-copy.txt")
	var proposed string
	a.saveDialog = func(name string) string { proposed = name; return dest }
	typeAndSend(t, tt, "把 alpine 上的 report.txt 取回来")
	pumpUntil(t, a, tt, "confirm", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm })
	settle(tt)
	card := a.ai.last()
	if card.fc == nil || card.fc.Op != "download" || card.fc.Name != "report.txt" || card.fc.Target != "alpine" || card.fc.Path != dir+"/report.txt" {
		t.Fatalf("card %+v", card.fc)
	}
	if !tt.HasText("report.txt") || !tt.HasText("alpine") {
		t.Errorf("the card lacks the file or the server in %q", tt.Texts())
	}
	shot(t, tt, "files-download-confirm-light")
	if proposed != "" {
		t.Fatal("the dialog opened before the user approved")
	}
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	settle(tt)
	if proposed != "report.txt" {
		t.Errorf("the dialog proposed %q", proposed)
	}
	if b, err := os.ReadFile(dest); err != nil || string(b) != "line1\nline2\n" {
		t.Fatalf("fetched file %q %v", b, err)
	}
	var line *fgProgress
	for _, m := range a.ai.msgs {
		if m.kind == aiProgress {
			line = m.prog
		}
	}
	if line == nil || line.Op != "download" || line.State != "done" {
		t.Fatalf("progress line %+v", line)
	}
}
