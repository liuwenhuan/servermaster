package actions

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func bsRegistry(env *Env) *Registry {
	var all []Action
	all = append(all, billingActions()...)
	all = append(all, trafficActions()...)
	all = append(all, settingsActions()...)
	return New(env, all...)
}

func bsCall(t *testing.T, r *Registry, name, args string) (map[string]any, error) {
	t.Helper()
	asked := 0
	res, err := r.Call(context.Background(), approveAll(&asked), name, json.RawMessage(args))
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res.Data)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, nil
}

func TestBillingSetGetReportRoundTrip(t *testing.T) {
	env, host, _ := testEnv(t)
	r := bsRegistry(env)

	if m, err := bsCall(t, r, "billing.get", `{"server":"web-1"}`); err != nil || m["configured"] != false {
		t.Fatalf("empty get: %v %v", m, err)
	}
	m, err := bsCall(t, r, "billing.set", `{"server":"WEB-1","price":5,"currency":"usd","cycle_months":1,"next_due":"2030/12/20","auto_renew":false,"remind_days":"1,7,3","traffic_quota_gb":1000,"traffic_mode":"out","billing_day":5}`)
	if err != nil {
		t.Fatal(err)
	}
	if m["next_due"] != "2030-12-20" || m["currency"] != "USD" || m["traffic_quota_gb"] != float64(1000) || m["billing_day"] != float64(5) {
		t.Errorf("set result %v", m)
	}
	if host.Reloads == 0 {
		t.Error("Host.Reload not called")
	}
	// partial update keeps the rest
	if _, err := bsCall(t, r, "billing.set", `{"server":"web-1","price":7.5,"next_due":"20311231"}`); err != nil {
		t.Fatal(err)
	}
	m, err = bsCall(t, r, "billing.get", `{"server":"web-1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if m["price"] != 7.5 || m["next_due"] != "2031-12-31" || m["currency"] != "USD" || m["traffic_mode"] != "out" || m["cycle_months"] != float64(1) {
		t.Errorf("partial update lost fields: %v", m)
	}
	if rd, _ := m["remind_days"].([]any); len(rd) != 3 || rd[0] != float64(7) {
		t.Errorf("remind_days %v", m["remind_days"])
	}
	// clearing the date, bad date, bad mode
	if m, err = bsCall(t, r, "billing.set", `{"server":"web-1","next_due":""}`); err != nil || m["next_due"] != "" {
		t.Errorf("clear due: %v %v", m, err)
	}
	if _, err := bsCall(t, r, "billing.set", `{"server":"web-1","next_due":"someday"}`); err == nil {
		t.Error("bad date accepted")
	}
	if _, err := bsCall(t, r, "billing.set", `{"server":"web-1","traffic_mode":"x"}`); err == nil {
		t.Error("bad mode accepted")
	}
	if _, err := bsCall(t, r, "billing.set", `{"server":"nope","price":1}`); err == nil {
		t.Error("unknown server accepted")
	}

	// report with a rate
	if _, err := bsCall(t, r, "billing.set", `{"server":"web-1","next_due":"2030-12-20"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := bsCall(t, r, "billing.set", `{"server":"db-1","price":12,"currency":"CNY","cycle_months":12,"next_due":"2030-06-01"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := bsCall(t, r, "billing.config_set", `{"base":"cny","rates":{"usd":7}}`); err != nil {
		t.Fatal(err)
	}
	rep, err := bsCall(t, r, "billing.report", ``)
	if err != nil {
		t.Fatal(err)
	}
	// 7.5 USD/month * 7 = 52.5, plus 12/12 = 1
	if rep["base"] != "CNY" || rep["monthly_total"] != 53.5 {
		t.Errorf("report %v", rep)
	}
	if rows, _ := rep["rows"].([]any); len(rows) != 2 {
		t.Errorf("rows %v", rep["rows"])
	}

	if _, err := bsCall(t, r, "billing.delete", `{"server":"db-1"}`); err != nil {
		t.Fatal(err)
	}
	if m, _ := bsCall(t, r, "billing.get", `{"server":"db-1"}`); m["configured"] != false {
		t.Errorf("not deleted: %v", m)
	}
}

func TestBillingConfig(t *testing.T) {
	env, host, _ := testEnv(t)
	r := bsRegistry(env)
	m, err := bsCall(t, r, "billing.config_set", `{"base":"usd","rates":{"cny":0.14,"eur":1.1},"remind_days":"3,14"}`)
	if err != nil {
		t.Fatal(err)
	}
	if m["base"] != "USD" || host.Settings == 0 {
		t.Errorf("config %v settings-reloads %d", m, host.Settings)
	}
	if rd, _ := m["remind_days"].([]any); len(rd) != 2 || rd[0] != float64(14) {
		t.Errorf("remind %v", m["remind_days"])
	}
	// a rate of 0 removes, others stay
	if _, err := bsCall(t, r, "billing.config_set", `{"rates":{"eur":0}}`); err != nil {
		t.Fatal(err)
	}
	m, _ = bsCall(t, r, "billing.config_get", ``)
	rates, _ := m["rates"].(map[string]any)
	if _, has := rates["EUR"]; has || rates["CNY"] != 0.14 {
		t.Errorf("rates %v", rates)
	}
	if _, err := bsCall(t, r, "billing.config_set", `{"rates":{"eur":-1}}`); err == nil {
		t.Error("negative rate accepted")
	}
	if _, err := bsCall(t, r, "billing.config_set", `{"remind_days":"x"}`); err == nil {
		t.Error("bad remind days accepted")
	}
}

func TestBillingRisks(t *testing.T) {
	env, _, _ := testEnv(t)
	r := bsRegistry(env)
	want := map[string]int{"billing.get": 0, "billing.report": 0, "billing.config_get": 0, "billing.set": 1, "billing.config_set": 1, "billing.delete": 2,
		"traffic.status": 0, "traffic.calibrate": 1, "traffic.tiers_set": 1, "settings.list": 0, "settings.set": 1}
	for n, lv := range want {
		a, ok := r.Get(n)
		if !ok {
			t.Fatalf("%s missing", n)
		}
		if int(a.Level(Args{})) != lv {
			t.Errorf("%s risk %v", n, a.Level(Args{}))
		}
	}
}

func TestTrafficCalibrateStatusTiers(t *testing.T) {
	env, _, _ := testEnv(t)
	r := bsRegistry(env)
	if _, err := bsCall(t, r, "billing.set", `{"server":"web-1","price":1,"currency":"CNY","traffic_quota_gb":100}`); err != nil {
		t.Fatal(err)
	}
	m, err := bsCall(t, r, "traffic.calibrate", `{"server":"web-1","used_gb":25.5}`)
	if err != nil {
		t.Fatal(err)
	}
	if m["used_bytes"] != 25.5e9 || m["percent"] != float64(25) || m["source"] != "manual" {
		t.Errorf("calibrate %v", m)
	}
	if _, err := bsCall(t, r, "traffic.calibrate", `{"server":"web-1","used_gb":-1}`); err == nil {
		t.Error("negative accepted")
	}
	m, err = bsCall(t, r, "traffic.status", `{"server":"web-1"}`)
	if err != nil || m["used_bytes"] != 25.5e9 {
		t.Errorf("status %v %v", m, err)
	}
	m, err = bsCall(t, r, "traffic.status", ``)
	if err != nil {
		t.Fatal(err)
	}
	if l, _ := m["servers"].([]any); len(l) != 1 {
		t.Errorf("all %v", m)
	}

	m, _ = bsCall(t, r, "traffic.tiers_get", ``)
	if l, _ := m["tiers"].([]any); len(l) != 2 || l[0] != float64(80) {
		t.Errorf("default tiers %v", m)
	}
	m, err = bsCall(t, r, "traffic.tiers_set", `{"tiers":["95","50","50"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if l, _ := m["tiers"].([]any); len(l) != 2 || l[0] != float64(50) || l[1] != float64(95) {
		t.Errorf("tiers %v", m)
	}
	for _, bad := range []string{`{"tiers":[]}`, `{"tiers":["0"]}`, `{"tiers":["201"]}`, `{"tiers":["a"]}`} {
		if _, err := bsCall(t, r, "traffic.tiers_set", bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestSettingsListGetSet(t *testing.T) {
	env, host, _ := testEnv(t)
	RegisterSetting(Setting{Key: "test.secret_key", Label: "密钥", Desc: "secret", Type: String, Sensitive: true, AIWritable: true})
	RegisterSetting(Setting{Key: "test.locked", Label: "锁", Desc: "locked", Type: Bool, Default: "false"})
	t.Cleanup(func() { delete(registeredSettings, "test.secret_key"); delete(registeredSettings, "test.locked") })
	r := bsRegistry(env)

	m, err := bsCall(t, r, "settings.list", ``)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, x := range m["settings"].([]any) {
		seen[x.(map[string]any)["key"].(string)] = true
	}
	if !seen["ui.theme"] || !seen["monitor.th_cpu"] || seen["test.secret_key"] {
		t.Errorf("list: %v", seen)
	}
	if _, err := bsCall(t, r, "settings.get", `{"key":"test.secret_key"}`); err == nil {
		t.Error("sensitive setting shown")
	}
	if m, err = bsCall(t, r, "settings.get", `{"key":"ui.theme"}`); err != nil || m["value"] != "system" {
		t.Errorf("get %v %v", m, err)
	}

	before := host.Settings
	if m, err = bsCall(t, r, "settings.set", `{"key":"ui.theme","value":"dark"}`); err != nil || m["value"] != "dark" {
		t.Fatalf("set %v %v", m, err)
	}
	if host.Settings != before+1 {
		t.Errorf("ReloadSettings calls %d", host.Settings-before)
	}
	if v := env.Core.Store.Setting(context.Background(), "ui.theme", ""); v != "dark" {
		t.Errorf("stored %q", v)
	}
	// normalisation
	if m, err = bsCall(t, r, "settings.set", `{"key":"monitor.th_cpu","value":" 85.0 "}`); err != nil || m["value"] != "85" {
		t.Errorf("number %v %v", m, err)
	}

	for _, c := range []struct{ key, val string }{
		{"ui.theme", "purple"}, {"monitor.th_cpu", "abc"}, {"monitor.th_cpu", "101"}, {"monitor.th_cpu", "0"},
		{"monitor.poll_sec", "2"}, {"monitor.poll_sec", "30.5"}, {"nope.key", "1"}, {"ui.group_order", "[]"},
	} {
		if _, err := bsCall(t, r, "settings.set", `{"key":"`+c.key+`","value":"`+c.val+`"}`); err == nil {
			t.Errorf("%s=%s accepted", c.key, c.val)
		}
	}
	// refuses what the AI must not write, and does not store it
	before = host.Settings
	if _, err := bsCall(t, r, "settings.set", `{"key":"test.locked","value":"true"}`); err == nil || !strings.Contains(err.Error(), "cannot be changed") {
		t.Errorf("AIWritable=false: %v", err)
	}
	if _, err := bsCall(t, r, "settings.set", `{"key":"assistant.max_steps","value":"100"}`); err == nil {
		t.Error("assistant.max_steps writable by the assistant")
	}
	if v := env.Core.Store.Setting(context.Background(), "test.locked", "unset"); v != "unset" || host.Settings != before {
		t.Errorf("locked setting was stored or reloaded: %q", v)
	}

	// risk
	a, _ := r.Get("settings.set")
	if a.Level(Args{"key": "ui.theme"}) != 1 || a.Level(Args{"key": "tests.speed_url"}) != 2 || a.Level(Args{"key": "test.secret_key"}) != 2 {
		t.Error("settings.set risk levels")
	}
}

func TestRegisteredSettingsAreSane(t *testing.T) {
	for _, s := range Settings() {
		if strings.HasPrefix(s.Key, "test.") && s.Key != "test.latency_count" {
			continue // fixtures of other tests
		}
		if s.Label == "" || s.Desc == "" {
			t.Errorf("%s: label and description are required", s.Key)
		}
		if _, dup := NotOpen[s.Key]; dup {
			t.Errorf("%s is both a setting and not-open", s.Key)
		}
		if s.Default != "" {
			if _, err := bsCheckValue(s, s.Default); err != nil {
				t.Errorf("%s: its default is invalid: %v", s.Key, err)
			}
		}
	}
	for k, why := range NotOpen {
		if strings.TrimSpace(why) == "" {
			t.Errorf("%s: not-open without a reason", k)
		}
	}
}

var settingKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`)

// Every key the code stores in the setting table is either a registered setting or listed as not open, so a new
// setting cannot be added to the app without deciding what the assistant may do with it.
func TestEverySettingKeyIsClassified(t *testing.T) {
	root := ".."
	fset := token.NewFileSet()
	var files []*ast.File
	var paths []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return err
		}
		files, paths = append(files, f), append(paths, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// every string constant of the program by name (a name may exist in several packages: all values count)
	consts := map[string][]string{}
	keyConsts := map[string]string{} // constants that look like setting keys and are named like one: key…, Key…
	for i, f := range files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, sp := range gd.Specs {
				vs := sp.(*ast.ValueSpec)
				for j, name := range vs.Names {
					if j >= len(vs.Values) {
						continue
					}
					lit, ok := vs.Values[j].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					s, _ := strconv.Unquote(lit.Value)
					consts[name.Name] = append(consts[name.Name], s)
					if (strings.HasPrefix(name.Name, "key") || strings.HasPrefix(name.Name, "Key")) && settingKeyRe.MatchString(s) {
						keyConsts[s] = paths[i] + ": " + name.Name
					}
				}
			}
		}
	}

	used := map[string]string{}
	for k, w := range keyConsts {
		used[k] = w
	}
	// functions that take a setting key as an argument: name -> index of the key
	keyArg := map[string]int{"Setting": 1, "SetSetting": 1, "setting": 0, "saveSetting": 0, "settingFloat": 0, "settingList": 0, "saveList": 0}
	for i, f := range files {
		if strings.Contains(filepath.ToSlash(paths[i]), "/actions/") {
			continue // this package declares the classification
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := ""
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				name = fn.Name
			case *ast.SelectorExpr:
				name = fn.Sel.Name
			}
			idx, ok := keyArg[name]
			if !ok || idx >= len(call.Args) {
				return true
			}
			var vals []string
			switch x := call.Args[idx].(type) {
			case *ast.BasicLit:
				if x.Kind == token.STRING {
					s, _ := strconv.Unquote(x.Value)
					vals = append(vals, s)
				}
			case *ast.Ident:
				vals = consts[x.Name]
			case *ast.SelectorExpr:
				vals = consts[x.Sel.Name]
			}
			for _, v := range vals {
				if settingKeyRe.MatchString(v) {
					used[v] = paths[i]
				}
			}
			return true
		})
	}
	if len(used) < 15 {
		t.Fatalf("only %d setting keys found in the source: the scan is broken", len(used))
	}
	var missing []string
	for k, where := range used {
		_, reg := SettingByKey(k)
		_, not := NotOpen[k]
		if !reg && !not {
			missing = append(missing, k+" ("+where+")")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("setting keys that are neither registered (RegisterSetting) nor not-open (RegisterNotOpen):\n  %s", strings.Join(missing, "\n  "))
	}
}
