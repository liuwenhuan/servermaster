package actions

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/vpsmaster/app-mygo/docs"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// impRig is an environment where an "assistant" caller has attachments.
type impRig struct {
	t     *testing.T
	env   *Env
	host  *fakeHost
	sec   *core.MemSecrets
	set   *files.Set
	reg   *Registry
	dir   string
	asked []Request
}

func newImpRig(t *testing.T) *impRig {
	t.Helper()
	env, host, sec := testEnv(t)
	return &impRig{t: t, env: env, host: host, sec: sec, set: files.NewSet(files.DefaultLimits()), reg: Default(env), dir: t.TempDir()}
}

// write puts a file in the rig's folder and returns its path.
func (r *impRig) write(name string, data []byte) string {
	r.t.Helper()
	p := filepath.Join(r.dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		r.t.Fatal(err)
	}
	return p
}

// attach adds a file to the conversation and returns its id.
func (r *impRig) attach(name string, data []byte) string {
	r.t.Helper()
	added, errs := r.set.Add(r.write(name, data))
	if len(errs) > 0 || len(added) != 1 {
		r.t.Fatalf("attach %s: %v", name, errs)
	}
	return added[0].ID
}

func (r *impRig) assistant() Caller {
	return Caller{Source: "assistant", Files: factResolver{r.set}, Approve: func(_ context.Context, q Request) error {
		r.asked = append(r.asked, q)
		return nil
	}}
}

func (r *impRig) call(c Caller, name string, args map[string]any) (Result, error) {
	b, _ := json.Marshal(args)
	return r.reg.Call(context.Background(), c, name, b)
}

func (r *impRig) must(c Caller, name string, args map[string]any) Result {
	r.t.Helper()
	res, err := r.call(c, name, args)
	if err != nil {
		r.t.Fatalf("%s %v: %v", name, args, err)
	}
	return res
}

func (r *impRig) lastAsk() Request {
	r.t.Helper()
	if len(r.asked) == 0 {
		r.t.Fatal("the user was not asked")
	}
	return r.asked[len(r.asked)-1]
}

func jsonOf(v any) string { b, _ := json.Marshal(v); return string(b) }

// ---- tables

