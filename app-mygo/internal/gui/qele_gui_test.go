package gui

// Real sudo through the GUI paths: the batch sheet's root switch (a template with root: true is elevated, a custom
// command never is) and guiExec (the in-app assistant's Command / Template). Uses the dev fleet's ubuntu container: the
// user qelenopw (key login, passwordless sudo) and qelepw on the extra sshd <container ip>:2222 (password login, sudo
// needs that password). Skipped when they are not there (setup in sshx/qele_fleet_test.go).

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

const qelePW = `Qe1e-Pw'S3cret "$x`

func qeleApp(t *testing.T, pw string) *App {
	t.Helper()
	keyPath, _ := filepath.Abs("../../../dev/keys/id_ed25519")
	if _, err := os.Stat(keyPath); err != nil {
		t.Skip("dev fleet key not found")
	}
	out, err := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", "vpsm-fleet-ubuntu-1").Output()
	ip := strings.TrimSpace(string(out))
	if err != nil || ip == "" {
		t.Skip("fleet not running")
	}
	if o, err := exec.Command("docker", "exec", "vpsm-fleet-ubuntu-1", "sh", "-c", `id qelepw >/dev/null && printf "qelepw:%s\n" "$1" | chpasswd`, "sh", qelePW).CombinedOutput(); err != nil {
		t.Skipf("qelepw is not set up: %v %s", err, o)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	secrets := &core.MemSecrets{}
	for i, s := range []store.Server{
		{ID: "q-nopw", Alias: "q-nopw", Host: "127.0.0.1", Port: 2202, Username: "qelenopw", AuthType: "key", KeyPath: keyPath},
		{ID: "q-pw", Alias: "q-pw", Host: ip, Port: 2222, Username: "qelepw", AuthType: "password"},
	} {
		s.Sort = i
		if err := st.SaveServer(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	secrets.Set(core.SecretKey("q-pw", "password"), []byte(pw))
	c := core.New(core.Options{Store: st, Secrets: secrets, Background: time.Hour})
	t.Cleanup(c.Close)
	a := New(c)
	a.isDark = func() bool { return false }
	ch := make(chan func(), 64)
	updates[a] = ch
	a.testUpdate = func(fn func()) { ch <- fn }
	if err := a.Load(ctx); err != nil {
		t.Fatal(err)
	}
	snaps := map[string]monitor.Snapshot{}
	for _, id := range []string{"q-nopw", "q-pw"} {
		si := &remote.Sysinfo{Pkg: "apt-get"}
		si.OS.Name = "ubuntu"
		snaps[id] = monitor.Snapshot{ID: id, Status: monitor.OK, Sysinfo: si}
	}
	a.apply(snaps)
	if err := templates.Save(ctx, st, templates.Template{ID: "qele-uid", Name: "qele uid", Group: "测试", Risk: "medium", Root: true,
		Scripts: map[string]string{"linux": "echo uid=$(id -u) user=$(id -un)\n"}}); err != nil {
		t.Fatal(err)
	}
	if err := templates.Save(ctx, st, templates.Template{ID: "qele-uid-plain", Name: "qele uid plain", Group: "测试", Risk: "medium",
		Scripts: map[string]string{"linux": "echo uid=$(id -u) user=$(id -un)\n"}}); err != nil {
		t.Fatal(err)
	}
	return a
}

func qeleRunBatch(t *testing.T, a *App, b *batchSheet) {
	t.Helper()
	b.canary = false
	a.startBatch(b)
	deadline := time.After(40 * time.Second)
	for b.phase != "done" {
		select {
		case fn := <-updates[a]:
			fn()
		case <-deadline:
			t.Fatalf("batch did not finish: %s", b.phase)
		}
	}
	if b.phase != "done" {
		t.Fatalf("batch did not finish: %s", b.phase)
	}
}

func qeleSelect(t *testing.T, a *App, tplID string) *batchSheet {
	t.Helper()
	a.openBatch([]string{"q-nopw", "q-pw"})
	b := a.batch
	if tplID == "" {
		b.tplIdx = len(b.tpls)
		b.custom = "echo uid=$(id -u) user=$(id -un)"
		return b
	}
	for i, tp := range b.tpls {
		if tp.ID == tplID {
			b.tplIdx = i
			return b
		}
	}
	t.Fatalf("no template %s", tplID)
	return nil
}

// The root switch of the batch: a template that says root: true runs as root on both a passwordless-sudo login and a
// password-sudo login; the same script without the flag, and a custom command, run as the login user.
func TestQeleBatchRootSwitch(t *testing.T) {
	a := qeleApp(t, qelePW)
	cases := []struct {
		name, tpl string
		root      bool
	}{{"root template", "qele-uid", true}, {"plain template", "qele-uid-plain", false}, {"custom command", "", false}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := qeleSelect(t, a, c.tpl)
			qeleRunBatch(t, a, b)
			for id, user := range map[string]string{"q-nopw": "qelenopw", "q-pw": "qelepw"} {
				it := b.items[id]
				out := string(it.output)
				if it.status != "ok" {
					t.Fatalf("%s: status %v err %q out %q", id, it.status, it.err, out)
				}
				if c.root && !strings.Contains(out, "uid=0 user=root") {
					t.Errorf("%s: not root: %q", id, out)
				}
				if !c.root && !strings.Contains(out, "user="+user) {
					t.Errorf("%s: not the login user: %q", id, out)
				}
				if strings.Contains(out, "S3cret") || strings.Contains(it.err, "S3cret") {
					t.Errorf("%s: password in the result", id)
				}
			}
		})
	}
}

// A wrong stored password must not leak into the batch result or its history, and the script still gets its (login user)
// run, which shows what was lacked.
func TestQeleBatchWrongPasswordLeaksNothing(t *testing.T) {
	a := qeleApp(t, "Wr0ng'pw S3cretX")
	b := qeleSelect(t, a, "qele-uid")
	qeleRunBatch(t, a, b)
	it := b.items["q-pw"]
	if it == nil {
		t.Fatal("no item")
	}
	if strings.Contains(string(it.output), "uid=0") {
		t.Fatalf("a wrong password gave root: %q", it.output)
	}
	if !strings.Contains(string(it.output), "user=qelepw") && it.err == "" {
		t.Errorf("neither a login-user run nor an error: %q", it.output)
	}
	all := string(it.output) + it.err
	if strings.Contains(all, "S3cretX") || strings.Contains(all, "Wr0ng") {
		t.Fatalf("the password is in the result: %q", all)
	}
	job, runs, err := a.Core.Store.GetJob(context.Background(), b.jobID)
	if err != nil {
		t.Fatal(err)
	}
	if blob := strings.Join(func() (s []string) {
		s = append(s, job.Command, job.Title)
		for _, r := range runs {
			s = append(s, r.Output)
		}
		return
	}(), "\n"); strings.Contains(blob, "S3cretX") || strings.Contains(blob, "Wr0ng") {
		t.Fatalf("the password is in the history: %q", blob)
	}
}

// guiExec (the in-app assistant): Command is never elevated, Template is when the template says root.
func TestQeleGuiExecCommandAndTemplate(t *testing.T) {
	a := qeleApp(t, qelePW)
	ex := guiExec{a}
	ctx := context.Background()
	for id, user := range map[string]string{"q-nopw": "qelenopw", "q-pw": "qelepw"} {
		r, err := ex.Command(ctx, id, "id -un; echo 'quote'\"d\" $HOME")
		if err != nil || !strings.Contains(r.Output, user) || strings.Contains(r.Output, "root") {
			t.Fatalf("%s command: %v %+v", id, err, r)
		}
		r, err = ex.Template(ctx, id, "qele-uid", nil)
		if err != nil || r.ExitCode != 0 || !strings.Contains(r.Output, "uid=0 user=root") {
			t.Fatalf("%s root template: %v %+v", id, err, r)
		}
		r, err = ex.Template(ctx, id, "qele-uid-plain", nil)
		if err != nil || !strings.Contains(r.Output, "user="+user) {
			t.Fatalf("%s plain template: %v %+v", id, err, r)
		}
		if strings.Contains(r.Output, "S3cret") {
			t.Fatalf("password in output")
		}
	}
	// guiExec reads the package family from the real monitor
	for d := time.Now().Add(40 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		if sn, ok := a.Core.Monitor.Snapshot("q-pw"); ok && sn.Sysinfo != nil && sn.Sysinfo.PkgFamily() != "" {
			break
		} else if time.Now().After(d) {
			t.Skip("the monitor did not identify q-pw in time")
		}
		a.Core.Monitor.Refresh("q-pw")
	}
	// the built-in install template needs root and its parameter has a non-ASCII name
	r, err := ex.Template(ctx, "q-pw", "install", map[string]any{"包名": "tree"})
	if err != nil || r.ExitCode != 0 {
		t.Fatalf("install via guiExec: %v %+v", err, r)
	}
	exec.Command("docker", "exec", "vpsm-fleet-ubuntu-1", "sh", "-c", "apt-get remove -y -qq tree >/dev/null 2>&1; true").Run()
}
