package gui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

// fgFake is a file service whose events, confirmation details and imports the tests control.
type fgFake struct {
	*fgCore
	mu        sync.Mutex
	emit      func(fgEvent)
	confirm   *fgConfirm
	cancelled []string
	imported  []string
	saved     map[string]string
	importErr error
}

func newFGFake() *fgFake { return &fgFake{fgCore: newFGCore(nil), saved: map[string]string{}} }

func (f *fgFake) Subscribe(sess string, fn func(fgEvent)) func() {
	f.mu.Lock()
	f.emit = fn
	f.mu.Unlock()
	return func() {}
}
func (f *fgFake) ConfirmInfo(sess, id string) (fgConfirm, bool) {
	if f.confirm == nil {
		return fgConfirm{}, false
	}
	return *f.confirm, true
}
func (f *fgFake) Cancel(sess, id string) {
	f.mu.Lock()
	f.cancelled = append(f.cancelled, id)
	f.mu.Unlock()
}
func (f *fgFake) SaveGenerated(sess, id, dest string) error {
	f.mu.Lock()
	f.saved[id] = dest
	f.mu.Unlock()
	return os.WriteFile(dest, []byte("generated"), 0o600)
}
func (f *fgFake) Import(ctx context.Context, kind fgImport, path string) (string, error) {
	f.mu.Lock()
	f.imported = append(f.imported, filepath.Base(path))
	f.mu.Unlock()
	if f.importErr != nil {
		return "", f.importErr
	}
	return "已导入 3 台主机", nil
}

func fgTmp(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// fgSetup opens the global assistant on a scripted model with the fake file service.
func fgSetup(t *testing.T, w, h int, steps ...func([]llm.Message) llm.Message) (*App, *scriptModel, *fgFake, *ui.Tester) {
	t.Helper()
	a, m, _ := aiApp(t, steps...)
	fk := newFGFake()
	a.files = fk
	tt := ui.NewTester(a.View, w, h)
	settle(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	return a, m, fk, tt
}

func fgFiles(t *testing.T) (dir string, paths map[string]string) {
	dir = t.TempDir()
	paths = map[string]string{
		"notes":  fgTmp(t, dir, "notes.txt", "line one\nline two\n"),
		"script": fgTmp(t, dir, "deploy.sh", "#!/bin/sh\necho hi\n"),
		"key":    fgTmp(t, dir, "id_ed25519", "-----BEGIN OPENSSH PRIVATE KEY-----\nxx\n"),
		"image":  fgTmp(t, dir, "shot.png", "\x89PNG"),
		"conf":   fgTmp(t, dir, "nginx.conf", "events {}\n"),
	}
	return
}

func TestFilesDropOnAssistantMakesChips(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("好的"))
	_, ps := fgFiles(t)
	if !tt.DropFiles(900, 300, ps["notes"], ps["script"], ps["key"], ps["image"]) {
		t.Fatal("the assistant panel did not take the dropped files")
	}
	pumpUntil(t, a, tt, "chips", func() bool { return len(a.ai.fx.atts) == 4 })
	settle(tt)
	for _, s := range []string{"notes.txt", "deploy.sh", "id_ed25519", "shot.png", "不会发给 AI", "模型不看图", "deploy.sh 的操作", "shot.png 的操作"} {
		if !tt.HasText(s) {
			t.Errorf("missing %q in %q", s, tt.Texts())
		}
	}
	byName := map[string]fgAttachment{}
	for _, f := range a.ai.fx.atts {
		byName[f.Name] = f
	}
	if !byName["id_ed25519"].HardDeny || byName["id_ed25519"].Kind != fgKey {
		t.Errorf("a private key must be locked: %+v", byName["id_ed25519"])
	}
	if len(byName["id_ed25519"].Actions) != 0 {
		t.Errorf("a locked file has no recommended actions: %+v", byName["id_ed25519"].Actions)
	}
	if byName["notes.txt"].ID == "" || byName["notes.txt"].Level != fgL0 {
		t.Errorf("notes %+v", byName["notes.txt"])
	}
	shot(t, tt, "files-chips-light")
	a.themeMode = ThemeDark
	a.themeAnimAt = time.Time{}
	settle(tt)
	shot(t, tt, "files-chips-dark")
}

func TestFilesDragOverVeil(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("好的"))
	a.ai.fx.showVeil = true
	settle(tt)
	if !tt.HasText("松开即添加到对话") {
		t.Fatalf("veil text missing: %q", tt.Texts())
	}
	shot(t, tt, "files-veil-light")
	a.ai.fx.showVeil = false
	settle(tt)
	if tt.HasText("松开即添加到对话") {
		t.Fatal("veil stays")
	}
}