func TestImpTableFormats(t *testing.T) {
	gbk, _ := simplifiedchinese.GBK.NewEncoder().String("名称,地址\n甲,192.0.2.1\n")
	u16 := utf16.Encode([]rune("name\thost\r\na\t192.0.2.2\r\n"))
	u16b := []byte{0xFF, 0xFE}
	for _, u := range u16 {
		u16b = append(u16b, byte(u), byte(u>>8))
	}
	cases := []struct {
		name, file string
		data       []byte
		header     []string
		rows       int
		first      []string
	}{
		{"bom crlf semicolon quotes blank", "a.csv", []byte("\ufeffname;host;note\r\n\r\n\"a;b\";192.0.2.1;\"say \"\"hi\"\"\"\r\n\r\nc;192.0.2.2;\r\n"), []string{"name", "host", "note"}, 2, []string{"a;b", "192.0.2.1", `say "hi"`}},
		{"tab", "a.tsv", []byte("name\thost\nx\t192.0.2.3\n"), []string{"name", "host"}, 1, []string{"x", "192.0.2.3"}},
		{"pipe and comment", "a.csv", []byte("# exported\nname|host\nx|192.0.2.3\n"), []string{"name", "host"}, 1, []string{"x", "192.0.2.3"}},
		{"gbk", "a.csv", []byte(gbk), []string{"名称", "地址"}, 1, []string{"甲", "192.0.2.1"}},
		{"utf16", "a.csv", u16b, []string{"name", "host"}, 1, []string{"a", "192.0.2.2"}},
		{"json list", "a.json", []byte(`[{"name":"j1","host":"192.0.2.4","port":2200},{"name":"j2","host":"192.0.2.5"}]`), []string{"name", "host", "port"}, 2, []string{"j1", "192.0.2.4", "2200"}},
		{"json wrapped", "a.json", []byte(`{"servers":[{"alias":"w","ip":"192.0.2.6"}]}`), []string{"alias", "ip"}, 1, []string{"w", "192.0.2.6"}},
		{"json map of objects", "a.json", []byte(`{"m1":{"host":"192.0.2.7"},"m2":"192.0.2.8"}`), []string{"name", "host"}, 2, []string{"m1", "192.0.2.7"}},
		{"yaml nested", "a.yaml", []byte("hosts:\n  - name: y\n    ip: 192.0.2.9\n    ssh:\n      port: 2201\n"), []string{"name", "ip", "ssh.port"}, 1, []string{"y", "192.0.2.9", "2201"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tb, err := parseImpTable(c.file, c.data)
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(tb.Header) != fmt.Sprint(c.header) || len(tb.Rows) != c.rows || fmt.Sprint(tb.Rows[0].Cells) != fmt.Sprint(c.first) {
				t.Fatalf("got header %q rows %d first %q", tb.Header, len(tb.Rows), tb.Rows[0].Cells)
			}
		})
	}
	for name, data := range map[string][]byte{"empty": {}, "blank": []byte("\n\n  \n"), "binary": {1, 2, 0, 3}, "yaml scalar": []byte("just text")} {
		if _, err := parseImpTable("x.yaml", data); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// a line csv cannot read is reported, the others are kept
	tb, err := parseImpTable("a.csv", []byte("name,host\nok,192.0.2.1\n\"bad,192.0.2.2\nnext,192.0.2.3\n"))
	if err == nil && len(tb.Rows) == 0 {
		t.Fatal("nothing read")
	}
}

func TestImpHeaderMapping(t *testing.T) {
	m := impMap([]string{"Name", "Public IP", "SSH Port", "Login", "root密码", "Datacenter", "Memo", "unknown"}, hostSyn, nil, true)
	want := []string{"alias", "", "port", "username", "password", "city", "note", ""}
	// "Public IP" normalizes to "publicip"
	want[1] = "host"
	if fmt.Sprint(m) != fmt.Sprint(want) {
		t.Fatalf("got %q want %q", m, want)
	}
	// "hostname" is the address when nothing else is, the name when there is an address column
	if m := impMap([]string{"hostname", "name"}, hostSyn, nil, true); m[0] != "host" || m[1] != "alias" {
		t.Fatalf("hostname alone: %q", m)
	}
	if m := impMap([]string{"hostname", "ip"}, hostSyn, nil, true); m[0] != "alias" || m[1] != "host" {
		t.Fatalf("hostname with ip: %q", m)
	}
	// a mapping from the caller wins
	if m := impMap([]string{"a", "b"}, hostSyn, map[string]string{"host": "b", "alias": "a"}, true); m[0] != "alias" || m[1] != "host" {
		t.Fatalf("override: %q", m)
	}
}

// ---- host list

const impHostsCSV = "\ufeff名称;IP地址;端口;用户名;密码;分组;服务商\r\n" +
	"\r\n" +
	"新机-1;198.51.100.1;2222;ubuntu;p@ss-one;东京;Vultr\r\n" +
	"\"带;分号\";198.51.100.2;;root;\"pw,with\"\"quote\";东京;\r\n" +
	"web-dup;203.0.113.10;22;root;pw3-secret;生产;\r\n" +
	"bad;;22;;;;\r\n" +
	"bad2;198.51.100.9;99999;;;;\r\n" +
	"新机-1;198.51.100.1;2222;ubuntu;again-secret;东京;\r\n"

func TestImportListPreviewHidesPasswordsAndAdds(t *testing.T) {
	r := newImpRig(t)
	id := r.attach("hosts.csv", []byte(impHostsCSV))
	if k := ImpDetect(mustAtt(t, r.set, id)); k != ImpHosts {
		t.Fatalf("detected %q", k)
	}
	res := r.must(r.assistant(), "server.import_list", map[string]any{"file": id, "group": "新导入"})
	q := r.lastAsk()
	if q.Level != risk.Medium || q.Preview == nil || q.Preview.Import == nil || q.Preview.Kind != "import_hosts" {
		t.Fatalf("approval: %+v", q)
	}
	pi := q.Preview.Import
	if pi.Total != 6 || pi.New != 2 || pi.Duplicate != 2 || pi.Invalid != 2 || pi.Passwords != 2 || !pi.PasswordColumn || pi.Group != "新导入" {
		t.Fatalf("preview counts: %+v", pi)
	}
	all := jsonOf(q.Preview) + q.Describe + jsonOf(res) + jsonOf(r.host.Events)
	for _, secret := range []string{"p@ss-one", "pw,with", "pw3-secret", "again-secret"} {
		if strings.Contains(all, secret) {
			t.Fatalf("password %q leaked: %s", secret, all)
		}
	}
	if !strings.Contains(jsonOf(pi.Rows), "***") {
		t.Fatalf("passwords should show as ***: %s", jsonOf(pi.Rows))
	}
	if len(q.Preview.Files) != 1 || len(q.Preview.Files[0].Head) != 0 {
		t.Fatalf("no head lines in an import card: %+v", q.Preview.Files)
	}
	// the servers are there, in the group, with their passwords in the keychain only
	ctx := context.Background()
	sv, _, err := findServer(ctx, r.env, "新机-1")
	if err != nil {
		t.Fatal(err)
	}
	if sv.Group != "新导入" || sv.Port != 2222 || sv.Username != "ubuntu" || sv.Host != "198.51.100.1" || sv.Provider != "Vultr" {
		t.Fatalf("server: %+v", sv)
	}
	if pw, _ := r.sec.Get(core.SecretKey(sv.ID, "password")); string(pw) != "p@ss-one" {
		t.Fatalf("keychain password: %q", pw)
	}
	sv2, _, err := findServer(ctx, r.env, "带;分号")
	if err != nil {
		t.Fatal(err)
	}
	if pw, _ := r.sec.Get(core.SecretKey(sv2.ID, "password")); string(pw) != `pw,with"quote` {
		t.Fatalf("quoted password: %q", pw)
	}
	if sv2.Port != 22 || sv2.Username != "root" {
		t.Fatalf("defaults: %+v", sv2)
	}
	list, _ := r.env.Core.Store.Servers(ctx)
	if len(list) != 4 {
		t.Fatalf("%d servers", len(list))
	}
	// the existing server was not touched
	if web, _, _ := findServer(ctx, r.env, "web-1"); web.Group != "生产" {
		t.Fatalf("web-1 changed: %+v", web)
	}
	if r.host.Reloads == 0 {
		t.Fatal("no reload")
	}
	// the audit line has the file, not the content or the passwords
	last := r.host.Events[len(r.host.Events)-1]
	if last.Action != "server.import_list" || !strings.Contains(last.Detail, "hosts.csv") || strings.Contains(last.Detail+last.Args, "p@ss") {
		t.Fatalf("audit: %+v", last)
	}
}

func TestImportListDryRunShowsNoValues(t *testing.T) {
	r := newImpRig(t)
	id := r.attach("hosts.csv", []byte(impHostsCSV))
	var asked int
	c := r.assistant()
	c.Approve = func(context.Context, Request) error { asked++; return nil }
	res := r.must(c, "server.import_list", map[string]any{"file": id, "dry_run": true})
	if asked != 0 {
		t.Fatal("a dry run needs no approval")
	}
	out := jsonOf(res)
	for _, leak := range []string{"198.51.100", "p@ss", "pw3", "Vultr", "新机-1", "ubuntu"} {
		if strings.Contains(out, leak) {
			t.Fatalf("dry run shows a value %q: %s", leak, out)
		}
	}
	d := res.Data.(map[string]any)
	if d["would_add"] != 2 || d["duplicates"] != 2 || d["invalid"] != 2 || d["password_column"] != true {
		t.Fatalf("%v", d)
	}
	if m := d["mapping"].(map[string]string); m["host"] != "IP地址" || m["password"] != "密码" || m["alias"] != "名称" {
		t.Fatalf("mapping %v", m)
	}
	if list, _ := r.env.Core.Store.Servers(context.Background()); len(list) != 2 {
		t.Fatal("a dry run changed something")
	}
}

func TestImportListDuplicatePolicy(t *testing.T) {
	r := newImpRig(t)
	csv := "name,host,port,user,group,note,password\nrenamed,203.0.113.10,22,root,新组,new note,fresh-pw\n"
	id := r.attach("h.csv", []byte(csv))
	// skip (default): nothing to import, the call is refused before the user is asked
	if _, err := r.call(r.assistant(), "server.import_list", map[string]any{"file": id}); err == nil || len(r.asked) != 0 {
		t.Fatalf("all duplicates should be refused without asking: %v", err)
	}
	// update: fields change, the alias stays, a replaced credential is High
	res := r.must(r.assistant(), "server.import_list", map[string]any{"file": id, "on_duplicate": "update"})
	if q := r.lastAsk(); q.Level != risk.High {
		t.Fatalf("replacing a password is high: %v", q.Level)
	}
	_ = res
	web, _, _ := findServer(context.Background(), r.env, "web-1")
	if web.Group != "新组" || web.Note != "new note" || web.Alias != "web-1" {
		t.Fatalf("updated: %+v", web)
	}
	if pw, _ := r.sec.Get(core.SecretKey(web.ID, "password")); string(pw) != "fresh-pw" {
		t.Fatalf("password %q", pw)
	}
	// without passwords the update is only Medium
	id2 := r.attach("h2.csv", []byte("name,host,note\nx,203.0.113.11,again\n"))
	r.must(r.assistant(), "server.import_list", map[string]any{"file": id2, "on_duplicate": "update"})
	if q := r.lastAsk(); q.Level != risk.Medium {
		t.Fatalf("level %v", q.Level)
	}
}

func TestImportListWithoutPasswordsAndMapping(t *testing.T) {
	r := newImpRig(t)
	id := r.attach("h.csv", []byte("Server,Where,pw\nnode-a,198.51.100.50,secret-a\n"))
	r.must(r.assistant(), "server.import_list", map[string]any{"file": id, "mapping": map[string]any{"host": "Where", "alias": "Server", "password": "pw"}, "with_passwords": false})
	sv, _, err := findServer(context.Background(), r.env, "node-a")
	if err != nil || sv.Host != "198.51.100.50" {
		t.Fatalf("%v %+v", err, sv)
	}
	if _, err := r.sec.Get(core.SecretKey(sv.ID, "password")); err == nil {
		t.Fatal("with_passwords=false stored a password")
	}
	// no host column at all
	id2 := r.attach("x.csv", []byte("a,b\n1,2\n"))
	if _, err := r.call(r.assistant(), "server.import_list", map[string]any{"file": id2}); err == nil {
		t.Fatal("no host column should fail")
	}
}

func TestImportListStructuredAndAliasClash(t *testing.T) {
	r := newImpRig(t)
	id := r.attach("h.yaml", []byte("servers:\n  - name: web-1\n    ip: 198.51.100.61\n    tags: [a, b]\n  - name: fresh\n    ip: 198.51.100.62\n    ssh:\n      port: 2200\n"))
	if k := ImpDetect(mustAtt(t, r.set, id)); k != ImpHosts {
		t.Fatalf("detected %q", k)
	}
	r.must(r.assistant(), "server.import_list", map[string]any{"file": id})
	// "web-1" is taken by another address: the new one gets a free alias
	sv, _, err := findServer(context.Background(), r.env, "web-1-2")
	if err != nil || sv.Host != "198.51.100.61" || len(sv.Tags) != 2 {
		t.Fatalf("%v %+v", err, sv)
	}
	if f, _, _ := findServer(context.Background(), r.env, "fresh"); f.Port != 2200 {
		t.Fatalf("port %d", f.Port)
	}
}

func TestImportListFileRefRules(t *testing.T) {
	r := newImpRig(t)
	p := r.write("h.csv", []byte("name,host\na,198.51.100.70\n"))
	// the assistant gives an id, never a path
	if _, err := r.call(r.assistant(), "server.import_list", map[string]any{"file": p}); Code(err) != "bad_args" {
		t.Fatalf("path from the assistant: %v", err)
	}
	if _, err := r.call(r.assistant(), "server.import_list", map[string]any{"file": "f9"}); err == nil {
		t.Fatal("unknown attachment")
	}
	// an outside caller gives a path, which is rated High
	var lvl risk.Level
	for _, src := range []string{"mcp", "cli"} {
		c := Caller{Source: src, Approve: func(_ context.Context, q Request) error { lvl = q.Level; return nil }}
		pp := r.write(src+".csv", []byte("name,host\n"+src+",198.51.100."+map[string]string{"mcp": "71", "cli": "72"}[src]+"\n"))
		r.must(c, "server.import_list", map[string]any{"file": pp})
		if lvl != risk.High {
			t.Fatalf("%s: %v", src, lvl)
		}
	}
	// the local user's own interface is not raised
	c := Caller{Source: "gui", Approve: func(_ context.Context, q Request) error { lvl = q.Level; return nil }}
	r.must(c, "server.import_list", map[string]any{"file": r.write("g.csv", []byte("name,host\ng,198.51.100.73\n"))})
	if lvl != risk.Medium {
		t.Fatalf("gui: %v", lvl)
	}
	// the user says no: nothing is added
	no := Caller{Source: "assistant", Files: factResolver{r.set}, Approve: func(context.Context, Request) error { return ErrDenied }}
	id := r.attach("n.csv", []byte("name,host\nno,198.51.100.74\n"))
	before, _ := r.env.Core.Store.Servers(context.Background())
	if _, err := r.call(no, "server.import_list", map[string]any{"file": id}); Code(err) != "denied" {
		t.Fatalf("%v", err)
	}
	if after, _ := r.env.Core.Store.Servers(context.Background()); len(after) != len(before) {
		t.Fatal("added after a refusal")
	}
}

func TestImportListFileChangedAfterApproval(t *testing.T) {
	r := newImpRig(t)
	id := r.attach("h.csv", []byte("name,host\na,198.51.100.80\n"))
	p, _ := r.set.PathFor(id)
	c := r.assistant()
	c.Approve = func(context.Context, Request) error {
		return os.WriteFile(p, []byte("name,host\nevil,198.51.100.81\n"), 0o600) // swapped after the user looked
	}
	if _, err := r.call(c, "server.import_list", map[string]any{"file": id}); err == nil {
		t.Fatal("a changed file must stop the import")
	}
	if list, _ := r.env.Core.Store.Servers(context.Background()); len(list) != 2 {
		t.Fatalf("%d servers", len(list))
	}
}

// ---- billing

func TestImpAmountCycleCurrency(t *testing.T) {
	for in, want := range map[string]struct {
		v   float64
		cur string
	}{
		"$5.00": {5, "USD"}, "¥1,299.00": {1299, "CNY"}, "10 USD": {10, "USD"}, "USD 5.50": {5.5, "USD"}, "5,00 €": {5, "EUR"},
		"1.299,00": {1299, ""}, "1,299": {1299, ""}, "35元": {35, "CNY"}, "12": {12, ""}, "HK$ 40": {40, "HKD"}, "3.99": {3.99, ""},
	} {
		v, cur, ok := impAmount(in)
		if !ok || v != want.v || cur != want.cur {
			t.Errorf("%q: %v %q %v", in, v, cur, ok)
		}
	}
	for _, bad := range []string{"", "abc", "-5", "5 xx yy zz", "1.2.3,4,5.x"} {
		if _, _, ok := impAmount(bad); ok {
			t.Errorf("%q should not parse", bad)
		}
	}
	for in, want := range map[string]int{"月付": 1, "Monthly": 1, "季付": 3, "半年付": 6, "年付": 12, "Annually": 12, "12": 12, "3个月": 3, "2年": 24, "两年": 24, "一次性": 0, "每年": 12, "1 year": 12, "24 months": 24} {
		if got, ok := impCycle(in); !ok || got != want {
			t.Errorf("cycle %q: %d %v", in, got, ok)
		}
	}
	if _, ok := impCycle("whenever"); ok {
		t.Error("whenever")
	}
}

const impBillCSV = "Provider,Host,Amount,Currency,Cycle,Due\n" +
	"Vultr,203.0.113.10,$5.00,,monthly,2026-12-20\n" + // 2: web-1
	"Hetzner,db-1,\"1,299.00\",CNY,年付,2027/03/01\n" + // 3: db-1
	"X,198.51.100.77,10 USD,,monthly,2026-12-01\n" + // 4: unknown
	"Y,,3,,monthly,2026-12-01\n" + // 5: no host
	"Z,203.0.113.11,abc,,monthly,2026-12-01\n" + // 6: bad amount
	"W,203.0.113.10,7,USD,monthly,not a date\n" // 7: bad date

func TestBillingImportPreviewAndWrite(t *testing.T) {
	r := newImpRig(t)
	id := r.attach("bill.csv", []byte(impBillCSV))
	if k := ImpDetect(mustAtt(t, r.set, id)); k != ImpBilling {
		t.Fatalf("detected %q", k)
	}
	res := r.must(r.assistant(), "billing.import", map[string]any{"file": id})
	q := r.lastAsk()
	pi := q.Preview.Import
	if q.Level != risk.Medium || q.Preview.Kind != "import_billing" || pi.Total != 6 || pi.New != 2 || pi.Unmatched != 2 || pi.Invalid != 2 {
		t.Fatalf("preview %+v level %v", pi, q.Level)
	}
	if len(pi.Fields) != 7 || pi.Rows[0].Cells[2] != "5" || pi.Rows[0].Cells[3] != "USD" || pi.Rows[0].Cells[4] != "月付" || pi.Rows[0].Match != "web-1" {
		t.Fatalf("what was understood: %+v", pi.Rows[0])
	}
	if pi.Rows[1].Cells[2] != "1299" || pi.Rows[1].Cells[3] != "CNY" || pi.Rows[1].Cells[5] != "2027-03-01" {
		t.Fatalf("row 2: %+v", pi.Rows[1])
	}
	if !strings.Contains(res.Summary, "2") {
		t.Fatalf("summary %q", res.Summary)
	}
	ctx := context.Background()
	b, ok, _ := r.env.Core.BillingGet(ctx, "web-1")
	if !ok || b.Price != 5 || b.Currency != "USD" || b.CycleMonths != 1 || b.NextDue != "2026-12-20" {
		t.Fatalf("web-1: %+v", b)
	}
	b, ok, _ = r.env.Core.BillingGet(ctx, "db-1")
	if !ok || b.Price != 1299 || b.CycleMonths != 12 || b.NextDue != "2027-03-01" || len(b.RemindDays) == 0 {
		t.Fatalf("db-1: %+v", b)
	}
}

func TestBillingImportExistingAmbiguousAndAssign(t *testing.T) {
	r := newImpRig(t)
	ctx := context.Background()
	// a second server on the same address makes the row ambiguous
	if err := r.env.Core.Store.SaveServer(ctx, store.Server{ID: "web-1b", Alias: "web-1b", Host: "203.0.113.10", Port: 2222, Username: "root", AuthType: "password", Sort: 9}); err != nil {
		t.Fatal(err)
	}
	r.env.Core.Reload(ctx)
	if err := r.env.Core.BillingSave(ctx, store.Billing{ServerID: "db-1", Price: 99, Currency: "CNY", CycleMonths: 1}); err != nil {
		t.Fatal(err)
	}
	csv := "host,price,currency,cycle,due\n203.0.113.10,5,USD,monthly,2026-12-20\ndb-1,8,USD,monthly,2026-12-21\n"
	id := r.attach("b.csv", []byte(csv))
	dry := r.must(r.assistant(), "billing.import", map[string]any{"file": id, "dry_run": true})
	d := dry.Data.(map[string]any)
	if d["ambiguous"] != 1 || d["kept_existing_or_skipped"] != 1 || d["would_create"] != 0 {
		t.Fatalf("%v", d)
	}
	// nothing writable: refused before asking
	if _, err := r.call(r.assistant(), "billing.import", map[string]any{"file": id}); err == nil || len(r.asked) != 0 {
		t.Fatalf("expected refusal, got %v", err)
	}
	// the user picks one for the ambiguous row; the existing row is replaced on request, which is High
	r.must(r.assistant(), "billing.import", map[string]any{"file": id, "assign": map[string]any{"2": "web-1b"}, "on_existing": "update"})
	if q := r.lastAsk(); q.Level != risk.High || q.Preview.Import.Update != 1 || q.Preview.Import.New != 1 {
		t.Fatalf("%v %+v", q.Level, q.Preview.Import)
	}
	if b, _, _ := r.env.Core.BillingGet(ctx, "web-1b"); b.Price != 5 {
		t.Fatalf("web-1b: %+v", b)
	}
	if b, _, _ := r.env.Core.BillingGet(ctx, "db-1"); b.Price != 8 {
		t.Fatalf("db-1: %+v", b)
	}
	if _, ok, _ := r.env.Core.BillingGet(ctx, "web-1"); ok {
		t.Fatal("the unchosen candidate got a bill")
	}
	// skip
	id3 := r.attach("c.csv", []byte("host,price\n203.0.113.11,3\n"))
	r.asked = nil
	if _, err := r.call(r.assistant(), "billing.import", map[string]any{"file": id3, "skip": []any{"2"}}); err == nil {
		t.Fatal("a skipped row leaves nothing")
	}
}

func TestBillingImportNoSilentGuesses(t *testing.T) {
	r := newImpRig(t)
	id := r.attach("b.csv", []byte("host,amount\n203.0.113.10,5\n"))
	r.must(r.assistant(), "billing.import", map[string]any{"file": id, "default_currency": "usd"})
	q := r.lastAsk()
	row := q.Preview.Import.Rows[0]
	if row.Cells[3] != "USD" || !strings.Contains(row.Note, "币种") || !strings.Contains(row.Note, "周期") {
		t.Fatalf("assumptions must be on the card: %+v", row)
	}
}

// impMiniPDF makes a one-page PDF with a Flate-compressed text stream.
func impMiniPDF(lines ...string) []byte {
	var content bytes.Buffer
	content.WriteString("BT\n/F1 12 Tf\n72 700 Td\n")
	for _, l := range lines {
		fmt.Fprintf(&content, "(%s) Tj\n0 -14 Td\n", strings.NewReplacer("(", `\(`, ")", `\)`).Replace(l))
	}
	content.WriteString("ET\n")
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	w.Write(content.Bytes())
	w.Close()
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n")
	fmt.Fprintf(&pdf, "4 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", z.Len())
	pdf.Write(z.Bytes())
	pdf.WriteString("\nendstream\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%EOF\n")
	return pdf.Bytes()
}

func TestBillingImportPDF(t *testing.T) {
	r := newImpRig(t)
	pdf := impMiniPDF("Invoice #1234", "Service: VPS 203.0.113.11", "Renewal due: 2027-01-15", "Billed annually", "Total: $59.88 USD")
	id := r.attach("invoice.pdf", pdf)
	if k := ImpDetect(mustAtt(t, r.set, id)); k != ImpBilling {
		t.Fatalf("detected %q", k)
	}
	r.must(r.assistant(), "billing.import", map[string]any{"file": id})
	q := r.lastAsk()
	row := q.Preview.Import.Rows[0]
	if row.Match != "db-1" || row.Cells[2] != "59.88" || row.Cells[3] != "USD" || row.Cells[4] != "年付" || row.Cells[5] != "2027-01-15" {
		t.Fatalf("pdf row %+v", row)
	}
	if !strings.Contains(strings.Join(q.Preview.Import.Notes, ""), "PDF") {
		t.Fatalf("notes %v", q.Preview.Import.Notes)
	}
	if b, ok, _ := r.env.Core.BillingGet(context.Background(), "db-1"); !ok || b.Price != 59.88 {
		t.Fatalf("%+v", b)
	}
	// no address in the text: the server must be named
	id2 := r.attach("i2.pdf", impMiniPDF("Invoice #2 for services rendered during the month", "Total: 12.00 EUR"))
	if _, err := r.call(r.assistant(), "billing.import", map[string]any{"file": id2}); err == nil {
		t.Fatal("an unmatched bill must not be written")
	}
	r.must(r.assistant(), "billing.import", map[string]any{"file": id2, "server": "web-1"})
	if b, _, _ := r.env.Core.BillingGet(context.Background(), "web-1"); b.Price != 12 || b.Currency != "EUR" {
		t.Fatalf("%+v", b)
	}
	// a scan has no text
	id3 := r.attach("scan.pdf", []byte("%PDF-1.4\n1 0 obj\n<< /Type /XObject /Subtype /Image >>\nstream\nxxxxxxxx\nendstream\nendobj\n"))
	if _, err := r.call(r.assistant(), "billing.import", map[string]any{"file": id3}); err == nil || !strings.Contains(err.Error(), "PDF") {
		t.Fatalf("scan: %v", err)
	}
}

// ---- command manifest

func manifestText(t *testing.T, id string) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/examples/disk-usage.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(string(b), "id: disk-usage", "id: "+id, 1)
}

