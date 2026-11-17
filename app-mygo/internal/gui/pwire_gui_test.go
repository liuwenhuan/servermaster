package gui

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/plugin/mgr"
)

// The plug-in pages on the real manager, end to end through the interface: the settings backend, the registry of the
// app, the card of a plug-in the assistant wrote, and the backup. The network is a local HTTPS service.

const (
	pwireTok = "cfut_PWIRE_GUI_secret_token_ZZZ9"
	pwireKey = "pwire-gui-demo-key-SECRET-7777"
)

type pwireFake struct {
	mu    sync.Mutex
	auths []string
}

func (f *pwireFake) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auths...)
}

// pwireApp is an app with the real plug-in manager on a private plug-in folder and the fake service.
func pwireApp(t *testing.T, f *pwireFake) (*App, pluginBackend) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	a := fixture(t)
	fn, nopt := plugin.NewFakeNet(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/tokens/verify") {
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"x","status":"active"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"z1","name":"example.com","status":"active"}],"result_info":{"total_pages":1}}`))
	}))
	t.Cleanup(fn.Close)
	dir := t.TempDir()
	a.pg.opt = func(o *mgr.Options) { o.Dir, o.Net = dir, nopt }
	a.EnablePlugins()
	a.pg.sync = true
	b := a.plugAPI()
	if b == nil {
		t.Fatal("no plug-in backend")
	}
	return a, b
}

func pwireDemoYAML(id string) map[string]string {
	return map[string]string{
		"plugin.yaml": `api: 1
id: ` + id + `
name: Gui demo
version: 1.0.0
description: 备份往返用的小插件
profiles: multiple
permissions:
  network: [api.pwire.test]
  secrets: [api_key]
settings:
  - { key: api_key, label: 密钥, type: secret, required: true }
  - { key: region, label: 区域, type: string, default: eu }
auth:
  - { host: api.pwire.test, header: X-Key, value: "{{secret.api_key}}" }
actions:
  - name: whoami
    summary: Who am I.
    describe: 查看身份
    risk: low
    steps:
      - id: r
        request: { url: "https://api.pwire.test/who" }
    result: { from: steps.r, fields: [name] }
