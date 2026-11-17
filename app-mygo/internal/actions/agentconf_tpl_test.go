package actions

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Found on a real host: agent-configure with an empty configuration ("back to the defaults") failed with "写入配置失败"
// because the last command of the writing block was `[ -n "$NEWCONF" ] && …`, which is false for an empty value.
// The script is run here on this machine against a folder of its own.
func TestAgentConfigureTemplateEmptyAndHostile(t *testing.T) {
	env, _, _ := testEnv(t)
	render := func(conf string) string {
		res, err := Default(env).Call(context.Background(), approveNone(), "template.dry_run", mustJSON(map[string]any{"template": "agent-configure", "server": "web-1", "params": map[string]any{"配置": conf}}))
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
		for _, s := range d.Plan.Scripts {
			if s.Used {
				return s.Script
			}
		}
		t.Fatal("no script")
		return ""
	}
	run := func(conf string) (string, string) {
		root := t.TempDir()
		os.MkdirAll(filepath.Join(root, "data"), 0o755)
		os.WriteFile(filepath.Join(root, "data", "meta"), []byte("fmt=2\n"), 0o644)
		sc := render(conf)
		sc = strings.Replace(sc, "ETC=/etc/vpsmaster", "ETC="+filepath.Join(root, "etc"), 1)
		sc = strings.Replace(sc, "DATA=/var/lib/vpsmaster", "DATA="+filepath.Join(root, "data"), 1)
		sc = strings.Replace(sc, `$(id -u)`, "0", 1)
		out, _ := exec.Command("sh", "-c", sc).CombinedOutput()
		b, _ := os.ReadFile(filepath.Join(root, "etc", "agent.conf"))
		return string(out), string(b)
	}
	out, conf := run("")
	if !strings.Contains(out, `"ok":true`) || conf == "" {
		t.Errorf("an empty configuration failed: %s", out)
	}
	out, conf = run("th_cpu=70\ncustom_targets=x; touch /tmp/INJ-agentconf\nevil=1")
	if !strings.Contains(out, `"ok":true`) || !strings.Contains(conf, "th_cpu=70") || strings.Contains(conf, "touch") || strings.Contains(conf, "evil") {
		t.Errorf("configure: %s\n%s", out, conf)
	}
	if _, err := os.Stat("/tmp/INJ-agentconf"); err == nil {
		os.Remove("/tmp/INJ-agentconf")
		t.Errorf("a value was executed")
	}
}