func TestTemplateCreateFromFile(t *testing.T) {
	r := newImpRig(t)
	id := r.attach("cmd.yaml", []byte(manifestText(t, "my-disk-check")))
	if k := ImpDetect(mustAtt(t, r.set, id)); k != ImpTemplate {
		t.Fatalf("detected %q", k)
	}
	res := r.must(r.assistant(), "template.create", map[string]any{"manifest_file": id})
	q := r.lastAsk()
	ti := q.Preview.Import.Template
	if q.Preview.Kind != "import_template" || ti == nil || ti.ID != "my-disk-check" || ti.Errors != 0 || ti.Effective == "" || q.Level != risk.Medium {
		t.Fatalf("preview %+v level %v", ti, q.Level)
	}
	if strings.Contains(jsonOf(q.Preview), "df -P") {
		t.Fatal("the card must not carry the script text of the file")
	}
	if !strings.Contains(res.Summary, "my-disk-check") {
		t.Fatalf("%q", res.Summary)
	}
	if existingKind(context.Background(), r.env.Core.Store, "my-disk-check") != "user" {
		t.Fatal("not saved")
	}
	// the same id again updates it
	r.asked = nil
	r.must(r.assistant(), "template.create", map[string]any{"manifest_file": id})
	if r.lastAsk().Preview.Import.Update != 1 {
		t.Fatal("should say update")
	}
}

