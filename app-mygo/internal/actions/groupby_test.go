package actions

import (
	"context"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/groupby"
	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// group.list counts the servers by group (the default), by country or by provider; servers without a country or a
// provider come last as the unset category.
func TestGroupListBy(t *testing.T) {
	i18n.Set(i18n.ZH)
	e, _, _ := testEnv(t)
	ctx := context.Background()
	for _, p := range []struct{ id, cc, prov string }{{"web-1", "jp", "Vultr"}, {"db-1", "", ""}} {
		sv, _ := e.Core.Server(p.id)
		sv.Country, sv.Provider = p.cc, p.prov
		if err := e.Core.Store.SaveServer(ctx, sv); err != nil {
			t.Fatal(err)
		}
	}
	list := func(by string) []groupCount {
		return mustCall(t, e, "group.list", `{"by":"`+by+`"}`).Data.([]groupCount)
	}
	g := list("group")
	if len(g) != 2 || g[0].Name != "生产" || g[0].Hosts != 1 || g[0].Online != 0 {
		t.Fatalf("by group %+v", g)
	}
	c := list("country")
	if len(c) != 2 || c[0].Name != "JP" || c[0].Label != "日本 JP" || c[0].Hosts != 1 || !c[1].Unset || c[1].Label != "未设置" {
		t.Fatalf("by country %+v", c)
	}
	p := list("provider")
	if len(p) != 2 || p[0].Name != "Vultr" || p[0].Label != "" || !p[1].Unset || p[1].Hosts != 1 {
		t.Fatalf("by provider %+v", p)
	}
	if n := list("none"); len(n) != 1 || n[0].Hosts != 2 || n[0].Label != "全部" || n[0].Unset {
		t.Fatalf("by none %+v", n)
	}
	if _, err := call(t, e, "group.list", `{"by":"city"}`); err == nil {
		t.Fatal("an unknown way was accepted")
	}

	// The way of grouping is a setting the assistant may change.
	mustCall(t, e, "settings.set", `{"key":"`+groupby.SettingKey+`","value":"country"}`)
	if v := e.Core.Store.Setting(ctx, groupby.SettingKey, ""); v != "country" {
		t.Fatalf("setting %q", v)
	}
	if _, err := call(t, e, "settings.set", `{"key":"`+groupby.SettingKey+`","value":"city"}`); err == nil {
		t.Fatal("an unknown value was stored")
	}
}

func TestGroupByCategories(t *testing.T) {
	i18n.Set(i18n.ZH)
	if n := groupby.CountryName("us"); n != "美国" {
		t.Fatalf("US is %q", n)
	}
	if n := groupby.CountryName("ZZ"); n != "ZZ" {
		t.Fatalf("an unknown code is %q", n)
	}
	if groupby.Parse("Provider") != groupby.Provider || groupby.Parse("x") != groupby.Group {
		t.Fatal("parse")
	}
	i18n.Set(i18n.EN)
	defer i18n.Set(i18n.ZH)
	if n := groupby.CountryName("JP"); n != "Japan" {
		t.Fatalf("JP in English is %q", n)
	}
}
