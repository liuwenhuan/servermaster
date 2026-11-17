package actions

// fs.copy between two servers: streamed through this machine (default) and direct (the source runs rsync/scp with a
// forwarded agent). The servers are the in-process fake SSH servers of fs_test.go; for the direct copy the "source"
// runs this machine's real ssh, rsync and scp, which log in to the fake destination with the key the app forwards.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// fsdEnv is fssEnv with servers that log in with keys kept in the (memory) keychain: "a" and "b", each its own key.
func fsdEnv(t *testing.T) (*Env, *Registry, map[string]*fssServer, map[string]ssh.PublicKey) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	t.Cleanup(c.Close)
	ctx := context.Background()
	servers, pubs := map[string]*fssServer{}, map[string]ssh.PublicKey{}
	user := os.Getenv("USER")
	if user == "" {
		user = "tester"
	}
	for i, id := range []string{"a", "b"} {
		s := fssStart(t)
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		sp, _ := ssh.NewPublicKey(pub)
		s.accept(sp)
		blk, _ := ssh.MarshalPrivateKey(priv, "")
		servers[id], pubs[id] = s, sp
		h, p, _ := net.SplitHostPort(s.addr)
		port, _ := strconv.Atoi(p)
		cred := core.Credentials{PrivateKey: string(pem.EncodeToMemory(blk))}
		sv := store.Server{ID: id, Alias: id, Host: h, Port: port, Username: user, AuthType: "key", KeyPath: core.KeyInKeychain, Sort: i}
		if _, err := c.SaveServer(ctx, sv, cred); err != nil {
			t.Fatal(err)
		}
		res, err := c.Probe(ctx, sv, core.Credentials{})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetHostKey(ctx, id, res.Fingerprint); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	fsHomes.Range(func(k, _ any) bool { fsHomes.Delete(k); return true })
	env := &Env{Core: c, Host: &fakeHost{}}
	return env, Default(env), servers, pubs
}

func fsdNeed(t *testing.T, tools ...string) {
	for _, x := range tools {
		if _, err := exec.LookPath(x); err != nil {
			t.Skipf("%s is not installed", x)
		}
	}
}

// fsdBin puts stand-in programs first on the PATH of a fake server's commands.
func fsdBin(t *testing.T, s *fssServer, progs map[string]string) {
	dir := t.TempDir()
	for name, body := range progs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	s.env = append(s.env, "PATH="+dir+":"+os.Getenv("PATH"))
	s.mu.Unlock()
}

func fsdSHA(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func fsdTree(t *testing.T, root string) {
	fssWrite(t, filepath.Join(root, "站点", "index.html"), "<h1>你好</h1>")
	fssWrite(t, filepath.Join(root, "站点", "css", "a b.css"), "body{}")
	fssWrite(t, filepath.Join(root, "empty.txt"), "")
	fssWrite(t, filepath.Join(root, "big.bin"), strings.Repeat("0123456789abcdef", 3<<16))
	os.MkdirAll(filepath.Join(root, "空目录"), 0o755)
}

func fsdCheckTree(t *testing.T, src, dst string) {
	t.Helper()
	for _, f := range []string{"站点/index.html", "站点/css/a b.css", "empty.txt", "big.bin"} {
		if fsdSHA(t, filepath.Join(src, f)) != fsdSHA(t, filepath.Join(dst, f)) {
			t.Errorf("%s differs", f)
		}
	}
	if fi, err := os.Stat(filepath.Join(dst, "空目录")); err != nil || !fi.IsDir() {
		t.Errorf("empty folder: %v", err)
	}
}

// fsdNoLeft checks that no temporary folder or link is left on the servers.
func fsdNoLeft(t *testing.T, dirs ...string) {
	t.Helper()
	fssNoParts(t, dirs...)
	for _, d := range dirs {
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".vpsm-direct-") || strings.HasPrefix(e.Name(), "vpsm-direct.") {
				t.Errorf("left behind: %s", filepath.Join(d, e.Name()))
			}
		}
	}
}