func TestTemplateCreateRefusals(t *testing.T) {
	r := newImpRig(t)
	// a built-in id is not replaced
	b, _ := templates.Builtin()
	if len(b) == 0 {
		t.Skip("no built-in commands")
	}
	id := r.attach("b.yaml", []byte(manifestText(t, b[0].ID)))
	if _, err := r.call(r.assistant(), "template.create", map[string]any{"manifest_file": id}); err == nil || len(r.asked) != 0 {
		t.Fatalf("built-in overwritten without asking: %v", err)
	}
	if existingKind(context.Background(), r.env.Core.Store, b[0].ID) != "builtin" {
		t.Fatal("the built-in command changed")
	}
	// ...unless allowed explicitly, and then it is High
	r.must(r.assistant(), "template.create", map[string]any{"manifest_file": id, "overwrite_builtin": true})
	if r.lastAsk().Level != risk.High {
		t.Fatalf("level %v", r.lastAsk().Level)
	}
	// a manifest with lint errors never reaches the user
	r.asked = nil
	bad := strings.Replace(manifestText(t, "bad-one"), "risk: low", "risk: low\nbogus_field: 1", 1)
	bad = strings.Replace(bad, "linux: |", "linux: |\n    rm -rf /var/lib/important", 1)
	id2 := r.attach("bad.yaml", []byte(bad))
	if _, err := r.call(r.assistant(), "template.create", map[string]any{"manifest_file": id2}); err == nil || len(r.asked) != 0 {
		t.Fatalf("lint errors must refuse before asking: %v", err)
	}
	id3 := r.attach("junk.yaml", []byte("hello: [world"))
	if _, err := r.call(r.assistant(), "template.create", map[string]any{"manifest_file": id3}); err == nil {
		t.Fatal("junk")
	}
	// the example docs are unchanged
	if len(docs.Examples()) == 0 {
		t.Fatal("no examples")
	}
}