`,
		"README.md": "# demo\n",
	}
}

func TestPwireGUISettingsToActionsToAssistantCardToBackup(t *testing.T) {
	f := &pwireFake{}
	a, b := pwireApp(t, f)
	ctx := context.Background()

	// 设置页：令牌只进钥匙串 → 测试连接 → 启用
	if err := b.PluginSaveSettings("cloudflare", "default", map[string]string{}, map[string]string{"api_token": pwireTok}, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Secrets.Get("plugin:cloudflare:default:api_token"); err != nil || string(got) != pwireTok {
		t.Fatalf("token not in the keychain: %v", err)
	}
	if r := b.PluginTest("cloudflare", "default"); !r.OK || strings.Contains(r.Message, pwireTok) {
		t.Fatalf("test connection: %+v", r)
	}
	if err := b.PluginSetEnabled("cloudflare", true, pguiAck{}); err != nil {
		t.Fatal(err)
	}
	reg := a.actionRegistry()
	if _, ok := reg.Get("cloudflare.zones"); !ok {
		t.Fatal("enabled in the settings, no action in the registry")
	}
	// 助手 / 外部入口走同一个注册表：读直接执行，认证头已注入
	c := actions.Caller{Source: "assistant"}
	if _, err := reg.Call(ctx, c, "cloudflare.zones", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if l := f.seen(); len(l) == 0 || l[len(l)-1] != "Bearer "+pwireTok {
		t.Fatalf("auth header not injected: %v", l)
	}
	// MCP / CLI 默认关闭，全局开关 + 插件开关都开才放行（设置页的开关走同一个管理器）
	ext := actions.Caller{Source: "mcp", Auto: func(actions.Request) bool { return true }}
	if _, err := reg.Call(ctx, ext, "cloudflare.zones", json.RawMessage(`{}`)); err == nil {
		t.Fatal("MCP reached a plugin that is not open")
	}
	if err := b.PluginSetGlobalExpose("mcp", true); err != nil {
		t.Fatal(err)
	}
	if err := b.PluginSetExpose("cloudflare", "mcp", true, pguiAck{}); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Call(ctx, ext, "cloudflare.zones", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("open MCP call: %v", err)
	}
	cli := actions.Caller{Source: "cli", Auto: func(actions.Request) bool { return true }}
	if _, err := reg.Call(ctx, cli, "cloudflare.zones", json.RawMessage(`{}`)); err == nil {
		t.Fatal("the command line is closed but was served")
	}
	evj, _ := json.Marshal(a.extS().log)
	if strings.Contains(string(evj), pwireTok) {
		t.Fatal("the token is in the audit trail")
	}

	// 助手写了一个插件：确认卡 → 用户确认 → 已安装待启用（助手不能启用）
	tt, _ := pgAssistant(t, a)
	files := pwireDemoYAML("guidemo")
	done := make(chan error, 1)
	go func() { done <- a.PluginDraftSubmitted(ctx, actions.PluginDraft{Files: files, ID: "guidemo"}) }()
	pumpUntil(t, a, tt, "the card", func() bool {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("submit: %v", err)
			}
			return true
		default:
			return false
		}
	})
	settle(tt)
	pgWant(t, tt, "插件已编写完成", "AI 助手生成", "Gui demo", "api.pwire.test", "确认导入")
	for _, in := range b.PluginList() {
		if in.ID == "guidemo" {
			t.Fatal("installed before the user confirmed")
		}
	}
	pgClick(t, tt, "确认导入")
	var got *pguiInfo
	for _, in := range b.PluginList() {
		in := in
		if in.ID == "guidemo" {
			got = &in
		}
	}
	if got == nil || got.Enabled || got.Source != pguiSrcAI {
		t.Fatalf("after the user's confirmation: %+v", got)
	}
	if _, ok := reg.Get("guidemo.whoami"); ok {
		t.Fatal("an imported plugin is on")
	}

	// 备份：加密导出带插件与密钥，另一台机器选择性恢复
	if err := b.PluginSaveSettings("guidemo", "default", map[string]string{"region": "ap-gui-q"}, map[string]string{"api_key": pwireKey}, nil); err != nil {
		t.Fatal(err)
	}
	sealed, err := b.PluginBackupExport(pguiBackupOpts{Plugins: true, Commands: true, Secrets: true}, "pw-long-enough-gui")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), pwireKey) || strings.Contains(string(sealed), "ap-gui-q") {
		t.Fatal("the encrypted backup is readable")
	}
	noSec, err := b.PluginBackupExport(pguiBackupOpts{Plugins: true, Commands: true}, "pw-long-enough-gui")
	if err != nil {
		t.Fatal(err)
	}

	a2, b2 := pwireApp(t, &pwireFake{})
	if _, err := b2.PluginBackupPreview(sealed, "wrong-password"); err == nil {
		t.Fatal("a wrong password opened the backup")
	}
	pv, err := b2.PluginBackupPreview(sealed, "pw-long-enough-gui")
	if err != nil {
		t.Fatal(err)
	}
	// the official plugin the user configured is offered too, as configuration only
	var gd *pguiBackupPlugin
	for i, p := range pv.Plugins {
		if p.ID == "guidemo" {
			gd = &pv.Plugins[i]
		} else if p.ID != "cloudflare" || !p.ConfigOnly {
			t.Fatalf("unexpected plugin in the preview: %+v", p)
		}
	}
	if gd == nil || !gd.HasSecrets || !gd.HasConfig {
		t.Fatalf("preview: %+v", pv.Plugins)
	}
	if _, err := b2.PluginBackupApply(sealed, "pw-long-enough-gui", pguiBackupSel{Plugins: map[string]pguiBackupPick{"guidemo": {Restore: true, Config: true}}}); err != nil {
		t.Fatal(err)
	}
	v, err := b2.PluginSettings("guidemo", "default")
	if err != nil || v.Values["region"] != "ap-gui-q" || !v.SecretSet["api_key"] {
		t.Fatalf("restored configuration: %+v %v", v, err)
	}
	if got, _ := a2.Secrets.Get("plugin:guidemo:default:api_key"); string(got) != pwireKey {
		t.Fatal("the secret did not reach the keychain of the other machine")
	}
	for _, in := range b2.PluginList() {
		if in.ID == "guidemo" && in.Enabled {
			t.Fatal("a restored plugin is on")
		}
	}
	// 没勾密钥的导出：配置回来，密钥不回来
	a3, b3 := pwireApp(t, &pwireFake{})
	if _, err := b3.PluginBackupApply(noSec, "pw-long-enough-gui", pguiBackupSel{Plugins: map[string]pguiBackupPick{"guidemo": {Restore: true, Config: true}}}); err != nil {
		t.Fatal(err)
	}
	if v, _ := b3.PluginSettings("guidemo", "default"); v.SecretSet["api_key"] {
		t.Fatal("a secret came out of an export that left them out")
	}
	if got, err := a3.Secrets.Get("plugin:guidemo:default:api_key"); err == nil && len(got) > 0 {
		t.Fatal("secret in the keychain")
	}
}

// The risk confirmation is checked by the backend, not only by the disabled button of the interface.
func TestPwireGUIRiskConfirmationNeedsTickAndHash(t *testing.T) {
	a, b := pwireApp(t, &pwireFake{})
	ctx := context.Background()
	_ = ctx
	files := pwireDemoYAML("riskdemo")
	files["plugin.yaml"] = strings.Replace(files["plugin.yaml"], "profiles: multiple", "profiles: single\nruntime: process\nthird_party_code: false", 1)
	files["plugin.yaml"] = strings.Replace(files["plugin.yaml"], "permissions:\n", "permissions:\n  process: true\n", 1)
	files["plugin.yaml"] = strings.Replace(files["plugin.yaml"], "    steps:\n      - id: r\n        request: { url: \"https://api.pwire.test/who\" }\n    result: { from: steps.r, fields: [name] }\n",
		"    run: process\n    process:\n      command:\n        default: [python3, run.py]\n", 1)
	files["plugin.yaml"] = strings.Replace(files["plugin.yaml"], "risk: low", "risk: medium", 1)
	files["run.py"] = "#!/usr/bin/env python3\nprint('{\"ok\":true,\"result\":{}}')\n"
	pv, err := b.PluginReviewDraft(files)
	if err != nil {
		t.Fatal(err)
	}
	if !pv.Dangerous || pv.Hash == "" {
		t.Fatalf("review of code: %+v", pv)
	}
	if _, err := b.PluginInstallDraft(files, pguiAck{Hash: pv.Hash}); err == nil || !strings.Contains(err.Error(), "风险") {
		t.Fatalf("installed without the tick (or wrong error): %v", err)
	}
	if _, err := b.PluginInstallDraft(files, pguiAck{Risk: true, Hash: "0000"}); err == nil {
		t.Fatal("installed with a hash that is not the draft's")
	}
	changed := map[string]string{}
	for k, v := range files {
		changed[k] = v
	}
	changed["run.py"] += "# changed after the card was shown\n"
	if _, err := b.PluginInstallDraft(changed, pguiAck{Risk: true, Hash: pv.Hash}); err == nil {
		t.Fatal("a draft with other content than the one shown was installed")
	}
	for _, in := range b.PluginList() {
		if in.ID == "riskdemo" {
			t.Fatal("something was installed by a refused confirmation")
		}
	}
	in, err := b.PluginInstallDraft(files, pguiAck{Risk: true, Hash: pv.Hash})
	if err != nil || in.Enabled || in.Hash != pv.Hash {
		t.Fatalf("confirmed: %+v %v", in, err)
	}
	// enabling and opening: the backend refuses without the tick as well
	if err := b.PluginSetEnabled("riskdemo", true, pguiAck{Hash: in.Hash}); err == nil {
		t.Fatal("enabled without the tick")
	}
	if err := b.PluginSetExpose("riskdemo", "mcp", true, pguiAck{Hash: in.Hash}); err == nil {
		t.Fatal("opened to MCP without the tick")
	}
	_ = a
}
