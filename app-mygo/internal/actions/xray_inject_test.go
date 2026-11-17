//go:build !windows

package actions

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A string parameter with spaces is split into words by the renderer, so `NAME={{x}}` with "a touch /tmp/f" became a
// second command. Found while testing the xray command on a real host: the head of the script (up to the first real
// step) must treat every value as data.
func TestXrayParamsWithSpacesAreNotCommands(t *testing.T) {
	env, _, _ := testEnv(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "INJECTED")
	evil := "a touch " + marker
	res, err := Default(env).Call(context.Background(), approveNone(), "template.dry_run", mustJSON(map[string]any{
		"template": "xray", "server": "web-1",
		"params": map[string]any{"伪装域名": evil, "UUID或密码": evil, "WS路径": evil, "节点名称": evil},
	}))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	var d struct {
		Plan struct {
			Scripts []struct {
				Key    string `json:"key"`
				Script string `json:"script"`
				Used   bool   `json:"used"`
			} `json:"scripts"`
		} `json:"plan"`
	}
	json.Unmarshal(b, &d)
	var script string
	for _, s := range d.Plan.Scripts {
		if s.Used {
			script = s.Script
		}
	}
	i := strings.Index(script, "TMP=$(mktemp")
	if i < 0 {
		t.Fatalf("script not found: %s", b)
	}
	head := script[:i]
	if out, err := exec.Command("sh", "-c", head+"\n:").CombinedOutput(); err != nil {
		t.Logf("head: %v %s", err, out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("a value with spaces ran as a command:\n%s", head)
	}
}

// Cancelling a run kills the script with TERM; the temporary folder (with the downloaded installer) must go too.
func TestXrayCancelCleansItsTempDir(t *testing.T) {
	env, _, _ := testEnv(t)
	res, err := Default(env).Call(context.Background(), approveNone(), "template.dry_run", mustJSON(map[string]any{"template": "xray", "server": "web-1"}))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	var d struct {
		Plan struct {
			Scripts []struct {
				Script string `json:"script"`
				Used   bool   `json:"used"`
			} `json:"scripts"`
		} `json:"plan"`
	}
	json.Unmarshal(b, &d)
	var script string
	for _, s := range d.Plan.Scripts {
		if s.Used {
			script = s.Script
		}
	}
	i := strings.Index(script, `step "检查环境"`)
	if i < 0 {
		t.Fatal("script shape changed")
	}
	tmp := t.TempDir()
	cmd := exec.Command("sh", "-c", script[:i]+"\ncp /dev/null \"$TMP/installer\"; echo ready; sleep 30\n")
	cmd.Env = append(os.Environ(), "TMPDIR="+tmp)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	out.Read(buf) // "ready": the folder exists
	syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	cmd.Wait()
	if ents, _ := os.ReadDir(tmp); len(ents) != 0 {
		t.Errorf("left behind after TERM: %v", ents)
	}
}