// Streamed copy: files with Chinese names, an empty file, a few MB, a folder; SHA-256 equal on both sides; the three
// answers to a name conflict (overwrite, skip = not copied, keep both = another name); the mode is in the result.
func TestFsCopyStream(t *testing.T) {
	env, reg, srv := fssEnv(t)
	a, b := srv["a"], srv["b"]
	fsdTree(t, filepath.Join(a.home, "src", "网站"))
	fssWrite(t, filepath.Join(a.home, "src", "数据.bin"), strings.Repeat("数据", 1<<20))
	fssWrite(t, filepath.Join(a.home, "src", "空"), "")
	os.MkdirAll(filepath.Join(b.home, "dst"), 0o755)
	fc := &fssCaller{}
	gui := fc.caller("gui")
	for _, n := range []string{"数据.bin", "空"} {
		out, err := fssCall(t, reg, gui, "fs.copy", map[string]any{"server": "a", "path": filepath.Join(a.home, "src", n), "to_server": "b", "to_dir": filepath.Join(b.home, "dst")})
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		if out["mode"] != "stream" || out["method"] != "stream" || out["sha256"] != fsdSHA(t, filepath.Join(a.home, "src", n)) || fsdSHA(t, filepath.Join(b.home, "dst", n)) != out["sha256"] {
			t.Errorf("%s: %v", n, out)
		}
	}
	out, err := fssCall(t, reg, gui, "fs.copy", map[string]any{"server": "a", "path": filepath.Join(a.home, "src", "网站"), "to_server": "b", "to_dir": filepath.Join(b.home, "dst")})
	if err != nil {
		t.Fatal(err)
	}
	fsdCheckTree(t, filepath.Join(a.home, "src", "网站"), filepath.Join(b.home, "dst", "网站"))
	if out["files"] != float64(4) {
		t.Errorf("folder: %v", out)
	}
	// conflicts: without overwrite refused (the window's "skip" copies nothing), overwrite replaces, keep both is a name
	fssWrite(t, filepath.Join(a.home, "src", "数据.bin"), "changed")
	args := map[string]any{"server": "a", "path": filepath.Join(a.home, "src", "数据.bin"), "to_server": "b", "to_dir": filepath.Join(b.home, "dst")}
	if _, err := fssCall(t, reg, gui, "fs.copy", args); Code(err) != "exists" {
		t.Errorf("existing: %v", err)
	}
	args["name"] = "数据 (1).bin"
	if _, err := fssCall(t, reg, gui, "fs.copy", args); err != nil || fssRead(t, filepath.Join(b.home, "dst", "数据 (1).bin")) != "changed" {
		t.Errorf("keep both: %v", err)
	}
	delete(args, "name")
	args["overwrite"] = true
	if _, err := fssCall(t, reg, gui, "fs.copy", args); err != nil || fssRead(t, filepath.Join(b.home, "dst", "数据.bin")) != "changed" {
		t.Errorf("overwrite: %v", err)
	}
	// a folder into itself on the same server is refused
	if _, err := fssCall(t, reg, gui, "fs.copy", map[string]any{"server": "a", "path": filepath.Join(a.home, "src"), "to_server": "a", "to_dir": filepath.Join(a.home, "src", "网站")}); Code(err) != "bad_args" {
		t.Errorf("into itself: %v", err)
	}
	// the audit trail says how it was copied
	h := env.Host.(*fakeHost)
	h.mu.Lock()
	var last Event
	for _, ev := range h.Events {
		if ev.Action == "fs.copy" && ev.Err == "" {
			last = ev
		}
	}
	h.mu.Unlock()
	if !strings.Contains(last.Detail, `"copy_mode":"stream"`) || strings.Contains(last.Detail, "agent_forwarded_to") {
		t.Errorf("audit: %s", last.Detail)
	}
	fsdNoLeft(t, a.home, b.home)
}