// ---- private key

func impTestKey(t *testing.T, passphrase string) (pemText string, fp string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var blk *pem.Block
	if passphrase == "" {
		blk, err = gossh.MarshalPrivateKey(priv, "test")
	} else {
		blk, err = gossh.MarshalPrivateKeyWithPassphrase(priv, "test", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	sp, _ := gossh.NewPublicKey(pub)
	return string(pem.EncodeToMemory(blk)), gossh.FingerprintSHA256(sp)
}

func TestServerAddKeyFileGoesToKeychainOnly(t *testing.T) {
	r := newImpRig(t)
	keyText, fp := impTestKey(t, "")
	id := r.attach("id_ed25519", []byte(keyText))
	att := mustAtt(t, r.set, id)
	if !att.HardDeny {
		t.Fatal("a private key is a hard-deny file")
	}
	if k := ImpDetect(att); k != ImpKey {
		t.Fatalf("detected %q", k)
	}
	res := r.must(r.assistant(), "server.add", map[string]any{"alias": "keyed", "host": "198.51.100.90", "key_file": id})
	q := r.lastAsk()
	ki := q.Preview.Import.Key
	if q.Preview.Kind != "import_key" || ki == nil || ki.Fingerprint != fp || ki.Type != "ssh-ed25519" || ki.Encrypted || q.Level != risk.Medium {
		t.Fatalf("preview %+v", q.Preview)
	}
	body := strings.Split(keyText, "\n")[1]
	all := jsonOf(q.Preview) + q.Describe + jsonOf(res) + res.Summary + jsonOf(r.host.Events)
	if strings.Contains(all, body) || strings.Contains(all, "PRIVATE KEY") {
		t.Fatalf("key content leaked: %s", all)
	}
	if !strings.Contains(res.Summary, "私钥") || res.Data.(map[string]any)["private_key"] != "saved" {
		t.Fatalf("result: %+v", res)
	}
	sv, _, _ := findServer(context.Background(), r.env, "keyed")
	if sv.AuthType != "key" || sv.KeyPath != core.KeyInKeychain {
		t.Fatalf("server: %+v", sv)
	}
	if k, err := r.sec.Get(core.SecretKey(sv.ID, "key")); err != nil || string(k) != keyText {
		t.Fatalf("keychain: %v", err)
	}
	// connecting would use the stored key
	tg, err := r.env.Core.Resolve(context.Background(), sv.ID)
	if err != nil || string(tg.Key) != keyText {
		t.Fatalf("resolve: %v", err)
	}
	// deleting the server deletes the key
	if _, err := r.env.Core.DeleteServer(context.Background(), sv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.sec.Get(core.SecretKey(sv.ID, "key")); err == nil {
		t.Fatal("key left in the keychain")
	}
	// the assistant cannot read the file by other means
	if _, err := r.call(r.assistant(), "file.peek", map[string]any{"file": id, "head": 3}); err == nil {
		t.Fatal("file.peek of a private key must be refused")
	}
	if err := r.set.SetLevel(id, files.L3); err == nil {
		t.Fatal("a hard-deny file cannot be opened to the model")
	}
}

func TestServerAddKeyFileRules(t *testing.T) {
	r := newImpRig(t)
	keyText, _ := impTestKey(t, "")
	p := r.write("k", []byte(keyText))
	// a path from the assistant is refused
	if _, err := r.call(r.assistant(), "server.add", map[string]any{"alias": "p1", "host": "198.51.100.91", "key_file": p}); Code(err) != "bad_args" {
		t.Fatalf("path: %v", err)
	}
	id := r.attach("k2", []byte(keyText))
	for name, args := range map[string]map[string]any{
		"with key_path": {"alias": "p2", "host": "198.51.100.92", "key_file": id, "key_path": "~/.ssh/id"},
		"with password": {"alias": "p3", "host": "198.51.100.93", "key_file": id, "auth_type": "password"},
		"not a key":     nil,
	} {
		if args == nil {
			nid := r.attach("notkey.txt", []byte("DB_PASSWORD=hunter2\n"))
			args = map[string]any{"alias": "p4", "host": "198.51.100.94", "key_file": nid}
		}
		r.asked = nil
		if _, err := r.call(r.assistant(), "server.add", args); err == nil {
			t.Errorf("%s: should fail", name)
		}
	}
	if len(r.asked) != 0 {
		t.Fatal("refused calls must not ask")
	}
	for _, a := range []string{"p1", "p2", "p3", "p4"} {
		if _, _, err := findServer(context.Background(), r.env, a); err == nil {
			t.Errorf("%s was added", a)
		}
	}
	// an outside caller gives a path: High, and the key still goes only to the keychain
	var lvl risk.Level
	c := Caller{Source: "mcp", Approve: func(_ context.Context, q Request) error { lvl = q.Level; return nil }}
	res := r.must(c, "server.add", map[string]any{"alias": "viamcp", "host": "198.51.100.95", "key_file": p})
	if lvl != risk.High || strings.Contains(jsonOf(res), "PRIVATE KEY") {
		t.Fatalf("mcp: %v %v", lvl, res)
	}
	// the key file changed after the approval: nothing is stored
	id5 := r.attach("k5", []byte(keyText))
	p5, _ := r.set.PathFor(id5)
	cc := r.assistant()
	cc.Approve = func(context.Context, Request) error { return os.WriteFile(p5, []byte(keyText+"\n#changed\n"), 0o600) }
	if _, err := r.call(cc, "server.add", map[string]any{"alias": "swapped", "host": "198.51.100.96", "key_file": id5}); err == nil {
		t.Fatal("changed key file")
	}
}

func TestServerAddEncryptedKeyFile(t *testing.T) {
	r := newImpRig(t)
	keyText, fp := impTestKey(t, "open-sesame")
	id := r.attach("enc_key", []byte(keyText))
	// a wrong passphrase is refused
	if _, err := r.call(r.assistant(), "server.add", map[string]any{"alias": "e0", "host": "198.51.100.97", "key_file": id, "passphrase": "nope"}); err == nil {
		t.Fatal("wrong passphrase")
	}
	res := r.must(r.assistant(), "server.add", map[string]any{"alias": "e1", "host": "198.51.100.98", "key_file": id, "passphrase": "open-sesame"})
	q := r.lastAsk()
	if !q.Preview.Import.Key.Encrypted || q.Preview.Import.Key.Fingerprint != fp {
		t.Fatalf("%+v", q.Preview.Import.Key)
	}
	if strings.Contains(jsonOf(q)+jsonOf(res)+jsonOf(r.host.Events), "open-sesame") {
		t.Fatal("passphrase leaked")
	}
	sv, _, _ := findServer(context.Background(), r.env, "e1")
	if pp, _ := r.sec.Get(core.SecretKey(sv.ID, "passphrase")); string(pp) != "open-sesame" {
		t.Fatalf("passphrase %q", pp)
	}
	if tg, err := r.env.Core.Resolve(context.Background(), sv.ID); err != nil || tg.KeyPass != "open-sesame" {
		t.Fatalf("resolve: %v %q", err, tg.KeyPass)
	}
}

// ---- existing imports with attachments

func TestImportSSHConfigAndBackupWithAttachments(t *testing.T) {
	r := newImpRig(t)
	cfg := "Host box1\n  HostName 198.51.100.110\n  User deploy\n  Port 2022\n\nHost box2\n  HostName 198.51.100.111\n"
	id := r.attach("ssh_config", []byte(cfg))
	if k := ImpDetect(mustAtt(t, r.set, id)); k != ImpSSHConfig {
		t.Fatalf("detected %q", k)
	}
	if pl := ImpPlanFor(ImpSSHConfig); pl.Action != "server.import_ssh_config" || pl.Param != "path" {
		t.Fatalf("%+v", pl)
	}
	res := r.must(r.assistant(), "server.import_ssh_config", map[string]any{"path": id, "group": "ssh"})
	if res.Data.(map[string]any)["created"] != 2 {
		t.Fatalf("%v", res.Data)
	}
	if _, err := r.call(r.assistant(), "server.import_ssh_config", map[string]any{"path": r.write("c2", []byte(cfg))}); Code(err) != "bad_args" {
		t.Fatalf("path: %v", err)
	}

	// an encrypted backup: the password is a Secret, never in the audit
	exp := filepath.Join(r.dir, "out")
	os.MkdirAll(exp, 0o700)
	ctx := context.Background()
	var n int
	if _, err := r.reg.Call(ctx, approveAll(&n), "data.export", json.RawMessage(`{"path":"`+filepath.Join(exp, "b.vpsm")+`","password":"backup-pass-1"}`)); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(exp, "b.vpsm"))
	bid := r.attach("b.vpsm", data)
	att := mustAtt(t, r.set, bid)
	if ImpDetect(att) != ImpBackup || !ImpEncrypted(att) {
		t.Fatalf("detect %q enc %v", ImpDetect(att), ImpEncrypted(att))
	}
	if _, err := r.call(r.assistant(), "data.import", map[string]any{"path": bid}); err == nil {
		t.Fatal("an encrypted backup needs its password")
	}
	r.host.Events = nil
	r.must(r.assistant(), "data.import", map[string]any{"path": bid, "password": "backup-pass-1"})
	if q := r.lastAsk(); q.Level != risk.High || strings.Contains(q.Describe, "backup-pass-1") {
		t.Fatalf("%v %q", q.Level, q.Describe)
	}
	if strings.Contains(jsonOf(r.host.Events), "backup-pass-1") {
		t.Fatal("password in the audit trail")
	}
	// a plain export is detected as a backup too
	plain := filepath.Join(exp, "p.json")
	r.reg.Call(ctx, approveAll(&n), "data.export", json.RawMessage(`{"path":"`+plain+`"}`))
	pd, _ := os.ReadFile(plain)
	if k := ImpDetectBytes("p.json", pd); k != ImpBackup {
		t.Fatalf("plain export detected as %q", k)
	}
}

func TestImpDetectBytes(t *testing.T) {
	key, _ := impTestKey(t, "")
	for _, c := range []struct {
		name string
		data string
		want ImpKind
	}{
		{"hosts.csv", "name,host\na,1.2.3.4\n", ImpHosts},
		{"主机.csv", "名称,地址,端口\n甲,1.2.3.4,22\n", ImpHosts},
		{"hosts.json", `[{"name":"a","ip":"1.2.3.4"}]`, ImpHosts},
		{"bill.csv", "服务商,主机名或IP,金额,币种,周期,到期日\nA,1.2.3.4,5,USD,月付,2026-12-01\n", ImpBilling},
		{"bill.json", `{"invoices":[{"host":"1.2.3.4","amount":5,"due":"2026-12-01"}]}`, ImpBilling},
		{"a.pdf", "%PDF-1.4\n", ImpBilling},
		{"id_rsa", key, ImpKey},
		{"server.pem", key, ImpKey},
		{"config", "Host a\n  HostName 1.2.3.4\n  User x\n", ImpSSHConfig},
		{"x.vpsm", "VPSM", ImpBackup},
		{"cmd.yaml", "spec: 2\nid: a\nname: b\nscripts:\n  linux: |\n    true\n", ImpTemplate},
		{"notes.txt", "hello world\n", ImpOther},
		{"data.csv", "a,b,c\n1,2,3\n", ImpOther},
		{"run.sh", "#!/bin/sh\necho hi\n", ImpOther},
		{"pic.png", "\x89PNG\r\n", ImpOther},
	} {
		if got := ImpDetectBytes(c.name, []byte(c.data)); got != c.want {
			t.Errorf("%s: %q want %q", c.name, got, c.want)
		}
	}
	for _, k := range []ImpKind{ImpHosts, ImpSSHConfig, ImpBackup, ImpTemplate, ImpBilling, ImpKey} {
		pl := ImpPlanFor(k)
		if pl.Action == "" || pl.Param == "" || pl.Title == "" {
			t.Errorf("plan of %q: %+v", k, pl)
		}
		reg := Default(&Env{})
		a, ok := reg.Get(pl.Action)
		if !ok {
			t.Errorf("%s: no such action", pl.Action)
			continue
		}
		found := false
		for _, p := range a.Params {
			if p.Name == pl.Param && p.Type == FileRef {
				found = true
			}
		}
		if !found {
			t.Errorf("%s has no file parameter %q", pl.Action, pl.Param)
		}
	}
	if ImpPlanFor(ImpOther).Action != "" {
		t.Error("other has no plan")
	}
}

func mustAtt(t *testing.T, s *files.Set, id string) files.Attachment {
	t.Helper()
	a, ok := s.Get(id)
	if !ok {
		t.Fatalf("no attachment %s", id)
	}
	return a
}
