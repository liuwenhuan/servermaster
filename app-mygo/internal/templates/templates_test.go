package templates

import (
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/risk"
)

func byID(t *testing.T, id string) Template {
	t.Helper()
	all, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, tp := range all {
		if tp.ID == id {
			return tp
		}
	}
	t.Fatalf("no template %s", id)
	return Template{}
}

func TestScriptForFamilies(t *testing.T) {
	up := byID(t, "upgrade")
	for fam, want := range map[string]string{"apt": "apt", "dnf": "dnf", "apk": "apk", "windows": "windows", "": "linux"} {
		key, _, ok := up.ScriptFor(fam)
		if fam == "" {
			if ok {
				t.Errorf("upgrade has no generic linux script, but ScriptFor(\"\") ok")
			}
			continue
		}
		if !ok || key != want {
			t.Errorf("ScriptFor(%q) = %s %v", fam, key, ok)
		}
	}
	dk := byID(t, "docker")
	if _, _, ok := dk.ScriptFor("windows"); ok {
		t.Error("docker should not support windows")
	}
	if key, _, ok := dk.ScriptFor("apk"); !ok || key != "linux" {
		t.Error("docker should fall back to linux")
	}
}

func TestRenderIfAndQuote(t *testing.T) {
	up := byID(t, "upgrade")
	_, s, _ := up.ScriptFor("apt")
	off, err := up.Render(s, nil, false)
	if err != nil || strings.Contains(off, "reboot") {
		t.Fatalf("default off: %q %v", off, err)
	}
	on, _ := up.Render(s, map[string]any{"自动重启": true}, false)
	if !strings.Contains(on, "systemctl reboot") {
		t.Fatalf("on: %q", on)
	}
	_, w, _ := up.ScriptFor("windows")
	won, _ := up.Render(w, map[string]any{"自动重启": "true"}, true)
	if !strings.Contains(won, "-AutoReboot") || strings.Contains(won, "-IgnoreReboot") {
		t.Fatalf("windows: %q", won)
	}
	in := byID(t, "install")
	_, s, _ = in.ScriptFor("apt")
	got, err := in.Render(s, map[string]any{"包名": "htop fail2ban;rm -rf /"}, false)
	if err != nil || got != "DEBIAN_FRONTEND=noninteractive apt-get install -y htop 'fail2ban;rm' -rf /" {
		t.Fatalf("install: %q %v", got, err)
	}
	if _, err := in.Render(s, map[string]any{"包名": " "}, false); err == nil {
		t.Fatal("required param accepted empty")
	}
}

func TestBuiltinRiskMatchesRules(t *testing.T) {
	// A template's declared risk must not be lower than what the rules say about its rendered script,
	// so the assistant can never run a "low" template that the rules consider dangerous.
	rules, _ := risk.Default()
	all, _ := Builtin()
	for _, tp := range all {
		declared, err := risk.ParseLevel(tp.Risk)
		if err != nil {
			t.Fatalf("%s: %v", tp.ID, err)
		}
		for fam, s := range tp.Scripts {
			vals := map[string]any{}
			for _, p := range tp.Params {
				if p.Default == nil {
					vals[p.Name] = "x"
				}
			}
			r, err := tp.Render(s, vals, fam == "windows")
			if err != nil {
				t.Fatalf("%s/%s: %v", tp.ID, fam, err)
			}
			if got := rules.Classify(r); got > declared {
				t.Errorf("%s/%s declared %s but rules say %s:\n%s", tp.ID, fam, declared, got, r)
			}
		}
	}
}
