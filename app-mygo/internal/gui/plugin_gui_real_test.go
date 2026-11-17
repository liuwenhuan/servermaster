package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The adapter of the real manager: the built-in Cloudflare plug-in is listed, its form and profiles work.
func TestPluginRealManagerAdapter(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	a := fixture(t)
	a.EnablePlugins()
	a.pg.sync = true
	b := a.plugAPI()
	if b == nil {
		t.Fatal("no backend")
	}
	var cf *pguiInfo
	for _, in := range b.PluginList() {
		in := in
		if in.ID == "cloudflare" {
			cf = &in
		}
	}
	if cf == nil || cf.Source != pguiSrcBuiltin || cf.Configured || cf.Enabled {
		t.Fatalf("cloudflare in list: %+v", cf)
	}
	d, err := b.PluginDetail("cloudflare")
	if err != nil || len(d.Fields) == 0 || len(d.Actions) == 0 || d.Help == "" {
		t.Fatalf("detail: %v %+v", err, d)
	}
	if err := b.PluginAddProfile("cloudflare", "work"); err != nil {
		t.Fatal(err)
	}
	if err := b.PluginSaveSettings("cloudflare", "work", map[string]string{}, map[string]string{"api_token": "tok-123456789"}, nil); err != nil {
		t.Fatal(err)
	}
	v, _ := b.PluginSettings("cloudflare", "work")
	if !v.SecretSet["api_token"] {
		t.Fatalf("secret not reported as saved: %+v", v)
	}
	a.openSettings("插件")
	tt := ui.NewTester(a.View, 1100, 800)
	settle(tt)
	pgWant(t, tt, "Cloudflare", "官方")
	pgClick(t, tt, "Cloudflare")
	pgWant(t, tt, "配置档", "work")
	shot(t, tt, "plugins-real-detail")
}
