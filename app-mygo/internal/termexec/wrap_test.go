package termexec

import (
	"errors"
	"strings"
	"testing"
)

func TestWrapEchoNeverHoldsAMarker(t *testing.T) {
	const n = "0123456789abcdef"
	for _, sh := range []Shell{Posix, Fish, PowerShell, Cmd} {
		line := mustWrap(t, sh, n, "echo hello")
		if strings.Contains(line, "__VPSM_BEG_"+n) || strings.Contains(line, "__VPSM_END_"+n) || strings.Contains(line, "__VPSM_END_") || strings.Contains(line, "__VPSM_BEG_") {
			t.Errorf("%s: the typed line already holds a marker:\n%s", sh, line)
		}
		if !strings.Contains(line, "echo hello") || strings.ContainsAny(line, "\r\n") {
			t.Errorf("%s: %q", sh, line)
		}
	}
}

func TestWrapShapes(t *testing.T) {
	const n = "0123456789abcdef"
	if got := mustWrap(t, Posix, n, "ls -l"); got != `printf '%s%s\n' '__VPSM_' 'BEG_0123456789abcdef'; { ls -l; }; printf '\n%s%s_%d__\n' '__VPSM_' 'END_0123456789abcdef' $?` {
		t.Errorf("posix: %s", got)
	}
	if got := mustWrap(t, Posix, n, "sleep 1 &"); !strings.Contains(got, "{ sleep 1 & }") {
		t.Errorf("background: %s", got)
	}
	if got := mustWrap(t, Posix, n, "a && b ;"); !strings.Contains(got, "{ a && b; }") {
		t.Errorf("trailing semicolon: %s", got)
	}
	if got := mustWrap(t, Fish, n, "ls"); !strings.Contains(got, "begin; ls; end;") || !strings.HasSuffix(got, "$status") {
		t.Errorf("fish: %s", got)
	}
	if got := mustWrap(t, PowerShell, n, "Get-Date"); !strings.Contains(got, ". { Get-Date }") || !strings.Contains(got, "$LASTEXITCODE") || !strings.HasPrefix(got, "Write-Host (") {
		t.Errorf("powershell: %s", got)
	}
	if got := mustWrap(t, Cmd, n, "dir"); got != "echo __VPSM^_BEG_0123456789abcdef& dir & call set vpsm_rc=%^errorlevel%& call echo.& call echo __VPSM^_END_0123456789abcdef_%^vpsm_rc%__" {
		t.Errorf("cmd: %s", got)
	}
}

func TestPrepare(t *testing.T) {
	bad := []struct {
		sh  Shell
		cmd string
	}{
		{Posix, ""}, {Posix, "   "}, {Posix, "echo a\necho b"}, {Posix, "echo a\recho b"}, {Posix, "echo \x01"}, {Posix, "echo \x7f"},
		{Posix, "echo __VPSM_END_0123456789abcdef_0__"}, {Posix, "echo __VPSM_"}, {Posix, "echo 'open"}, {Posix, `echo "open`},
		{Posix, `echo a\`}, {Posix, "# only a comment"}, {Posix, strings.Repeat("a", MaxCommand+1)},
		{Fish, "echo 'x"}, {PowerShell, "Write-Host 'x"}, {PowerShell, "Get-Date `"}, {PowerShell, "<# c #> ls"}, {Cmd, `echo "x`}, {"tcsh", "ls"},
	}
	for _, b := range bad {
		if _, err := Prepare(b.sh, b.cmd); !errors.Is(err, ErrBadCommand) {
			t.Errorf("%s %q: accepted (%v)", b.sh, b.cmd, err)
		}
	}
	good := []struct {
		sh        Shell
		cmd, want string
	}{
		{Posix, "ls -l", "ls -l"},
		{Posix, "ls -l # list", "ls -l"},
		{Posix, `echo "a # b" # c`, `echo "a # b"`},
		{Posix, `echo 'a # b'#c`, `echo 'a # b'#c`},
		{Posix, `echo a#b`, `echo a#b`},
		{Posix, `echo \# x`, `echo \# x`},
		{Posix, `echo $'x'; ls;#c`, `echo $'x'; ls;`},
		{Posix, "echo\ta", "echo\ta"},
		{PowerShell, "Get-Date # now", "Get-Date"},
		{PowerShell, "Write-Host 'it''s'", "Write-Host 'it''s'"},
		{Cmd, `echo "a" & dir`, `echo "a" & dir`},
		{Fish, `echo 'a\'b' # c`, `echo 'a\'b'`},
	}
	for _, g := range good {
		got, err := Prepare(g.sh, g.cmd)
		if err != nil || got != g.want {
			t.Errorf("%s %q: got %q, %v; want %q", g.sh, g.cmd, got, err, g.want)
		}
	}
}

func TestDetectShell(t *testing.T) {
	for _, c := range []struct {
		os, prompt string
		want       Shell
	}{
		{"linux", "user@h:~$ ", Posix}, {"linux", "root@h:/# ", Posix}, {"windows", "PS C:\\Users\\a> ", PowerShell},
		{"windows", `C:\Users\a>`, Cmd}, {"windows", `deepin@DEEPIN-ROG C:\Users\deepin>`, Cmd}, {"windows", "", PowerShell}, {"", "", Posix},
	} {
		if got := DetectShell(c.os, c.prompt); got != c.want {
			t.Errorf("%q %q: %s, want %s", c.os, c.prompt, got, c.want)
		}
	}
}

func TestClean(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"plain\r\ntext\r\n", "plain\ntext\n"},
		{"\x1b[1;31mred\x1b[0m", "red"},
		{"a\rb", "b"},
		{"abc\rX", "Xbc"},
		{"abc\b\bX", "aXc"},
		{"abc\r\x1b[K", ""},
		{"hello\x1b[3D\x1b[K", "hello"},
		{"x\x1b]0;a title\x07y\x1b]8;;http://x\x1b\\z", "xyz"},
		{"\x1b(Bok\x1b[?2004h", "ok"},
		{"bell\x07\x00done", "belldone"},
		{"中文\r\n", "中文\n"},
	} {
		if got, _ := Clean([]byte(c.in), true); got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
	// a sequence or character cut off at the end waits for the next piece
	got, rest := Clean([]byte("ab\x1b[3"), false)
	if got != "ab" || string(rest) != "\x1b[3" {
		t.Errorf("cut escape: %q %q", got, rest)
	}
	got, rest = Clean([]byte("ab\xe4\xb8"), false)
	if got != "ab" || len(rest) != 2 {
		t.Errorf("cut rune: %q %q", got, rest)
	}
	got, rest = Clean([]byte("ab\x1b[3"), true)
	if got != "ab" || len(rest) != 0 {
		t.Errorf("final: %q %q", got, rest)
	}
}

func TestLimit(t *testing.T) {
	s := strings.Repeat("0123456789", 5000)
	out, cut := Limit(s, 3000)
	if cut == 0 || !strings.HasPrefix(out, "0123456789") || !strings.HasSuffix(out, "0123456789") || !strings.Contains(out, "bytes omitted") || len(out) > 3100 {
		t.Fatalf("%d %d", len(out), cut)
	}
	if out, cut := Limit("short", 100); out != "short" || cut != 0 {
		t.Fatal(out)
	}
	// multibyte text is not cut in the middle of a character
	zh := strings.Repeat("中", 5000)
	out, _ = Limit(zh, 1000)
	if strings.ContainsRune(out, '\uFFFD') {
		t.Fatal("cut inside a character")
	}
}
