package gui

// End to end through the interface: files dropped on the assistant, a scripted model, the real action registry and
// transfer code, the dev fleet (alpine on 2204). Skipped when the fleet is not there.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// fgE2EApp is an app whose assistant has the real engine, actions and file service (as defaultSession wires them)
// and one real server: the alpine container of the dev fleet.
func fgE2EApp(t *testing.T, steps ...func([]llm.Message) llm.Message) (*App, *ui.Tester) {
	t.Helper()
	key, err := filepath.Abs(filepath.Join("..", "..", "..", "dev", "keys", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(key); err != nil {
		t.Skip("dev fleet key not found; run dev/fleet/up.sh")
	}
	a, m, _ := aiApp(t, steps...)
	ctx := context.Background()
	if err := a.Core.Store.SaveServer(ctx, store.Server{ID: "alpine", Alias: "alpine", Host: "127.0.0.1", Port: 2204, Username: "root", AuthType: "key", KeyPath: key, Sort: 9}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Core.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	tg, err := a.Core.Resolve(ctx, "alpine")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Core.Pool.Exec(ctx, tg, "true", nil, nil); err != nil {
		t.Skipf("fleet not reachable: %v", err)
	}
	a.newSession = func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error) {
		cfg := assistant.Config{Scope: sc, Model: m, Executor: guiExec{a}, Terminal: term, Actions: a.actionRegistry(),
			ActionAuto: func(r actions.Request) bool { return a.autoApprove("assistant", r) }}
		a.fgWire(&cfg, fgSessFrom(ctx))
		s, err := assistant.New(ctx, cfg)
		return s, aiInfo{Model: "deepseek-chat"}, err
	}
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if err := tt.Click("AI助手"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "session", func() bool { return a.ai != nil && a.ai.sess != nil })
	settle(tt)
	return a, tt
}

func fgRemote(t *testing.T, a *App, cmd string) (string, int) {
	t.Helper()
	ctx := context.Background()
	tg, err := a.Core.Resolve(ctx, "alpine")
	if err != nil {
		t.Fatal(err)
	}
	res, err := a.Core.Pool.Exec(ctx, tg, cmd, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(res.Stdout) + string(res.Stderr)), res.ExitCode
}

// A file dropped on the assistant, uploaded after the user approves the card that shows its real SHA-256; the
// transfer line ends "done", the server has the same bytes, and closing the conversation lets go of the attachments.
func TestFilesE2EDropUploadApprove(t *testing.T) {
	dst := "/tmp/gui-e2e-" + hex.EncodeToString(randBytes(4)) + "/data.bin"
	a, tt := fgE2EApp(t,
		call("c1", "file", map[string]any{"op": "upload", "file": "f1", "servers": []string{"alpine"}, "remote_path": dst, "make_dirs": true}, ""),
		say("传好了。"))
	t.Cleanup(func() { fgRemote(t, a, "rm -rf "+filepath.Dir(dst)) })
	content := make([]byte, 200<<10)
	rand.Read(content)
	sum := sha256.Sum256(content)
	want := hex.EncodeToString(sum[:])
	p := fgTmp(t, t.TempDir(), "data.bin", string(content))
	if !tt.DropFiles(900, 300, p) {
		t.Fatal("the assistant did not take the file")
	}
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	sess := a.ai.fx.sess
	typeAndSend(t, tt, "把 data.bin 传到 alpine")
	pumpUntil(t, a, tt, "confirm", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm })
	settle(tt)
	for _, s := range []string{want, "alpine", dst, "data.bin"} {
		if !tt.HasText(s) {
			t.Errorf("the card lacks %q in %q", s, tt.Texts())
		}
	}
	card := a.ai.last()
	if card.fc == nil || card.fc.SHA256 != want || card.fc.Op != "upload" || card.double {
		t.Fatalf("card %+v double %v", card.fc, card.double)
	}
	if _, code := fgRemote(t, a, "test -e "+dst); code == 0 {
		t.Fatal("on the server before approval")
	}
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	settle(tt)
	if out, code := fgRemote(t, a, "sha256sum "+dst); code != 0 || !strings.HasPrefix(out, want) {
		t.Fatalf("on the server: %q %d", out, code)
	}
	var line *fgProgress
	for _, m := range a.ai.msgs {
		if m.kind == aiProgress {
			line = m.prog
		}
	}
	if line == nil || line.State != "done" || line.Op != "upload" || line.Total != int64(len(content)) {
		t.Fatalf("progress line %+v", line)
	}
	if !tt.HasText("传好了。") {
		t.Errorf("answer missing: %q", tt.Texts())
	}
	// audit: the host keeps the files detail
	var found bool
	for _, e := range a.actionLog() {
		if e.Action == "file.upload" && strings.Contains(e.Detail, want) {
			found = true
		}
	}
	if !found {
		t.Errorf("the audit trail lacks the upload detail: %+v", a.actionLog())
	}
	// closing the assistant lets go of the conversation's attachments
	core := a.fileAPI().(*fgCore)
	if len(core.Set(sess).List()) != 1 {
		t.Fatal("the set should still hold the file")
	}
	a.closeAI()
	core.mu.Lock()
	_, kept := core.sets[sess]
	core.mu.Unlock()
	if kept {
		t.Error("closing the assistant must drop the attachments")
	}
}

// A system directory asks twice; a file that changed after it was attached is refused with a friendly line.
func TestFilesE2ESystemDirAsksTwiceAndDeny(t *testing.T) {
	a, tt := fgE2EApp(t,
		call("c1", "file", map[string]any{"op": "upload", "file": "f1", "servers": []string{"alpine"}, "remote_path": "/etc/gui-e2e-sys.conf"}, ""),
		say("好的。"))
	t.Cleanup(func() { fgRemote(t, a, "rm -f /etc/gui-e2e-sys.conf") })
	p := fgTmp(t, t.TempDir(), "sys.conf", "x=1\n")
	tt.DropFiles(900, 300, p)
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	typeAndSend(t, tt, "放到 /etc")
	pumpUntil(t, a, tt, "confirm", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm })
	settle(tt)
	card := a.ai.last()
	if !card.double || card.level.String() != "high" || card.fc == nil || !card.fc.SysDir {
		t.Fatalf("a system directory is high and asks twice: %+v double %v level %v", card.fc, card.double, card.level)
	}
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if card.state != "second" || !tt.HasText("确认执行") {
		t.Fatalf("state %q texts %q", card.state, tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "turn end", func() bool { return !a.ai.busy })
	if _, code := fgRemote(t, a, "test -e /etc/gui-e2e-sys.conf"); code == 0 {
		t.Fatal("denied, yet on the server")
	}
}

func TestFilesE2EChangedAfterApprovalAndNotPermittedNotes(t *testing.T) {
	dst := "/tmp/gui-e2e-" + hex.EncodeToString(randBytes(4)) + ".txt"
	a, tt := fgE2EApp(t,
		call("c1", "file", map[string]any{"op": "peek", "file": "f1"}, ""),
		say("我没法看。"),
		call("c2", "file", map[string]any{"op": "upload", "file": "f1", "servers": []string{"alpine"}, "remote_path": dst}, ""),
		say("中止了。"))
	t.Cleanup(func() { fgRemote(t, a, "rm -f "+dst) })
	p := fgTmp(t, t.TempDir(), "n.txt", "one\n")
	tt.DropFiles(900, 300, p)
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	typeAndSend(t, tt, "看看内容")
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy })
	settle(tt)
	if !tt.HasText("助手没有读取这个文件的权限") {
		t.Errorf("the not-permitted line is missing: %q", tt.Texts())
	}
	a.ai.send("传上去")
	pumpUntil(t, a, tt, "confirm", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm })
	settle(tt)
	if err := os.WriteFile(p, []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "answer", func() bool { return tt.HasText("中止了。") })
	settle(tt)
	if !tt.HasText("文件在你批准之后被改动了") {
		for _, m := range a.ai.msgs {
			t.Logf("msg kind %d text %q summary %q err %v name %q state %q", m.kind, m.text, m.summary, m.isErr, m.name, m.state)
		}
		t.Errorf("the changed-file line is missing")
	}
	if _, code := fgRemote(t, a, "test -e "+dst); code == 0 {
		t.Fatal("the changed file was sent")
	}
}