// Cancelling a streamed copy leaves nothing on either server.
func TestFsCopyStreamCancel(t *testing.T) {
	_, reg, srv := fssEnv(t)
	a, b := srv["a"], srv["b"]
	fssWrite(t, filepath.Join(a.home, "src", "big.bin"), strings.Repeat("y", 3<<20))
	fsdTree(t, filepath.Join(a.home, "src", "d"))
	os.MkdirAll(filepath.Join(b.home, "dst"), 0o755)
	a.slow.Store(true)
	for _, p := range []string{"big.bin", "d"} {
		var once sync.Once
		c := Caller{Source: "gui", Approve: func(context.Context, Request) error { return nil }, Progress: func(p Progress) {
			if p.Done > 0 && p.Cancel != nil {
				once.Do(p.Cancel)
			}
		}}
		raw, _ := json.Marshal(map[string]any{"server": "a", "path": filepath.Join(a.home, "src", p), "to_server": "b", "to_dir": filepath.Join(b.home, "dst")})
		if _, err := reg.Call(context.Background(), c, "fs.copy", raw); Code(err) != "cancelled" {
			t.Errorf("%s: %v (%s)", p, err, Code(err))
		}
	}
	if ents, _ := os.ReadDir(filepath.Join(b.home, "dst")); len(ents) != 0 {
		t.Errorf("left on the destination: %v", ents)
	}
	fsdNoLeft(t, a.home, b.home)
}

func fsdCheck(t *testing.T, reg *Registry) map[string]any {
	t.Helper()
	out, err := fssCall(t, reg, (&fssCaller{}).caller("gui"), "fs.direct_check", map[string]any{"server": "a", "to_server": "b"})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// When a direct copy is possible, and the reason when it is not.
func TestFsDirectCheck(t *testing.T) {
	fsdNeed(t, "ssh", "ssh-keyscan", "rsync")
	// password logins
	_, preg, _ := fssEnv(t)
	if out := fsdCheck(t, preg); out["available"] != false || !strings.Contains(out["reason"].(string), "用密码登录") {
		t.Errorf("password: %v", out)
	}

	env, reg, srv, _ := fsdEnv(t)
	a := srv["a"]
	if out := fsdCheck(t, reg); out["available"] != true || out["tool"] != "rsync" {
		t.Fatalf("keys: %v", out)
	}
	// the check forwards an agent without any key
	a.mu.Lock()
	lists := append([][]string(nil), a.agentLists...)
	a.mu.Unlock()
	if len(lists) == 0 || len(lists[len(lists)-1]) != 0 {
		t.Errorf("the check's agent: %v", lists)
	}

	// the source's sshd does not forward agents
	a.mu.Lock()
	a.noAgent = true
	a.mu.Unlock()
	if out := fsdCheck(t, reg); out["available"] != false || !strings.Contains(out["reason"].(string), "AllowAgentForwarding") {
		t.Errorf("no agent: %v", out)
	}
	a.mu.Lock()
	a.noAgent = false
	a.mu.Unlock()

	// the source cannot reach the destination (ssh-keyscan gets nothing), or sees another host key
	saved := append([]string(nil), a.env...)
	fsdBin(t, a, map[string]string{"ssh-keyscan": "exit 1"})
	if out := fsdCheck(t, reg); out["available"] != false || !strings.Contains(out["reason"].(string), "连不到") || !strings.Contains(out["reason"].(string), "5 秒") {
		t.Errorf("unreachable: %v", out)
	}
	a.mu.Lock()
	a.env = saved
	a.mu.Unlock()
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	os_, _ := ssh.NewSignerFromKey(other)
	line := "127.0.0.1 " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(os_.PublicKey())))
	fsdBin(t, a, map[string]string{"ssh-keyscan": "echo '" + line + "'"})
	if out := fsdCheck(t, reg); out["available"] != false || !strings.Contains(out["reason"].(string), "主机密钥") {
		t.Errorf("other host key: %v", out)
	}
	a.mu.Lock()
	a.env = saved
	a.mu.Unlock()

	// a destination behind a jump host
	sv, _ := env.Core.Server("b")
	sv.JumpID = "a"
	if _, err := env.Core.SaveServer(context.Background(), sv, core.Credentials{}); err != nil {
		t.Fatal(err)
	}
	if out := fsdCheck(t, reg); out["available"] != false || !strings.Contains(out["reason"].(string), "经跳板连接") {
		t.Errorf("jump: %v", out)
	}
	// fs.copy direct says why it cannot
	_, err := fssCall(t, reg, (&fssCaller{}).caller("gui"), "fs.copy", map[string]any{"server": "a", "path": "/etc/hostname", "to_server": "b", "to_dir": "/tmp", "mode": "direct", "allow_agent_forward": true})
	if Code(err) != "not_available" || !strings.Contains(err.Error(), "经跳板连接") {
		t.Errorf("copy direct behind a jump host: %v", err)
	}
}

