package actions

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// server.update with key_file replaces the key of an existing server: it goes to the keychain only, the card says
// what happens (High), nothing of the key is in the result, the card or the audit.
func TestFkeyServerUpdateKeyFile(t *testing.T) {
	r := newImpRig(t)
	ctx := context.Background()
	r.must(r.assistant(), "server.add", map[string]any{"alias": "fk1", "host": "198.51.100.120", "password": "pw-1"})
	r.asked = nil
	keyText, fp := impTestKey(t, "")
	id := r.attach("id_new", []byte(keyText))
	res := r.must(r.assistant(), "server.update", map[string]any{"alias": "fk1", "key_file": id})
	q := r.lastAsk()
	if q.Level != risk.High || q.Preview == nil || q.Preview.Kind != "import_key" || q.Preview.Import.Key.Fingerprint != fp {
		t.Fatalf("card: level %v %+v", q.Level, q.Preview)
	}
	if !strings.Contains(q.Describe, "替换") || !strings.Contains(q.Describe, "fk1") {
		t.Fatalf("describe %q", q.Describe)
	}
	body := strings.Split(keyText, "\n")[1]
	all := jsonOf(q.Preview) + q.Describe + jsonOf(res) + res.Summary + jsonOf(r.host.Events)
	if strings.Contains(all, body) || strings.Contains(all, "PRIVATE KEY") {
		t.Fatalf("key leaked: %s", all)
	}
	if !strings.Contains(res.Summary, "已保存私钥") || res.Data.(map[string]any)["private_key"] != "saved" {
		t.Fatalf("result %+v", res)
	}
	sv, _, _ := findServer(ctx, r.env, "fk1")
	if sv.AuthType != "key" || sv.KeyPath != core.KeyInKeychain {
		t.Fatalf("server %+v", sv)
	}
	if k, err := r.sec.Get(core.SecretKey(sv.ID, "key")); err != nil || string(k) != keyText {
		t.Fatalf("keychain: %v", err)
	}
	// server.get tells kind and fingerprint, never the key
	g := r.must(r.assistant(), "server.get", map[string]any{"alias": "fk1"})
	m := g.Data.(map[string]any)
	if m["key_in_keychain"] != true || m["key_fingerprint"] != fp || strings.Contains(jsonOf(g), body) {
		t.Fatalf("get: %v", jsonOf(g))
	}
	// the old password is still stored (not touched)
	if pw, _ := r.sec.Get(core.SecretKey(sv.ID, "password")); string(pw) != "pw-1" {
		t.Fatalf("password %q", pw)
	}
}

func TestFkeyServerUpdateKeyFileRules(t *testing.T) {
	r := newImpRig(t)
	r.must(r.assistant(), "server.add", map[string]any{"alias": "fk2", "host": "198.51.100.121", "password": "pw-1"})
	keyText, _ := impTestKey(t, "")
	p := r.write("k", []byte(keyText))
	id := r.attach("k2", []byte(keyText))
	r.asked = nil
	// a path from the assistant, key_path together, auth_type password, a file that is not a key, a wrong passphrase
	enc, _ := impTestKey(t, "open-sesame")
	eid := r.attach("enc", []byte(enc))
	nid := r.attach("notkey.txt", []byte("DB_PASSWORD=hunter2\n"))
	for name, args := range map[string]map[string]any{
		"path":           {"alias": "fk2", "key_file": p},
		"key_path":       {"alias": "fk2", "key_file": id, "key_path": "~/.ssh/id"},
		"password type":  {"alias": "fk2", "key_file": id, "auth_type": "password"},
		"not a key":      {"alias": "fk2", "key_file": nid},
		"bad passphrase": {"alias": "fk2", "key_file": eid, "passphrase": "nope"},
		"no such server": {"alias": "nobody", "key_file": id},
	} {
		if _, err := r.call(r.assistant(), "server.update", args); err == nil {
			t.Errorf("%s: should fail", name)
		}
	}
	if len(r.asked) != 0 {
		t.Fatal("refused calls must not ask")
	}
	sv, _, _ := findServer(context.Background(), r.env, "fk2")
	if sv.KeyPath == core.KeyInKeychain || sv.AuthType != "password" {
		t.Fatalf("server changed: %+v", sv)
	}
	// an encrypted key with its passphrase: the passphrase is a Secret and stays out of everything
	r.must(r.assistant(), "server.update", map[string]any{"alias": "fk2", "key_file": eid, "passphrase": "open-sesame"})
	if strings.Contains(jsonOf(r.lastAsk())+jsonOf(r.host.Events), "open-sesame") {
		t.Fatal("passphrase leaked")
	}
	sv, _, _ = findServer(context.Background(), r.env, "fk2")
	if pp, _ := r.sec.Get(core.SecretKey(sv.ID, "passphrase")); string(pp) != "open-sesame" || sv.KeyPath != core.KeyInKeychain {
		t.Fatalf("passphrase %q path %q", pp, sv.KeyPath)
	}
	// the file changes after the approval: nothing is stored
	id5 := r.attach("k5", []byte(keyText))
	p5, _ := r.set.PathFor(id5)
	r.must(r.assistant(), "server.add", map[string]any{"alias": "fk3", "host": "198.51.100.122", "password": "x"})
	cc := r.assistant()
	cc.Approve = func(context.Context, Request) error { return os.WriteFile(p5, []byte(keyText+"\n#changed\n"), 0o600) }
	if _, err := r.call(cc, "server.update", map[string]any{"alias": "fk3", "key_file": id5}); err == nil {
		t.Fatal("changed key file")
	}
	sv3, _, _ := findServer(context.Background(), r.env, "fk3")
	if sv3.KeyPath == core.KeyInKeychain {
		t.Fatal("key stored although the file changed")
	}
}

