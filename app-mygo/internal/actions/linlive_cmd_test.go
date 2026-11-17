package actions

// Live tests of the built-in and custom commands on the real Linux host. See linlive_test.go.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func linJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestLinLiveCommands(t *testing.T) {
	env, _, _ := linEnvNamed(t, "lin", "lin2")
	linSh(t, env, "mkdir -p /tmp/vpsm-qa-ops; rm -f /tmp/vpsm-qa-ops/PWNED")
	// 1. read-only built-ins, on both aliases at once
	for _, id := range []string{"disk", "top", "ports", "ssh-failures"} {
		st := time.Now()
		res, err, asked := linCall(t, env, "ops.run_template", map[string]any{"template": id, "servers": []string{"lin", "lin2"}})
		out := linJSON(res.Data)
		if len(out) > 700 {
			out = out[:700]
		}
		t.Logf("%s: err=%v asked=%d in %v summary=%q\n  %s", id, err, len(asked), time.Since(st), res.Summary, out)
		if err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	// 2. dry-run of the changing built-ins with hostile values
	hostile := "ssh; touch /tmp/vpsm-qa-ops/PWNED #"
	for id, params := range map[string]map[string]any{
		"restart-service": {"服务": hostile},
		"install":         {"包名": "curl $(touch /tmp/vpsm-qa-ops/PWNED) `id`"},
		"clean-logs":      {"保留天数": 7},
		"reboot":          {},
		"upgrade":         {"自动重启": false},
		"docker":          {},
	} {
		res, err := Default(env).Call(context.Background(), approveNone(), "template.dry_run", mustJSON(map[string]any{"template": id, "params": params, "server": "lin"}))
		s := linJSON(res.Data)
		if len(s) > 900 {
			s = s[:900]
		}
		t.Logf("dry_run %s: err=%v\n  %s", id, err, s)
	}
	// 2b. an int parameter with an injection is refused before anything is sent
	_, err, _ := linCall(t, env, "ops.run_template", map[string]any{"template": "clean-logs", "servers": []string{"lin"}, "params": map[string]any{"保留天数": "7; touch /tmp/vpsm-qa-ops/PWNED"}})
	t.Logf("int injection: %v", err)
	if err == nil {
		t.Errorf("int injection accepted")
	}
	// 3. a saved custom command: hostile string, bool + when, secret, result protocol
	manifest := `spec: 2
id: qa-echo
name: QA echo
group: QA
risk: medium
result: true
params:
  - { name: 文本, type: string, default: "" }
  - { name: 详细, type: bool, default: false }
  - { name: 额外, type: string, default: "", when: "详细" }
  - { name: 令牌, type: secret, default: "" }
scripts:
  linux: |
    set -- {{文本}}
    N=$#
    echo "args=$N first=$1"
    echo "extra=[{{额外}}] detailed={{详细}}"
    printf '__VPSM_RESULT__{"ok":true,"title":"QA","summary":"%s args on {{name}}@{{host}}","blocks":[{"kind":"kv","pairs":[["arg1","%s"],["token_len","%s"]]}]}\n' "$N" "$(printf '%s' "$1" | tr -d '"\\')" "$(printf '%s' {{令牌}} | wc -c)"
`
	if _, err, _ := linCall(t, env, "template.save", map[string]any{"manifest": manifest}); err != nil {
		t.Fatalf("save: %v", err)
	}
	for _, tc := range []map[string]any{
		{"文本": `a'b"c$(touch /tmp/vpsm-qa-ops/PWNED);` + "`id`" + `\n 中文 end`, "详细": true, "额外": "x y", "令牌": "s3cr3t'pass word"},
		{"文本": "plain"},
		{"文本": "one", "额外": "should be ignored while hidden"},
	} {
		res, err, _ := linCall(t, env, "ops.run_template", map[string]any{"template": "qa-echo", "servers": []string{"lin", "lin2"}, "params": tc})
		s := linJSON(res.Data)
		t.Logf("qa-echo %v:\n  err=%v summary=%q\n  %s", tc, err, res.Summary, s)
		if strings.Contains(s, "s3cr3t") {
			t.Errorf("secret leaked in the result")
		}
	}
	if linSh(t, env, "test -e /tmp/vpsm-qa-ops/PWNED && echo PWNED || echo clean") != "clean" {
		t.Errorf("injection executed on the host")
	}
	// 4. the service-check example against ssh (read-only)
	res, err, _ := linCall(t, env, "ops.run_template", map[string]any{"template": "service-check", "servers": []string{"lin"}, "params": map[string]any{"服务": "ssh", "端口": 22}})
	t.Logf("service-check (example not saved -> expect unknown template): err=%v %s", err, linJSON(res.Data))
}

func mustJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
func approveNone() Caller {
	return Caller{Source: "test", Approve: func(context.Context, Request) error { return nil }}
}