// The direct copy with rsync and with scp: content and hashes, only the destination's key in the forwarded agent,
// the agent closed afterwards, nothing left behind, the consent required and always asked.
func TestFsDirectCopy(t *testing.T) {
	fsdNeed(t, "ssh", "ssh-keyscan", "rsync", "scp")
	env, reg, srv, pubs := fsdEnv(t)
	a, b := srv["a"], srv["b"]
	tmpA := t.TempDir()
	a.mu.Lock()
	a.env = append(a.env, "TMPDIR="+tmpA)
	a.mu.Unlock()
	fsdTree(t, filepath.Join(a.home, "src", "网站"))
	fssWrite(t, filepath.Join(a.home, "src", "数据 备份.bin"), strings.Repeat("数据", 1<<20))
	fssWrite(t, filepath.Join(a.home, "src", "空"), "")
	var agents []*sshx.LimitedAgent
	fsDirectAgent = func(ag *sshx.LimitedAgent) { agents = append(agents, ag) }
	t.Cleanup(func() { fsDirectAgent, fsDirectTool = nil, "" })
	fc := &fssCaller{}
	gui := fc.caller("gui")
	direct := func(tool, p, dir string, extra map[string]any) (map[string]any, error) {
		fsDirectTool = tool
		args := map[string]any{"server": "a", "path": filepath.Join(a.home, "src", p), "to_server": "b", "to_dir": dir, "mode": "direct", "allow_agent_forward": true}
		for k, v := range extra {
			args[k] = v
		}
		return fssCall(t, reg, gui, "fs.copy", args)
	}

	// the consent is required
	if _, err := fssCall(t, reg, gui, "fs.copy", map[string]any{"server": "a", "path": filepath.Join(a.home, "src", "空"), "to_server": "b", "to_dir": b.home, "mode": "direct"}); Code(err) != "bad_args" {
		t.Errorf("without allow_agent_forward: %v", err)
	}
	for _, tool := range []string{"rsync", "scp"} {
		dir := filepath.Join(b.home, tool)
		os.MkdirAll(dir, 0o755)
		for _, n := range []string{"数据 备份.bin", "空"} {
			out, err := direct(tool, n, dir, nil)
			if err != nil {
				t.Fatalf("%s %s: %v", tool, n, err)
			}
			want := fsdSHA(t, filepath.Join(a.home, "src", n))
			if out["mode"] != "direct" || out["method"] != tool || out["sha256"] != want || fsdSHA(t, filepath.Join(dir, n)) != want || out["agent_forwarded_to"] != "a" {
				t.Errorf("%s %s: %v", tool, n, out)
			}
		}
		out, err := direct(tool, "网站", dir, nil)
		if err != nil {
			t.Fatalf("%s folder: %v", tool, err)
		}
		fsdCheckTree(t, filepath.Join(a.home, "src", "网站"), filepath.Join(dir, "网站"))
		if out["files"] != float64(4) {
			t.Errorf("%s folder: %v", tool, out)
		}
		// a second time: refused without overwrite, replaced with it
		if _, err := direct(tool, "空", dir, nil); Code(err) != "exists" {
			t.Errorf("%s existing: %v", tool, err)
		}
		fssWrite(t, filepath.Join(a.home, "src", "空"), "now full "+tool)
		if _, err := direct(tool, "空", dir, map[string]any{"overwrite": true}); err != nil || fssRead(t, filepath.Join(dir, "空")) != "now full "+tool {
			t.Errorf("%s overwrite: %v", tool, err)
		}
		fssWrite(t, filepath.Join(a.home, "src", "空"), "")
	}

	// what the source saw in the forwarded agent: the destination's key, nothing else
	a.mu.Lock()
	lists := append([][]string(nil), a.agentLists...)
	conn := a.agentConn
	a.mu.Unlock()
	wantKey := "ssh-ed25519 " + ssh.FingerprintSHA256(pubs["b"])
	seen := 0
	for _, l := range lists {
		if len(l) == 0 {
			continue // the check's empty agent
		}
		seen++
		if len(l) != 1 || l[0] != wantKey {
			t.Errorf("forwarded agent listed %v, want only %s", l, wantKey)
		}
	}
	if seen == 0 {
		t.Error("no forwarded agent was seen")
	}
	// every agent is closed, used at most fsDirectSigns times, and the connection that carried it is gone
	if len(agents) == 0 {
		t.Fatal("no agent")
	}
	used := 0
	for _, ag := range agents {
		if !ag.Closed() || ag.Signs() > fsDirectSigns {
			t.Errorf("agent closed=%v signs=%d", ag.Closed(), ag.Signs())
		}
		if ag.Signs() > 0 {
			used++
		}
		if keys, _ := ag.List(); len(keys) != 0 {
			t.Error("a closed agent still lists keys")
		}
	}
	if used == 0 {
		t.Error("no agent signed anything")
	}
	if _, _, err := conn.OpenChannel("auth-agent@openssh.com", nil); err == nil {
		t.Error("the agent can still be reached after the copy")
	}
	// scp would follow links: a folder with one is refused
	os.Symlink("/etc/hostname", filepath.Join(a.home, "src", "网站", "link"))
	os.MkdirAll(filepath.Join(b.home, "scp2"), 0o755)
	if _, err := direct("scp", "网站", filepath.Join(b.home, "scp2"), nil); err == nil || !strings.Contains(err.Error(), "symbolic links") {
		t.Errorf("scp with links: %v", err)
	}
	// rsync skips the link and copies the rest
	os.MkdirAll(filepath.Join(b.home, "rsync2"), 0o755)
	if _, err := direct("rsync", "网站", filepath.Join(b.home, "rsync2"), nil); err != nil {
		t.Errorf("rsync with links: %v", err)
	} else if _, err := os.Lstat(filepath.Join(b.home, "rsync2", "网站", "link")); !os.IsNotExist(err) {
		t.Error("rsync copied a link")
	}
	// the audit trail records the mode and where the agent went
	h := env.Host.(*fakeHost)
	h.mu.Lock()
	var detail string
	for _, ev := range h.Events {
		if ev.Action == "fs.copy" && ev.Err == "" && strings.Contains(ev.Detail, `"copy_mode":"direct"`) {
			detail = ev.Detail
		}
	}
	h.mu.Unlock()
	if !strings.Contains(detail, `"agent_forwarded_to":"a"`) {
		t.Errorf("audit: %q", detail)
	}
	fsdNoLeft(t, a.home, b.home, tmpA, filepath.Join(b.home, "rsync"), filepath.Join(b.home, "scp"))
}