// The cancel button of the progress line stops the transfer through the wiring (fgWire -> OnCancel -> ctx).
func TestFilesE2ECancelButtonStopsTransfer(t *testing.T) {
	dir := "/tmp/gui-e2e-" + hex.EncodeToString(randBytes(4))
	a, tt := fgE2EApp(t,
		call("c1", "file", map[string]any{"op": "upload", "file": "f1", "servers": []string{"alpine"}, "remote_path": dir + "/big.bin", "make_dirs": true}, ""),
		say("ok"))
	t.Cleanup(func() { fgRemote(t, a, "rm -rf "+dir) })
	big := make([]byte, 150<<20)
	rand.Read(big)
	p := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(p, big, 0o600); err != nil {
		t.Fatal(err)
	}
	tt.DropFiles(900, 300, p)
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	core := a.fileAPI().(*fgCore)
	sess := a.ai.fx.sess
	// press cancel as soon as the first bytes moved, the way the button does
	unsub := core.Subscribe(sess, func(ev fgEvent) {
		if ev.Prog != nil && ev.Prog.State == "running" && ev.Prog.Done > 0 {
			core.Cancel(sess, ev.Prog.ID)
		}
	})
	defer unsub()
	typeAndSend(t, tt, "传大文件")
	pumpUntil(t, a, tt, "confirm", func() bool { m := a.ai.last(); return m != nil && m.kind == aiConfirm })
	settle(tt)
	if err := tt.Click("执行"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(60 * time.Second)
	pumpUntil(t, a, tt, "done", func() bool {
		select {
		case <-deadline:
			t.Fatal("transfer was not cancelled")
		default:
		}
		return !a.ai.busy
	})
	settle(tt)
	var line *fgProgress
	for _, m := range a.ai.msgs {
		if m.kind == aiProgress {
			line = m.prog
		}
	}
	if line == nil || line.State != "cancelled" {
		t.Fatalf("progress line %+v", line)
	}
	if out, _ := fgRemote(t, a, "ls -A "+dir+" 2>/dev/null"); strings.TrimSpace(out) != "" {
		t.Fatalf("left on the server: %q", out)
	}
}

func randBytes(n int) []byte { b := make([]byte, n); rand.Read(b); return b }

func TestFgConfirmFromPreview(t *testing.T) {
	pv := &actions.Preview{Kind: "run", Targets: []string{"a", "b"}, Root: true,
		Files:  []actions.PreviewFile{{ID: "f1", Name: "x.sh", Size: 10, SHA256: "ab"}},
		Script: &actions.PreviewScript{Lines: 3, Interpreter: "sh", InterpreterOK: true, CRLF: true, Level: "high", Hits: []actions.PreviewHit{{Line: 2, Text: "rm -rf /x", Level: "high"}}}}
	fc, ok := fgConfirmFrom(pv)
	if !ok || fc.Op != "run" || fc.Name != "x.sh" || fc.SHA256 != "ab" || fc.Target != "a, b" || len(fc.RiskHits) != 1 || !strings.Contains(fc.Summary, "CRLF") {
		t.Fatalf("%+v %v", fc, ok)
	}
	dep, _ := fgConfirmFrom(&actions.Preview{Kind: "deploy", Files: pv.Files, RemotePath: "/etc/x.conf"})
	if !dep.Unchecked {
		t.Error("a deploy without a check command must say so")
	}
	if _, ok := fgConfirmFrom(&actions.Preview{Kind: "peek", Files: pv.Files}); ok {
		t.Error("a read is not a file operation card")
	}
	if _, ok := fgConfirmFrom(nil); ok {
		t.Error("nil preview")
	}
}

func TestFgForgetStopsRunningTransfers(t *testing.T) {
	c := newFGCore(nil)
	stopped := 0
	c.OnCancel("s1", "t1", func() { stopped++ })
	c.OnCancel("s2", "t2", func() { stopped += 10 })
	c.Forget("s1")
	if stopped != 1 {
		t.Fatalf("stopped %d", stopped)
	}
	c.Cancel("s1", "t1")
	if stopped != 1 {
		t.Fatal("forgotten transfer cancelled again")
	}
}
