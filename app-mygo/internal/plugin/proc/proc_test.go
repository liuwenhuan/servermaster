//go:build !windows

package proc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// plrtSetup 写一个 sh 脚本当插件。
func plrtSetup(t *testing.T, script string) (*Runner, Spec) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &Runner{DataRoot: t.TempDir()}
	return r, Spec{PluginID: "demo", Dir: dir, Command: []string{"sh", "run.sh"}, Timeout: 10 * time.Second}
}

func plrtKind(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

func TestPlrtSuccessAndRequest(t *testing.T) {
	r, s := plrtSetup(t, `cat > "$HOME/req.json"; echo '{"ok":true,"result":{"n":1}}'`)
	s.AllowedSecrets = []string{"token"}
	res, err := r.Run(context.Background(), s, Request{Action: "a", Profile: "p",
		Params:   map[string]any{"x": 1},
		Settings: map[string]any{"s": "v"},
		Secrets:  map[string]string{"token": "tok-12345", "other": "zzzzzzzz"}})
	if err != nil || !res.OK || string(res.Result) != `{"n":1}` {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	b, _ := os.ReadFile(filepath.Join(r.DataRoot, "demo", "req.json"))
	var req Request
	if err := json.Unmarshal(b, &req); err != nil {
		t.Fatal(err)
	}
	if req.API != 1 || req.Plugin != "demo" || req.Action != "a" || req.Profile != "p" {
		t.Fatalf("req=%+v", req)
	}
	if req.Secrets["token"] != "tok-12345" {
		t.Fatal("声明的密钥应传入")
	}
	if _, ok := req.Secrets["other"]; ok {
		t.Fatal("未声明的密钥不应传入")
	}
}

func TestPlrtPluginError(t *testing.T) {
	r, s := plrtSetup(t, `echo '{"ok":false,"error":"boom"}'`)
	res, err := r.Run(context.Background(), s, Request{})
	if err != nil || res.OK || res.Error != "boom" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestPlrtPreview(t *testing.T) {
	r, s := plrtSetup(t, `echo '{"ok":true,"result":1,"preview":{"will":"delete"}}'`)
	res, err := r.Run(context.Background(), s, Request{})
	if err != nil || string(res.Preview) != `{"will":"delete"}` {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestPlrtProtocolErrors(t *testing.T) {
	for name, script := range map[string]string{
		"empty":   `true`,
		"garbage": `echo hello`,
		"two":     `echo '{"ok":true}'; echo '{"ok":true}'`,
	} {
		r, s := plrtSetup(t, script)
		_, err := r.Run(context.Background(), s, Request{})
		if plrtKind(err) != KindProtocol {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}

func TestPlrtNonZeroExit(t *testing.T) {
	r, s := plrtSetup(t, `echo oops >&2; exit 3`)
	res, err := r.Run(context.Background(), s, Request{})
	if plrtKind(err) != KindExit || !strings.Contains(err.Error(), "oops") {
		t.Fatalf("err=%v", err)
	}
	if res.ExitCode != 3 {
		t.Fatalf("exit=%d", res.ExitCode)
	}
	// ok 响应但非零退出也是错误
	r, s = plrtSetup(t, `echo '{"ok":true}'; exit 1`)
	if _, err := r.Run(context.Background(), s, Request{}); plrtKind(err) != KindExit {
		t.Fatalf("err=%v", err)
	}
}

func TestPlrtTimeoutKillsGroup(t *testing.T) {
	r, s := plrtSetup(t, `sleep 300 & echo $! > "$HOME/child.pid"; wait`)
	s.Timeout = 500 * time.Millisecond
	t0 := time.Now()
	_, err := r.Run(context.Background(), s, Request{})
	if plrtKind(err) != KindTimeout {
		t.Fatalf("err=%v", err)
	}
	if time.Since(t0) > 6*time.Second {
		t.Fatal("超时后没有及时返回")
	}
	plrtAssertDead(t, filepath.Join(r.DataRoot, "demo", "child.pid"))
}

func TestPlrtCancelKillsGroup(t *testing.T) {
	r, s := plrtSetup(t, `sleep 300 & echo $! > "$HOME/child.pid"; wait`)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(400 * time.Millisecond); cancel() }()
	_, err := r.Run(ctx, s, Request{})
	if plrtKind(err) != KindCanceled {
		t.Fatalf("err=%v", err)
	}
	plrtAssertDead(t, filepath.Join(r.DataRoot, "demo", "child.pid"))
}

// 正常退出但留下后台孩子：也应被清掉。
func TestPlrtLeftoverChildKilled(t *testing.T) {
	r, s := plrtSetup(t, `sleep 300 >/dev/null 2>&1 & echo $! > "$HOME/child.pid"; echo '{"ok":true}'`)
	if _, err := r.Run(context.Background(), s, Request{}); err != nil {
		t.Fatal(err)
	}
	plrtAssertDead(t, filepath.Join(r.DataRoot, "demo", "child.pid"))
}

func plrtAssertDead(t *testing.T, pidFile string) {
	t.Helper()
	var pid int
	for i := 0; i < 20; i++ {
		b, err := os.ReadFile(pidFile)
		if err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			if pid > 0 {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("没有读到子进程 pid")
	}
	for i := 0; i < 40; i++ {
		// 已被杀但未被回收的僵尸算死
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil || strings.Contains(string(b), ") Z ") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("子进程 %d 仍然存活", pid)
}

func TestPlrtOutputTooLarge(t *testing.T) {
	r, s := plrtSetup(t, `yes aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`)
	t0 := time.Now()
	_, err := r.Run(context.Background(), s, Request{})
	if plrtKind(err) != KindTooLarge {
		t.Fatalf("err=%v", err)
	}
	if time.Since(t0) > 8*time.Second {
		t.Fatal("输出过大没有及时终止")
	}
}

func TestPlrtStderrRedactedAndCapped(t *testing.T) {
	r, s := plrtSetup(t, `
read -r line
echo "got token SUPER SECRET-123 in log" >&2
echo "tok=SUPER+SECRET-123" >&2
yes xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx | head -c 300000 >&2
echo '{"ok":false,"error":"bad SUPER SECRET-123","result":null}'`)
	s.AllowedSecrets = []string{"token"}
	res, err := r.Run(context.Background(), s, Request{Secrets: map[string]string{"token": "SUPER SECRET-123"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Stderr, "SECRET-123") {
		t.Fatalf("stderr 未擦除: %q", res.Stderr[:200])
	}
	if !strings.Contains(res.Stderr, "got token *** in log") {
		t.Fatalf("stderr=%q", res.Stderr[:100])
	}
	if !res.Truncated || len(res.Stderr) > MaxStderr+100 {
		t.Fatalf("stderr 应被截断: %d", len(res.Stderr))
	}
	if strings.Contains(res.Error, "SECRET-123") {
		t.Fatalf("error 未擦除: %q", res.Error)
	}
}

func TestPlrtResultRedacted(t *testing.T) {
	r, s := plrtSetup(t, `cat >/dev/null; echo '{"ok":true,"result":{"echo":"my-secret-value"}}'`)
	s.AllowedSecrets = []string{"k"}
	res, err := r.Run(context.Background(), s, Request{Secrets: map[string]string{"k": "my-secret-value"}})
	if err != nil || strings.Contains(string(res.Result), "my-secret-value") {
		t.Fatalf("res=%s err=%v", res.Result, err)
	}
}

func TestPlrtSecretsNotInEnvOrArgs(t *testing.T) {
	t.Setenv("APP_PRIVATE_THING", "leak-me-please")
	r, s := plrtSetup(t, `
env > "$HOME/env.txt"
echo "$@" > "$HOME/args.txt"
cat /proc/$$/cmdline | tr '\0' ' ' > "$HOME/cmdline.txt"
cat >/dev/null
echo '{"ok":true}'`)
	s.AllowedSecrets = []string{"token"}
	if _, err := r.Run(context.Background(), s, Request{Secrets: map[string]string{"token": "S3CRET-VALUE"}}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"env.txt", "args.txt", "cmdline.txt"} {
		b, _ := os.ReadFile(filepath.Join(r.DataRoot, "demo", f))
		if strings.Contains(string(b), "S3CRET-VALUE") {
			t.Errorf("%s 含密钥", f)
		}
		if strings.Contains(string(b), "leak-me-please") {
			t.Errorf("%s 继承了应用环境变量", f)
		}
	}
	b, _ := os.ReadFile(filepath.Join(r.DataRoot, "demo", "env.txt"))
	if !strings.Contains(string(b), "HOME="+filepath.Join(r.DataRoot, "demo")) {
		t.Errorf("HOME 应为数据目录: %s", b)
	}
}

func TestPlrtCwdIsPluginDir(t *testing.T) {
	r, s := plrtSetup(t, `pwd > "$HOME/cwd.txt"; echo '{"ok":true}'`)
	if _, err := r.Run(context.Background(), s, Request{}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(r.DataRoot, "demo", "cwd.txt"))
	want, _ := filepath.EvalSymlinks(s.Dir)
	got, _ := filepath.EvalSymlinks(strings.TrimSpace(string(b)))
	if got != want {
		t.Fatalf("cwd=%s want=%s", got, want)
	}
}

func TestPlrtCommandResolution(t *testing.T) {
	r, s := plrtSetup(t, `x`)
	s.Command = []string{"../escape.sh"}
	if _, err := r.Run(context.Background(), s, Request{}); plrtKind(err) != KindStart {
		t.Fatalf("越界命令应被拒绝: %v", err)
	}
	s.Command = []string{"no-such-interpreter-xyz"}
	if _, err := r.Run(context.Background(), s, Request{}); plrtKind(err) != KindStart {
		t.Fatalf("err=%v", err)
	}
	s.PluginID = "../evil"
	if _, err := r.Run(context.Background(), s, Request{}); plrtKind(err) != KindStart {
		t.Fatalf("非法 id 应被拒绝: %v", err)
	}
}

func TestPlrtTimeoutClamp(t *testing.T) {
	if ClampTimeout(0) != DefaultTimeout || ClampTimeout(time.Hour) != MaxTimeout || ClampTimeout(time.Second) != time.Second {
		t.Fatal("clamp")
	}
}

func TestPlrtPickCommand(t *testing.T) {
	m := map[string][]string{"default": {"d"}, "unix": {"u"}, "linux": {"l"}, "linux-arm64": {"la"}}
	for _, c := range []struct{ os, arch, want string }{
		{"linux", "amd64", "l"}, {"linux", "arm64", "la"}, {"darwin", "arm64", "u"}, {"windows", "amd64", "d"},
	} {
		if g := PickCommand(m, c.os, c.arch); len(g) != 1 || g[0] != c.want {
			t.Errorf("%s/%s: %v", c.os, c.arch, g)
		}
	}
	if PickCommand(nil, "linux", "amd64") != nil {
		t.Fatal("nil")
	}
}

func TestPlrtSandboxStrict(t *testing.T) {
	r, s := plrtSetup(t, `
if (exec 3<>/dev/tcp/1.1.1.1/53) 2>/dev/null; then n=net; else n=nonet; fi
echo "$n" > "$HOME/net.txt"
echo '{"ok":true}'`)
	s.Sandbox = "strict"
	s.Command = []string{"bash", "run.sh"}
	res, err := r.Run(context.Background(), s, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) == 0 {
		t.Fatal("应有隔离状态提示")
	}
	if !BwrapAvailable() {
		if res.Isolated {
			t.Fatal("无 bwrap 不应声称已隔离")
		}
		t.Skip("bwrap 不可用，只验证了“未隔离”提示")
	}
	if !res.Isolated {
		t.Fatal("bwrap 可用时应隔离")
	}
	b, _ := os.ReadFile(filepath.Join(r.DataRoot, "demo", "net.txt"))
	if strings.TrimSpace(string(b)) != "nonet" {
		t.Fatalf("隔离后不应有网络: %s", b)
	}
	// 要求隔离但不可用 → 拒绝（用不存在的 bwrap 情形无法模拟，这里仅验证可用时通过）
	s.RequireIsolation = true
	if _, err := r.Run(context.Background(), s, Request{}); err != nil {
		t.Fatal(err)
	}
}