// A direct copy is always asked: an automatic approval does not cover it; the window's approval text names the risk.
func TestFsDirectAlwaysAsked(t *testing.T) {
	fsdNeed(t, "ssh", "ssh-keyscan", "rsync")
	_, reg, srv, _ := fsdEnv(t)
	a, b := srv["a"], srv["b"]
	fssWrite(t, filepath.Join(a.home, "f"), "x")
	var asked []Request
	c := Caller{Source: "assistant", AutoBy: func(Request) (string, string) { return AutoPolicy, "high" },
		Approve: func(_ context.Context, r Request) error { asked = append(asked, r); return ErrDenied }}
	raw, _ := json.Marshal(map[string]any{"server": "a", "path": filepath.Join(a.home, "f"), "to_server": "b", "to_dir": b.home, "mode": "direct", "allow_agent_forward": true})
	if _, err := reg.Call(context.Background(), c, "fs.copy", raw); Code(err) != "denied" {
		t.Errorf("auto-approved direct copy: %v", err)
	}
	if len(asked) != 1 || asked[0].Level != risk.High || !asked[0].Preview.AlwaysAsk || asked[0].Preview.AgentForward != "a" ||
		!strings.Contains(strings.Join(asked[0].Preview.Notes, "\n"), "root 可以借用") {
		t.Errorf("asked: %+v", asked)
	}
	if _, err := os.Stat(filepath.Join(b.home, "f")); !os.IsNotExist(err) {
		t.Error("copied without approval")
	}
	// the stream copy of the same file is auto-approved as before
	asked = nil
	raw, _ = json.Marshal(map[string]any{"server": "a", "path": filepath.Join(a.home, "f"), "to_server": "b", "to_dir": b.home})
	if _, err := reg.Call(context.Background(), c, "fs.copy", raw); err != nil || len(asked) != 0 {
		t.Errorf("stream: %v, asked %d", err, len(asked))
	}
}

