package cmdspec

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDryRun(t *testing.T) {
	tp, err := ParseManifest(`
id: d
name: d
risk: medium
root: true
needs: [curl]
effects: {ports: ["{{端口}}"]}
params:
  - { name: 端口, type: int, default: 80, min: 1, max: 65535 }
  - { name: 口令, type: secret }
  - { name: 清理, type: bool }
scripts:
  apt: |
    echo {{端口}} {{口令}}
    {{#if 清理}}rm -rf /var/cache/x{{/if}}
  windows: Write-Output {{端口}}
`)
	if err != nil {
		t.Fatal(err)
	}
	p, err := DryRun(tp, map[string]any{"口令": "s3cr3t pass", "清理": true}, "apt", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := jsonOf(p)
	if strings.Contains(b, "s3cr3t") {
		t.Fatalf("secret leaked: %s", b)
	}
	if p.Selected != "apt" || len(p.Scripts) != 2 || !p.Scripts[0].Used || p.Scripts[1].Used {
		t.Errorf("%+v", p)
	}
	if !strings.Contains(p.Scripts[0].Script, "echo 80 '***'") || !strings.Contains(p.Scripts[0].Script, "rm -rf") {
		t.Errorf("script %q", p.Scripts[0].Script)
	}
	if p.Effective != "high" || p.Declared != "medium" || !p.Root || p.Effects == nil {
		t.Errorf("%+v", p)
	}
	if q, _ := DryRun(tp, nil, "dnf", nil); q.Selected != "" || q.Skip == "" {
		t.Errorf("dnf: %+v", q)
	}
	if _, err := DryRun(tp, map[string]any{"端口": 0}, "", nil); err == nil {
		t.Error("range not checked")
	}
	if q, _ := DryRun(tp, nil, "windows", nil); q.Selected != "windows" {
		t.Errorf("%+v", q)
	}
}

func jsonOf(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}
