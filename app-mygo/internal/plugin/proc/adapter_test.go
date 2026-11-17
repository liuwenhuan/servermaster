//go:build !windows

package proc

import (
	"context"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/plugin"
)

func TestPlrtAdapter(t *testing.T) {
	r, s := plrtSetup(t, `cat >/dev/null; echo '{"ok":true,"result":{"summary":"done","n":2}}'`)
	var seen *Result
	r.OnResult = func(id string, res *Result, err error) { seen = res }
	r.SandboxFor = func(string) (string, bool) { return "", false }
	pr, err := r.RunProcess(context.Background(), plugin.ProcRequest{
		PluginID: "demo", Dir: s.Dir, Command: s.Command, TimeoutS: 5, Action: "a",
		Secrets: map[string]string{"token": "abcdef123"},
	})
	if err != nil || !pr.OK || pr.Summary != "done" {
		t.Fatalf("pr=%+v err=%v", pr, err)
	}
	if m, _ := pr.Data.(map[string]any); m["n"] != float64(2) {
		t.Fatalf("data=%v", pr.Data)
	}
	if seen == nil {
		t.Fatal("OnResult 未调用")
	}
	// 插件报错不是 error
	r2, s2 := plrtSetup(t, `echo '{"ok":false,"error":"nope"}'`)
	pr, err = r2.RunProcess(context.Background(), plugin.ProcRequest{PluginID: "demo", Dir: s2.Dir, Command: s2.Command})
	if err != nil || pr.OK || pr.Error != "nope" {
		t.Fatalf("pr=%+v err=%v", pr, err)
	}
	// 运行时错误是 error
	r3, s3 := plrtSetup(t, `exit 2`)
	if _, err = r3.RunProcess(context.Background(), plugin.ProcRequest{PluginID: "demo", Dir: s3.Dir, Command: s3.Command}); err == nil {
		t.Fatal("非零退出应是 error")
	}
}