// Cancelling a direct copy stops rsync on the source and leaves nothing on either side.
func TestFsDirectCancel(t *testing.T) {
	fsdNeed(t, "ssh", "ssh-keyscan", "rsync")
	_, reg, srv, _ := fsdEnv(t)
	a, b := srv["a"], srv["b"]
	tmpA := t.TempDir()
	marker := filepath.Join(t.TempDir(), "started")
	a.mu.Lock()
	a.env = append(a.env, "TMPDIR="+tmpA)
	a.mu.Unlock()
	rsync, _ := exec.LookPath("rsync")
	fsdBin(t, a, map[string]string{"rsync": "touch " + marker + "; sleep 30; exec " + rsync + " \"$@\""})
	fssWrite(t, filepath.Join(a.home, "f"), "x")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 200; i++ {
			if _, err := os.Stat(marker); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		cancel()
	}()
	raw, _ := json.Marshal(map[string]any{"server": "a", "path": filepath.Join(a.home, "f"), "to_server": "b", "to_dir": b.home, "mode": "direct", "allow_agent_forward": true})
	start := time.Now()
	_, err := reg.Call(ctx, Caller{Source: "gui", Approve: func(context.Context, Request) error { return nil }}, "fs.copy", raw)
	if Code(err) != "cancelled" {
		t.Errorf("cancel: %v", err)
	}
	if time.Since(start) > 20*time.Second {
		t.Error("the cancel did not stop rsync")
	}
	time.Sleep(300 * time.Millisecond)
	out, _ := exec.Command("pgrep", "-f", marker).Output()
	if len(bytes.TrimSpace(out)) > 0 {
		t.Errorf("the stand-in rsync still runs: %s", out)
	}
	if _, err := os.Stat(filepath.Join(b.home, "f")); !os.IsNotExist(err) {
		t.Error("the file arrived")
	}
	fsdNoLeft(t, a.home, b.home, tmpA)
}

// The agent itself: one key, read-only, a limited number of signatures, nothing after Close.
func TestLimitedAgent(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	ag, err := sshx.NewLimitedAgent(1, priv)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := ag.List()
	if len(keys) != 1 {
		t.Fatalf("keys %d", len(keys))
	}
	pk, _ := ssh.ParsePublicKey(keys[0].Marshal())
	if _, err := ag.Sign(pk, []byte("data")); err != nil {
		t.Fatal(err)
	}
	if _, err := ag.Sign(pk, []byte("data")); err == nil {
		t.Error("a second signature")
	}
	if ag.RemoveAll() == nil || ag.Lock([]byte("x")) == nil {
		t.Error("the agent took a change")
	}
	ag.Close()
	if keys, _ := ag.List(); len(keys) != 0 {
		t.Error("keys after Close")
	}
}
