package core

import (
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// The confirmation of the automatic tmux install is in English and, in another interface language, in that language
// after it; in English it is once. Its texts hold nothing the script would strip.
func TestKeepInstallPromptLanguages(t *testing.T) {
	defer i18n.Set(i18n.ZH)
	i18n.Set(i18n.ZH)
	p := keepInstallPrompt()
	if len(p.Ask) != 4 || !strings.Contains(p.Ask[0], "tmux is not installed") || !strings.Contains(p.Ask[1], "only after you confirm") ||
		!strings.Contains(p.Ask[2], "没有 tmux") || !strings.Contains(p.Ask[3], "确认后才会安装") {
		t.Fatalf("Chinese interface, Ask: %q", p.Ask)
	}
	if p.Question != "Install tmux now? / 现在安装 tmux 吗？" {
		t.Fatalf("Question %q", p.Question)
	}
	if !strings.HasPrefix(p.Installing, "[ServerMaster] Installing tmux") || !strings.Contains(p.Installing, " / [ServerMaster] 正在安装") ||
		!strings.Contains(p.Declined, "skipped") || !strings.Contains(p.Declined, "已跳过") {
		t.Fatalf("Installing %q, Declined %q", p.Installing, p.Declined)
	}
	for _, l := range append([]string{p.Question, p.Installing, p.Declined}, p.Ask...) {
		if strings.ContainsAny(l, "'\"`$\\%\r\n") {
			t.Errorf("%q holds a character the script strips", l)
		}
	}

	i18n.Set(i18n.EN)
	p = keepInstallPrompt()
	if len(p.Ask) != 2 || p.Question != "Install tmux now?" || strings.Contains(p.Installing, "/") || strings.Contains(p.Declined, "已") {
		t.Fatalf("English interface: %+v", p)
	}
	for _, l := range p.Ask {
		if strings.ContainsAny(l, "「」") || strings.Contains(l, "断线") {
			t.Errorf("Chinese in the English prompt: %q", l)
		}
	}
}
