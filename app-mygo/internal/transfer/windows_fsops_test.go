package transfer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func wfoB(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func wfoRec(t *testing.T, r wfiRec) string {
	b, _ := json.Marshal(r)
	return "__VPSM_E__ " + wfoB(string(b)) + "\r\n"
}

// The listing records of the PowerShell script: names in UTF-8 whatever the console code page, links and junctions,
// hidden items, and the drive list.
func TestWfoParseListing(t *testing.T) {
	out := "__VPSM_T__ home " + wfoB(`C:\Users\管理员`) + "\r\n__VPSM_T__ path " + wfoB(`C:\Users\管理员\文档`) + "\r\n__VPSM_T__ begin\r\n" +
		wfoRec(t, wfiRec{N: "报告 1.docx", T: "f", S: 1234, M: 1700000000}) +
		wfoRec(t, wfiRec{N: "src", T: "d", M: 1700000001}) +
		wfoRec(t, wfiRec{N: "j", T: "l", L: `D:\data`, LD: true}) +
		wfoRec(t, wfiRec{N: "gone", T: "l", L: `D:\gone`, B: true}) +
		wfoRec(t, wfiRec{N: "desktop.ini", T: "f", H: true}) +
		"__VPSM_E__ not-base64!!\r\n"
	l, err := parseWfiListing(ExecResult{Stdout: []byte(out)}, `C:\Users\管理员\文档`, 100)
	if err != nil {
		t.Fatal(err)
	}
	if l.Path != `C:\Users\管理员\文档` || l.Home != `C:\Users\管理员` || !l.Windows || len(l.Entries) != 5 {
		t.Fatalf("%+v", l)
	}
	e := l.Entries[0]
	if e.Name != "报告 1.docx" || e.Kind != "file" || e.Size != 1234 || e.MTime.Unix() != 1700000000 || e.ModeString() != "" {
		t.Errorf("file %+v", e)
	}
	if j := l.Entries[2]; j.Kind != "link" || !j.IsDir() || j.Target != `D:\data` {
		t.Errorf("junction %+v", j)
	}
	if !l.Entries[3].Broken || !l.Entries[4].Hidden {
		t.Error("flags")
	}
	l, _ = parseWfiListing(ExecResult{Stdout: []byte(out)}, "", 2)
	if !l.Truncated || len(l.Entries) != 2 {
		t.Error("limit")
	}
	for k, want := range map[string]error{"missing": ErrNotFound, "notdir": ErrNotDir, "noread": ErrPermission} {
		if _, err := parseWfiListing(ExecResult{Stdout: []byte("__VPSM_T__ " + k + "\r\n")}, `C:\x`, 10); !errors.Is(err, want) {
			t.Errorf("%s: %v", k, err)
		}
	}
}

// wfoRemote records the PowerShell it is given and answers with a fixed output.
type wfoRemote struct {
	scripts []string
	out     string
}

func (w *wfoRemote) Windows() bool { return true }
func (w *wfoRemote) Exec(_ context.Context, cmd string, stdin []byte, _ bool) (ExecResult, error) {
	w.scripts = append(w.scripts, cmd+"\n"+string(stdin))
	return ExecResult{Stdout: []byte(w.out)}, nil
}
func (w *wfoRemote) ExecIO(context.Context, string, io.Reader, io.Writer, bool) (ExecResult, error) {
	return ExecResult{}, errors.New("unused")
}
func (w *wfoRemote) OpenSFTP(context.Context) (SFTP, error) { return nil, ErrNoSFTP }

func TestWfoOpsCheckPathsAndQuote(t *testing.T) {
	ctx := context.Background()
	w := &wfoRemote{out: "__VPSM_T__ ok\r\n"}
	rem := w
	if err := Mkdir(ctx, rem, `C:\data\new 'x'`, false); err != nil {
		t.Fatal(err)
	}
	if err := Rename(ctx, rem, `C:\data\a`, `C:\data\b`, false); err != nil {
		t.Fatal(err)
	}
	if err := Remove(ctx, rem, `C:\data\a`, false); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`C:\`, `C:\Windows`, `relative\x`, `C:\data\`} {
		if err := Remove(ctx, rem, bad, false); err == nil {
			t.Errorf("remove %q accepted", bad)
		}
	}
	if len(w.scripts) != 3 {
		t.Fatalf("%d scripts", len(w.scripts))
	}
	w.out = "__VPSM_T__ exists\r\n"
	if err := Mkdir(ctx, rem, `C:\data\x`, false); !errors.Is(err, ErrExists) {
		t.Errorf("exists: %v", err)
	}
	w.out = "__VPSM_T__ denied\r\n"
	if err := Remove(ctx, rem, `C:\data\x`, false); !errors.Is(err, ErrPermission) {
		t.Errorf("denied: %v", err)
	}
	if !strings.Contains(wfiListScript(`C:\it's`), `'C:\it''s'`) {
		t.Error("quoting")
	}
}