// The window (source gui) names the file it picked by path; the approval is the click.
func TestFkeyServerUpdateKeyFileFromGUI(t *testing.T) {
	r := newImpRig(t)
	r.must(r.assistant(), "server.add", map[string]any{"alias": "fk4", "host": "198.51.100.123"})
	keyText, _ := impTestKey(t, "")
	p := r.write("picked", []byte(keyText))
	c := Caller{Source: "gui", Approve: func(context.Context, Request) error { return nil }}
	res := r.must(c, "server.update", map[string]any{"alias": "fk4", "key_file": p})
	if strings.Contains(jsonOf(res), "PRIVATE KEY") {
		t.Fatal("leaked")
	}
	sv, _, _ := findServer(context.Background(), r.env, "fk4")
	if sv.KeyPath != core.KeyInKeychain {
		t.Fatalf("%+v", sv)
	}
}

// The encrypted export/import action pair: the key goes through the file and comes back into the keychain.
func TestFkeyDataExportImportRoundTrip(t *testing.T) {
	r := newImpRig(t)
	ctx := context.Background()
	keyText, _ := impTestKey(t, "")
	id := r.attach("k", []byte(keyText))
	r.must(r.assistant(), "server.add", map[string]any{"alias": "fk5", "host": "198.51.100.124", "key_file": id})
	file := r.dir + "/exp.vpsm"
	c := Caller{Source: "gui", Approve: func(context.Context, Request) error { return nil }}
	r.must(c, "data.export", map[string]any{"path": file, "password": "export-pass-1"})
	if b, _ := os.ReadFile(file); strings.Contains(string(b), "PRIVATE KEY") {
		t.Fatal("export shows the key")
	}
	sv, _, _ := findServer(ctx, r.env, "fk5")
	if _, err := r.env.Core.DeleteServer(ctx, sv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.call(c, "data.import", map[string]any{"path": file, "password": "wrong-password"}); err == nil {
		t.Fatal("wrong password")
	}
	if _, _, err := findServer(ctx, r.env, "fk5"); err == nil {
		t.Fatal("a failed import changed things")
	}
	res := r.must(c, "data.import", map[string]any{"path": file, "password": "export-pass-1"})
	if strings.Contains(jsonOf(res)+jsonOf(r.host.Events), "PRIVATE KEY") || strings.Contains(jsonOf(res)+jsonOf(r.host.Events), "export-pass-1") {
		t.Fatal("key or password in result/audit")
	}
	sv, _, err := findServer(ctx, r.env, "fk5")
	if err != nil || sv.KeyPath != core.KeyInKeychain {
		t.Fatalf("%v %+v", err, sv)
	}
	if _, err := r.env.Core.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	tg, err := r.env.Core.Resolve(ctx, sv.ID)
	if err != nil || string(tg.Key) != keyText {
		t.Fatalf("resolve: %v", err)
	}
}
