package actions

// Live end-to-end test of the backup export / import with the real Linux host: password, jump host and key
// authentication must all work in a fresh database and keychain after the import. See linlive_test.go.
//
// The key variant adds one line to /root/.ssh/authorized_keys of the host (the one-time public key, with a unique
// comment) and removes exactly that line at the end, checking that every other line is still there.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/store"
)

const linKeyTag = "vpsm-qa-ops-lin-ops-onetime"

func linNewEnv(t *testing.T) (*Env, *core.MemSecrets, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	sec := &core.MemSecrets{}
	c := core.New(core.Options{Store: st, Secrets: sec, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	return &Env{Core: c, Host: &fakeHost{}}, sec, st
}

func TestLinLiveBackupRoundTrip(t *testing.T) {
	host, pass := os.Getenv("LIN_HOST"), os.Getenv("LIN_PASS")
	if host == "" || pass == "" {
		t.Skip("LIN_HOST/LIN_PASS not set")
	}
	// the import writes key files below the config folder: keep it away from the real one
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ctx := context.Background()
	envA, _, _ := linEnvNamed(t, "lin", "lin-jump")
	// lin-jump goes through lin
	svj, _ := envA.Core.Server("lin-jump")
	svj.JumpID = "lin"
	if _, err := envA.Core.SaveServer(ctx, svj, core.Credentials{Password: pass}); err != nil {
		t.Fatal(err)
	}

	// one-time key pair
	kdir := t.TempDir()
	keyfile := filepath.Join(kdir, "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", linKeyTag, "-f", keyfile).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	pub, _ := os.ReadFile(keyfile + ".pub")
	before := linSh(t, envA, "cat /root/.ssh/authorized_keys")
	beforeLines := strings.Split(before, "\n")
	if strings.Contains(before, linKeyTag) {
		t.Fatalf("a key with my tag is already there")
	}
	t.Logf("authorized_keys before: %d lines, %d bytes", len(beforeLines), len(before))
	// the file ends with a newline (checked by hand before this test); append the key
	linSh(t, envA, "tail -c1 /root/.ssh/authorized_keys | od -An -c | grep -q '\\\\n' && printf '%s\\n' "+shq(strings.TrimSpace(string(pub)))+" >> /root/.ssh/authorized_keys")
	removed := false
	removeKey := func() {
		if removed {
			return
		}
		removed = true
		// drop exactly the lines carrying the tag, keep the inode, mode and every other line
		linSh(t, envA, "grep -vF "+linKeyTag+" /root/.ssh/authorized_keys > /tmp/vpsm-qa-ops/ak.new; cat /tmp/vpsm-qa-ops/ak.new > /root/.ssh/authorized_keys; rm -f /tmp/vpsm-qa-ops/ak.new")
	}
	t.Cleanup(func() {
		removeKey()
		after := linSh(t, envA, "cat /root/.ssh/authorized_keys")
		t.Logf("authorized_keys after cleanup: %d bytes, identical to before=%v, mode %s", len(after), after == before, linSh(t, envA, "stat -c '%a %U:%G' /root/.ssh/authorized_keys"))
		if strings.Contains(after, linKeyTag) {
			t.Errorf("my key line is still in authorized_keys")
		}
		for _, l := range beforeLines {
			if !strings.Contains(after, l) {
				t.Errorf("line lost from authorized_keys: %q", l)
			}
		}
	})
	if !strings.Contains(linSh(t, envA, "cat /root/.ssh/authorized_keys"), linKeyTag) {
		t.Fatalf("could not add the key")
	}
	svk := store.Server{ID: "lin-key", Alias: "lin-key", Host: host, Port: 22, Username: "root", AuthType: "key", KeyPath: keyfile, Sort: 5}
	first, _ := envA.Core.Server("lin")
	svk.HostKeyFP = first.HostKeyFP
	if _, err := envA.Core.SaveServer(ctx, svk, core.Credentials{}); err != nil {
		t.Fatal(err)
	}
	if _, err := envA.Core.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"lin", "lin-jump", "lin-key"} {
		if got := linShOn(t, envA, id, "echo A-$(id -un)"); got != "A-root" {
			t.Fatalf("original %s: %q", id, got)
		}
	}

	// export with a password
	exp := filepath.Join(t.TempDir(), "backup.vpsm")
	raw := mustJSON(map[string]any{"path": exp, "password": "export-pass-1234"})
	approved := 0
	c := Caller{Source: "cli", Approve: func(context.Context, Request) error { approved++; return nil }}
	res, err := Default(envA).Call(ctx, c, "data.export", raw)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	t.Logf("export: %s", res.Summary)
	body, _ := os.ReadFile(exp)
	for _, secret := range []string{pass, "BEGIN OPENSSH PRIVATE KEY", "export-pass-1234"} {
		if strings.Contains(string(body), secret) {
			t.Errorf("the encrypted export holds %q in the clear", secret[:6])
		}
	}
	// wrong password must be refused before anything is imported (against the file only, never the host)
	envB, secB, stB := linNewEnv(t)
	if _, err := Default(envB).Call(ctx, c, "data.import", mustJSON(map[string]any{"path": exp, "password": "not-the-password"})); err == nil {
		t.Errorf("import with a wrong export password succeeded")
	}
	if l, _ := stB.Servers(ctx); len(l) != 0 {
		t.Errorf("a refused import left %d servers", len(l))
	}
	// the key file of the original is gone on the "new machine": it must come from the backup
	os.Remove(keyfile)
	res, err = Default(envB).Call(ctx, c, "data.import", mustJSON(map[string]any{"path": exp, "password": "export-pass-1234"}))
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	t.Logf("import: %s %v", res.Summary, linJSON(res.Data))
	if _, err := envB.Core.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	byAlias := map[string]store.Server{}
	all, _ := stB.Servers(ctx)
	for _, s := range all {
		byAlias[s.Alias] = s
	}
	for _, alias := range []string{"lin", "lin-jump", "lin-key"} {
		s, ok := byAlias[alias]
		if !ok {
			t.Errorf("server %s missing after import", alias)
			continue
		}
		t.Logf("imported %s (id %s): auth=%s key=%q jump=%q fp=%q", alias, s.ID, s.AuthType, s.KeyPath, s.JumpID, s.HostKeyFP)
		if got := linShOn(t, envB, s.ID, "echo B-$(id -un)@$(hostname)"); got != "B-root@cloud" {
			t.Errorf("after import %s: %q", alias, got)
		}
	}
	_ = secB
	// the private key comes back inside the keychain, not as a file
	if s := byAlias["lin-key"]; s.KeyPath != core.KeyInKeychain {
		t.Errorf("restored key location: %q", s.KeyPath)
	}
	if j, ok := envB.Core.Server(byAlias["lin-jump"].JumpID); !ok || j.Alias != "lin" {
		t.Errorf("jump relation lost or points elsewhere: %q", byAlias["lin-jump"].JumpID)
	}
	// a plain (no password) export carries no credentials: the import cannot connect without them
	plain := filepath.Join(t.TempDir(), "plain.json")
	if _, err := Default(envA).Call(ctx, c, "data.export", mustJSON(map[string]any{"path": plain})); err != nil {
		t.Fatal(err)
	}
	pb, _ := os.ReadFile(plain)
	if strings.Contains(string(pb), pass) || strings.Contains(string(pb), "PRIVATE KEY") {
		t.Errorf("plain export holds credentials")
	}
	removeKey()
}

// linShOn runs a command on the host through server id of env.
func linShOn(t *testing.T, env *Env, id, command string) string {
	t.Helper()
	tg, err := env.Core.Resolve(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r, err := env.Core.Pool.Exec(ctx, tg, command, nil, nil)
	if err != nil {
		t.Logf("%s: %v", id, err)
		return "ERR " + err.Error()
	}
	return strings.TrimSpace(string(r.Stdout))
}