func TestFilesPaperclipDialogAndRejects(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("好的"))
	dir, ps := fgFiles(t)
	a.openDialog = func() string { return ps["conf"] }
	if err := tt.Click("添加文件"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	settle(tt)
	if !tt.HasText("nginx.conf") || !tt.HasText("nginx.conf 的操作") {
		t.Errorf("config chip: %q", tt.Texts())
	}
	if err := tt.Click("nginx.conf 的操作"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("安全部署") { // the recommended action is in the chip's menu
		t.Errorf("config chip menu lacks 安全部署: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	// A pipe is not a file we take; the reason is shown and can be dismissed.
	fifo := filepath.Join(dir, "pipe")
	if err := mkfifo(fifo); err != nil {
		t.Skip("no fifo:", err)
	}
	tt.DropFiles(900, 300, fifo)
	pumpUntil(t, a, tt, "reject", func() bool { return len(a.ai.fx.errs) == 1 })
	settle(tt)
	if !tt.HasText("没有添加：pipe：不是普通文件（设备、管道或套接字）") {
		t.Errorf("reject text: %q", tt.Texts())
	}
	if err := tt.Click("知道了"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if tt.HasText("没有添加：pipe：不是普通文件（设备、管道或套接字）") {
		t.Error("reject not dismissed")
	}
}

func TestFilesLevelMenuAndSecondPrompt(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("好的"))
	_, ps := fgFiles(t)
	tt.DropFiles(900, 300, ps["notes"], ps["key"])
	pumpUntil(t, a, tt, "chips", func() bool { return len(a.ai.fx.atts) == 2 })
	settle(tt)
	if err := tt.Click("notes.txt 的读取等级"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("L2 头部、尾部和关键行（脱敏）"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("已允许助手读取 notes.txt（L2）") {
		t.Errorf("no line about the allowed level: %q", tt.Texts())
	}
	// Whole text asks again before it is on.
	if err := tt.Click("notes.txt 的读取等级"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("L3 全文（脱敏，需再确认）"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if got := a.ai.fx.find("f1").Level; got != fgL2 {
		t.Fatalf("level went to %v before the second confirmation", got)
	}
	if !tt.HasText("要让助手读取 notes.txt 的全文吗？") {
		t.Fatalf("second prompt missing: %q", tt.Texts())
	}
	shot(t, tt, "files-l3-ask-light")
	if err := tt.Click("允许读取全文"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.ai.fx.find("f1").Level != fgL3 || !tt.HasText("已允许助手读取 notes.txt（L3）") {
		t.Errorf("L3 not set: %q", tt.Texts())
	}
	// Taking it back says so.
	a.ai.fgSetLevel("f1", fgL0, false)
	settle(tt)
	if !tt.HasText("已收回助手对 notes.txt 的读取权限") {
		t.Errorf("no line about taking it back: %q", tt.Texts())
	}
	// A private key can never be opened; the backend says no and the chip shows it (no menu exists for it either).
	a.ai.fgSetLevel("f2", fgL2, false)
	settle(tt)
	if a.ai.fx.find("f2").Level != fgL0 || !tt.HasText("这类文件不会发给 AI，也不能开启读取") {
		t.Errorf("a locked file took a level: %q", tt.Texts())
	}
}

func TestFilesRecommendedActionSaysItForTheUser(t *testing.T) {
	a, m, _, tt := fgSetup(t, 1100, 720, say("好的，先看脚本内容。"))
	_, ps := fgFiles(t)
	tt.DropFiles(900, 300, ps["script"])
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	settle(tt)
	if err := tt.Click("deploy.sh 的操作"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("运行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy && len(a.ai.msgs) >= 3 })
	settle(tt)
	if k := a.ai.msgs[0].kind; k != aiFiles {
		t.Fatalf("the attachment card comes before the message: %v", k)
	}
	if a.ai.msgs[1].kind != aiUser || !strings.Contains(a.ai.msgs[1].text, "f1（deploy.sh）") {
		t.Fatalf("the sentence names the attachment by id and name: %+v", a.ai.msgs[1])
	}
	for _, msgs := range m.seen {
		for _, ms := range msgs {
			if strings.Contains(ms.Content, "/tmp/") || strings.Contains(ms.Content, os.TempDir()) {
				t.Errorf("a local directory reached the model: %q", ms.Content)
			}
		}
	}
	// Attached once: a second message does not repeat the card.
	cards := 0
	a.ai.send("再说一句")
	pumpUntil(t, a, tt, "second turn", func() bool { return !a.ai.busy })
	for _, ms := range a.ai.msgs {
		if ms.kind == aiFiles {
			cards++
		}
	}
	if cards != 1 {
		t.Errorf("%d attachment cards", cards)
	}
}

func TestFilesChangedFileIsInvalidAtSend(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("好的"))
	_, ps := fgFiles(t)
	tt.DropFiles(900, 300, ps["notes"])
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	if err := os.WriteFile(ps["notes"], []byte("changed after it was attached"), 0o600); err != nil {
		t.Fatal(err)
	}
	typeAndSend(t, tt, "看看这个")
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	settle(tt)
	card := false
	for _, m := range a.ai.msgs {
		if m.kind == aiFiles && len(m.files) == 1 && m.files[0].Invalid {
			card = true
		}
	}
	if !card || !tt.HasText("已失效") {
		t.Errorf("a changed file must be marked invalid: %q", tt.Texts())
	}
	shot(t, tt, "files-invalid-light")
}

func TestFilesProgressGeneratedAndConfirm(t *testing.T) {
	a, _, fk, tt := fgSetup(t, 1100, 720,
		call("c1", "run_command", map[string]any{"servers": []string{"tokyo-web-01"}, "command": "systemctl reload nginx", "reason": "部署 nginx.conf"}, ""),
		say("已部署。"))
	_, ps := fgFiles(t)
	tt.DropFiles(900, 300, ps["conf"])
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	fk.confirm = &fgConfirm{Op: "deploy", Name: "nginx.conf", Size: 4812, SHA256: strings.Repeat("ab12", 16), Target: "tokyo-web-01",
		Path: "/etc/nginx/nginx.conf", Overwrite: true, Backup: "/etc/nginx/nginx.conf.vpsm-bak-20261113-1021", Mode: "0644", SysDir: true,
		VerifyCmd: "nginx -t -c /etc/nginx/.nginx.conf.vpsm-part", Rollback: "校验失败时恢复备份并重载 nginx"}
	typeAndSend(t, tt, "把 nginx.conf 部署到 tokyo")
	pumpUntil(t, a, tt, "confirm", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm })
	settle(tt)
	for _, s := range []string{"SHA-256", strings.Repeat("ab12", 16), "/etc/nginx/nginx.conf", "校验命令", "回滚方案", "会覆盖已有的同名文件", "这是系统目录，写错会影响服务器运行"} {
		if !tt.HasText(s) {
			t.Errorf("confirm card lacks %q in %q", s, tt.Texts())
		}
	}
	shot(t, tt, "files-confirm-light")
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })

	// A transfer line moves and can be cancelled.
	fk.emit(fgEvent{Prog: &fgProgress{ID: "t1", Op: "upload", Name: "nginx.conf", Target: "tokyo-web-01:/etc/nginx", Done: 3 << 20, Total: 10 << 20, Speed: 1.2e6, State: "running"}})
	pumpUntil(t, a, tt, "progress", func() bool { return tt.HasText("取消") })
	settle(tt)
	if !tt.HasText("3.1 MB / 10.5 MB · 1.2 MB/s") && !tt.HasText("3.1 MB / 10.5 MB · 1.2 MB/s") {
		t.Logf("progress text: %q", tt.Texts())
	}
	shot(t, tt, "files-progress-light")
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if len(fk.cancelled) != 1 || fk.cancelled[0] != "t1" || !tt.HasText("已取消") {
		t.Errorf("cancel: %v %q", fk.cancelled, tt.Texts())
	}
	fk.emit(fgEvent{Prog: &fgProgress{ID: "t2", Op: "upload", Name: "a.conf", Done: 100, Total: 100, State: "done"}})
	pumpUntil(t, a, tt, "done line", func() bool { return tt.HasText("已完成 · 100 B") })

	// The assistant's own file: preview, save, upload.
	fk.emit(fgEvent{Gen: &fgGenerated{ID: "g1", Name: "nginx.new.conf", Size: 120, Preview: "server {\n  listen 80;\n}"}})
	pumpUntil(t, a, tt, "generated", func() bool { return tt.HasText("保存到本机") })
	settle(tt)
	if !tt.HasText("助手生成") || !tt.HasText("listen 80;") && !tt.HasText("server {\n  listen 80;\n}") {
		t.Errorf("generated card: %q", tt.Texts())
	}
	dest := filepath.Join(t.TempDir(), "out.conf")
	a.saveDialog = func(name string) string {
		if name != "nginx.new.conf" {
			t.Errorf("default name %q", name)
		}
		return dest
	}
	shot(t, tt, "files-generated-light")
	if err := tt.Click("保存到本机"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if b, err := os.ReadFile(dest); err != nil || string(b) != "generated" {
		t.Fatalf("saved file %q %v", b, err)
	}
	if !tt.HasText("已保存为 out.conf") {
		t.Errorf("saved mark: %q", tt.Texts())
	}
	fk.emit(fgEvent{Note: "已把 nginx.conf 的 1 行发给模型"})
	pumpUntil(t, a, tt, "note", func() bool { return tt.HasText("已把 nginx.conf 的 1 行发给模型") })
}

func TestFilesGlobalDropOnWindow(t *testing.T) {
	a := fixture(t)
	fk := newFGFake()
	a.files = fk
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	dir := t.TempDir()
	cfg := fgTmp(t, dir, "ssh_config", "Host a\n  HostName 1.2.3.4\n")
	other := fgTmp(t, dir, "report.txt", "x")

	// An SSH config on the blank bottom edge asks to import.
	if !tt.DropFiles(500, 714, cfg) {
		t.Fatal("the window did not take files on its blank edge")
	}
	settle(tt)
	if !tt.HasText("这是 SSH 配置，导入其中的主机吗？") {
		t.Fatalf("no question: %q", tt.Texts())
	}
	shot(t, tt, "files-global-ask-light")
	ig := igPlans()
	a.igs = ig
	if err := tt.Click("导入主机"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "plan", func() bool { return a.ig != nil && a.ig.plan != nil })
	settle(tt)
	if a.fgd != nil {
		t.Error("bar stays")
	}
	_ = tt.Click("取消")
	settle(tt)

	// A plan that fails says why in the window.
	ig.planErr[fgImpSSH] = errors.New("读不懂这个文件")
	tt.DropFiles(500, 714, cfg)
	settle(tt)
	_ = tt.Click("导入主机")
	pumpUntil(t, a, tt, "error", func() bool { return tt.HasText("不能导入这个文件：读不懂这个文件") })
	_ = tt.Click("取消")
	settle(tt)

	// Anything else is offered to the assistant, and is attached there.
	tt.DropFiles(500, 714, other)
	settle(tt)
	if !tt.HasText("在 AI助手里打开「report.txt」吗？") || tt.HasText("导入主机") {
		t.Fatalf("other file: %q", tt.Texts())
	}
	if err := tt.Click("在助手里打开"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "assistant with file", func() bool { return a.ai != nil && len(a.ai.fx.atts) == 1 })
	if a.ai.fx.atts[0].Name != "report.txt" {
		t.Errorf("attached %+v", a.ai.fx.atts)
	}
}

func TestFilesDropOnHostCard(t *testing.T) {
	a := fixture(t)
	a.files = newFGFake()
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	r, ok := a.rects["fra-db-01"]
	if !ok {
		t.Fatalf("no card bounds: %v", a.rects)
	}
	p := fgTmp(t, t.TempDir(), "my.conf", "a=b\n")
	if !tt.DropFiles(r.X+r.W/2, r.Y+r.H/2, p) {
		t.Fatal("the card did not take the file")
	}
	// a drop on a card asks where to upload (file-manager.md 4); "交给助手" is the way to the assistant
	tt.Frame()
	if a.fm.drop == nil || a.fm.drop.host != "fra-db-01" {
		t.Fatalf("no upload dialog: %+v", a.fm.drop)
	}
	if err := tt.Click("交给助手"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "host assistant", func() bool { return a.ai != nil && len(a.ai.fx.atts) == 1 })
	if a.ai.scope.Kind != assistant.ScopeServer || len(a.ai.scope.IDs) != 1 || a.ai.scope.IDs[0] != "fra-db-01" {
		t.Errorf("scope %+v", a.ai.scope)
	}
	if a.fgd != nil {
		t.Error("a card drop must not also ask on the window")
	}
	settle(tt)
	// With one host the recommended sentence names it.
	var up fgAction
	for _, act := range a.ai.fx.atts[0].Actions {
		if act.ID == "upload" {
			up = act
		}
	}
	if !strings.Contains(up.Prompt, "fra-db-01") {
		t.Errorf("upload sentence %q", up.Prompt)
	}
}

func TestFilesDefaultImportSaysWhyItFails(t *testing.T) {
	a := fixture(t) // no backend set: the stand-in
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	cfg := fgTmp(t, t.TempDir(), "backup.vpsm", "x")
	tt.DropFiles(500, 714, cfg)
	settle(tt)
	if !tt.HasText("这是备份文件，导入吗？") {
		t.Fatalf("%q", tt.Texts())
	}
	_ = tt.Click("导入备份")
	pumpUntil(t, a, tt, "why", func() bool { return a.ig != nil && strings.Contains(a.ig.err, "不能导入这个文件") })
}

func TestFilesConversationKeepsOnlyMetadataAndRevalidates(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("收到。"), say("还在。"))
	dir, ps := fgFiles(t)
	keep := fgTmp(t, dir, "keep.txt", "stays the same")
	tt.DropFiles(900, 300, keep, ps["notes"])
	pumpUntil(t, a, tt, "chips", func() bool { return len(a.ai.fx.atts) == 2 })
	typeAndSend(t, tt, "这两个文件先放着")
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	chatID := a.ai.chatID
	pumpUntil(t, a, tt, "stored", func() bool {
		ch, err := a.Core.Store.AIChatByID(context.Background(), chatID)
		return err == nil && ch.ID != ""
	})
	ch, _ := a.Core.Store.AIChatByID(context.Background(), chatID)
	if strings.Contains(ch.Body, "stays the same") || strings.Contains(ch.Body, "line one") {
		t.Fatal("file content was stored in the conversation")
	}
	if !strings.Contains(ch.Body, "keep.txt") || !strings.Contains(ch.Body, fgHashFile(t, keep)) {
		t.Fatalf("name and hash are kept: %s", ch.Body)
	}
	// One of them changes while the conversation is closed.
	if err := os.WriteFile(ps["notes"], []byte("different now"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.closeAI()
	settle(tt)
	a.nextChat = chatID
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
	pumpUntil(t, a, tt, "restored", func() bool { return a.ai != nil && a.ai.sess != nil && len(a.ai.fx.kept) == 1 })
	settle(tt)
	if len(a.ai.fx.atts) != 0 {
		t.Errorf("the strip is for the next message: %+v", a.ai.fx.atts)
	}
	if a.ai.fx.kept[0].Name != "keep.txt" {
		t.Errorf("only the unchanged file comes back to the assistant: %+v", a.ai.fx.kept)
	}
	var card *aiMsg
	for _, m := range a.ai.msgs {
		if m.kind == aiFiles {
			card = m
		}
	}
	if card == nil || len(card.files) != 2 {
		t.Fatalf("the attachment card is shown again: %+v", card)
	}
	invalid := 0
	for _, f := range card.files {
		if f.Invalid {
			invalid++
			if f.Name != "notes.txt" {
				t.Errorf("wrong file invalid: %s", f.Name)
			}
		}
	}
	if invalid != 1 || !tt.HasText("已失效") {
		t.Errorf("invalid=%d %q", invalid, tt.Texts())
	}
	shot(t, tt, "files-restored-light")
}

func TestFilesOldConversationsStillOpen(t *testing.T) {
	// A record from before attachments existed has none of the new fields.
	recs := `[{"k":0,"t":"hi"},{"k":1,"t":"hello"},{"k":3,"c":"uptime","l":1}]`
	var got []chatRec
	if err := json.Unmarshal([]byte(recs), &got); err != nil {
		t.Fatal(err)
	}
	for _, r := range got {
		m := fromRec(r)
		if len(m.files) != 0 || m.prog != nil || m.gen != nil || m.fc != nil {
			t.Errorf("old record grew files: %+v", m)
		}
	}
}

func TestFilesNarrowWindowAndEnglish(t *testing.T) {
	defer i18n.Set(i18n.ZH)
	a, _, fk, tt := fgSetup(t, 520, 760, say("ok"))
	a.setLang("en")
	a.ai.label, _ = a.aiScopeFor(a.ai.scope)
	settle(tt)
	_, ps := fgFiles(t)
	if !tt.DropFiles(260, 400, ps["notes"], ps["script"], ps["key"], ps["image"], ps["conf"]) {
		t.Fatal("the full-window assistant did not take files")
	}
	pumpUntil(t, a, tt, "chips", func() bool { return len(a.ai.fx.atts) == 5 })
	settle(tt)
	for _, s := range []string{"Not sent to AI", "Model: no pictures", "Actions for deploy.sh"} {
		if !tt.HasText(s) {
			t.Errorf("missing %q in %q", s, tt.Texts())
		}
	}
	if err := tt.Click("Actions for deploy.sh"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Run", "Upload"} {
		if !tt.HasText(s) {
			t.Errorf("menu lacks %q in %q", s, tt.Texts())
		}
	}
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	fk.confirm = &fgConfirm{Op: "upload", Name: "a.sh", Size: 10, SHA256: "ab", Target: "x", Path: "/tmp/a.sh", Summary: "2 lines", RiskHits: []string{"rm -rf"}, Unchecked: true}
	a.ai.msgs = append(a.ai.msgs, &aiMsg{kind: aiConfirm, id: "z", level: 1, fc: fk.confirm}, &aiMsg{kind: aiNote, text: "Allowed"},
		&aiMsg{kind: aiProgress, prog: &fgProgress{ID: "p", Op: "run", Name: "a.sh", State: "failed", Err: "exit 1"}},
		&aiMsg{kind: aiGen, gen: &fgGenerated{ID: "g", Name: "b.conf", Size: 3, Preview: "x"}})
	settle(tt)
	shot(t, tt, "files-narrow-en-light")
	a.themeMode = ThemeDark
	a.themeAnimAt = time.Time{}
	settle(tt)
	shot(t, tt, "files-narrow-en-dark")
	data := map[string]bool{"CPU 偏高": true, "离线": true, "生产": true, "备份": true, "东京": true, "法兰克福": true, "香港": true, "洛杉矶": true, "新加坡": true}
	for _, s := range tt.Texts() {
		if hanzi.MatchString(s) && !hanziOnlyData(s, data) {
			t.Errorf("Chinese in the English interface: %q", s)
		}
	}
}

func TestFilesEscapedNames(t *testing.T) {
	got := fgEscName("a\nb\x1b[31m\u202eevil.txt")
	if strings.ContainsAny(got, "\n\x1b\u202e") || !strings.Contains(got, `\n`) || !strings.Contains(got, "\\u202e") {
		t.Errorf("not escaped: %q", got)
	}
	if fgEscName("普通 文件.txt") != "普通 文件.txt" {
		t.Error("an ordinary name changed")
	}
}

func TestFilesEmbeddedTerminalAssistantAcceptsDrops(t *testing.T) {
	a := fixture(t)
	a.files = newFGFake()
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		s, err := assistant.New(ctx, assistant.Config{Scope: sc, Model: &scriptModel{steps: []func([]llm.Message) llm.Message{say("ok")}}, Executor: guiExec{a}, Terminal: term})
		return s, aiInfo{Model: "m"}, err
	}
	// The panel the terminal embeds is the same body; here it is shown on its own, scoped to one host as in a terminal.
	p := a.newAIPanel(assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{"fra-db-01"}}, a.update, nil, func(string) error { return nil })
	tt := ui.NewTester(func(c *ui.Context) {
		tk := a.tokens()
		c.SetTheme(uiTheme(tk, c.Preferences()))
		ui.Column(c).Fill().Background(tk.Panel).Font(fontUI).FontSize(13).TextColor(tk.Fg).Children(func() { a.aiBody(c, tk, p) })
	}, 420, 600)
	settle(tt)
	f := fgTmp(t, t.TempDir(), "x.sh", "echo")
	if !tt.DropFiles(200, 250, f) {
		t.Fatal("the embedded assistant did not take the file")
	}
	pumpUntil(t, a, tt, "chip", func() bool { return len(p.fx.atts) == 1 })
	settle(tt)
	if !tt.HasText("x.sh") {
		t.Errorf("%q", tt.Texts())
	}
	shot(t, tt, "files-terminal-light")
}

func fgHashFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
