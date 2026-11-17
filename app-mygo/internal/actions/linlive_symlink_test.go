package actions

// Live test of the symbolic-link and authorized_keys rules (spec/design/assistant-files.md sections 9 and 10) against
// real SSH paths on the Linux host. Nothing is written outside /root/vpsm-qa-ops: the writes through links that lead
// to /etc or /root/.ssh are only taken as far as the approval, which then says no. Needs LIN_HOST and LIN_KEY.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

type liveResolver struct {
	factResolver
	save string
}

func (r liveResolver) Output(context.Context, string) (string, error) { return r.save, nil }

func TestLinLiveSymlinks(t *testing.T) {
	env := linKeyEnv(t)
	base := linOps + "/sl"
	linSh(t, env, "rm -rf "+base+"; mkdir -p "+base+"/data "+base+"/data2 "+base+"/h/.ssh")
	t.Cleanup(func() { linSh(t, env, "rm -rf "+linOps) })
	linSh(t, env, "cd "+base+" && echo target-content > data/target.txt && echo orig > data/race1.txt && echo other2 > data2/race2.txt && "+
		"ln -s /etc link_etc && ln -s /root/.ssh link_ssh && ln -s data/target.txt rel && ln -s b a && ln -s c b && ln -s data/target.txt c && "+
		"ln -s loop2 loop1 && ln -s loop1 loop2 && ln -s data/nothere.txt dangling && ln -s data dirlink && ln -s /root/.ssh/authorized_keys innocuous && "+
		"ln -s /etc/hostname link_hostname && ln -s /etc/shadow link_shadow && ln -s data/race1.txt link_race && "+
		"printf -- '-----BEGIN OPENSSH PRIVATE KEY-----\\nAAAAfake\\n-----END OPENSSH PRIVATE KEY-----\\n' > data/id_ed25519 && ln -s data/id_ed25519 notes.txt && "+
		"printf 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFAKEKEYFAKEKEYFAKEKEYFAKEKEYFAKEKEYFAKEKEYFAKE SECRETCOMMENT@laptop\\ncommand=\"/bin/true\",from=\"1.2.3.4\" ssh-rsa AAAAB3NzaC1yc2EAAAAFAKE OPTCOMMENT\\n' > data/authorized_keys2 && cp data/authorized_keys2 data/administrators_authorized_keys && mkdir -p data/authorized_keys.d && cp data/authorized_keys2 data/authorized_keys.d/extra && "+
		"printf 'secret-host.example.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFAKEKEYFAKEKEYFAKEKEYFAKEKEYFAKEKEYFAKEKEYFAKE\\n' > data/known_hosts && "+
		"printf 'Host jump\\n  HostName 10.9.8.7\\n  User deploy\\n  IdentityFile ~/.ssh/key\\n  password=hunter2-secret\\n' > h/.ssh/config")
	ctx := context.Background()
	rem := linRemote(t, env)
	// key lists with real keys, a comment and options on the host (made here, never the real keys of the host)
	kd := t.TempDir()
	var lines []string
	for i, c := range []string{"SECRETCOMMENT@laptop", "OPTCOMMENT"} {
		kf := filepath.Join(kd, "k"+string(rune('a'+i)))
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", c, "-f", kf).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		pub, _ := os.ReadFile(kf + ".pub")
		l := strings.TrimSpace(string(pub))
		if i == 1 {
			l = `command="/bin/true",from="1.2.3.4" ` + l
		}
		lines = append(lines, l)
	}
	keys := strings.Join(lines, "\n") + "\n"
	linSh(t, env, "cd "+base+"/data && printf '%s' "+shq(keys)+" > authorized_keys2 && cp authorized_keys2 administrators_authorized_keys && cp authorized_keys2 authorized_keys.d/extra")

	// 1. ResolvePath against readlink
	t.Log("== ResolvePath")
	for _, name := range []string{"rel", "a", "dirlink/target.txt", "dirlink/newfile.txt", "dangling", "link_etc", "link_etc/hostname", "link_etc/nope/x", "innocuous", "link_ssh/authorized_keys", "data/../rel", "./rel/", "link_race"} {
		p := base + "/" + name
		got, err := transfer.ResolvePath(ctx, rem, p, false)
		want := linSh(t, env, "readlink -m "+shq(p))
		t.Logf("%-26s -> %-48s linked=%v hops=%d err=%v   readlink -m: %s", name, got.Path, got.Linked, got.Hops, err, want)
		if err != nil || got.Path != strings.TrimSuffix(want, "/") {
			t.Errorf("%s: %q (%v) vs readlink %q", name, got.Path, err, want)
		}
	}
	for _, name := range []string{"loop1", "loop1/x", "loop2"} {
		_, err := transfer.ResolvePath(ctx, rem, base+"/"+name, false)
		t.Logf("%-26s loop: %v", name, err)
		if !errors.Is(err, transfer.ErrLinkLoop) {
			t.Errorf("%s: not a loop error: %v", name, err)
		}
	}
	for _, p := range []string{"relative/path", "/tmp/a\nb", ""} {
		if _, err := transfer.ResolvePath(ctx, rem, p, false); err == nil {
			t.Errorf("%q resolved", p)
		}
	}

	// 2. the actions
	set := files.NewSet(files.DefaultLimits())
	dir := t.TempDir()
	saveTo := filepath.Join(dir, "saved.out")
	res := liveResolver{factResolver{set}, saveTo}
	env.Files = res
	local := filepath.Join(dir, "my.txt")
	os.WriteFile(local, []byte("my local content\n"), 0o644)
	added, errs := set.Add(local)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	fid := added[0].ID
	set.SetLevel(fid, files.L2)

	type call struct {
		res  Result
		err  error
		reqs []Request
	}
	do := func(name string, args map[string]any, approve func(Request) error, auto bool) call {
		raw, _ := json.Marshal(args)
		var c call
		cl := Caller{Source: "assistant", Files: res, Redact: linRedactor(), Approve: func(_ context.Context, r Request) error {
			c.reqs = append(c.reqs, r)
			if approve != nil {
				return approve(r)
			}
			return nil
		}}
		if auto {
			// automatic approval of everything, but only for what lies in my own folder
			cl.Auto = func(r Request) bool {
				return r.Preview != nil && strings.HasPrefix(r.Preview.RemotePath, base+"/data/")
			}
		}
		c.res, c.err = Default(env).Call(ctx, cl, name, raw)
		return c
	}
	deny := func(Request) error { return ErrDenied }
	show := func(label string, c call) {
		for _, r := range c.reqs {
			pv := Preview{}
			if r.Preview != nil {
				pv = *r.Preview
			}
			t.Logf("%s: asked level=%v always_ask=%v path_risk=%q remote=%q\n      describe=%q notes=%v", label, r.Level, pv.AlwaysAsk, pv.PathRisk, pv.RemotePath, r.Describe, pv.Notes)
		}
		d, _ := json.Marshal(c.res.Data)
		s := string(d)
		if len(s) > 700 {
			s = s[:700] + "…"
		}
		t.Logf("%s: err=%v summary=%q data=%s", label, c.err, c.res.Summary, s)
	}
	up := func(name string, extra map[string]any) map[string]any {
		m := map[string]any{"file": fid, "servers": []string{"lin"}, "remote_path": base + "/" + name}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	t.Log("== writes: only as far as the approval for links into system places")
	for _, name := range []string{"link_etc/vpsm-qa-new.conf", "link_ssh/vpsm-qa-new", "innocuous", "link_shadow"} {
		c := do("file.upload", up(name, map[string]any{"overwrite": name == "innocuous" || name == "link_shadow"}), deny, false)
		show("upload "+name, c)
		if len(c.reqs) == 0 || c.reqs[0].Level < risk.High {
			t.Errorf("upload via %s was not rated high: %+v", name, c.reqs)
		} else if !strings.Contains(c.reqs[0].Describe, "符号链接") && (c.reqs[0].Preview == nil || !strings.Contains(strings.Join(c.reqs[0].Preview.Notes, " ")+c.reqs[0].Preview.RemotePath, "符号链接")) {
			t.Errorf("the approval for %s does not mention the link", name)
		}
	}
	if linSh(t, env, "ls /etc/vpsm-qa-new.conf /root/.ssh/vpsm-qa-new 2>&1 | grep -vc 'No such'") != "0" {
		t.Errorf("something was written below /etc or /root/.ssh")
	}
	c := do("file.deploy_config", map[string]any{"file": fid, "servers": []string{"lin"}, "remote_path": base + "/link_etc/ntp.conf"}, deny, false)
	show("deploy via link_etc", c)
	c = do("file.upload", up("loop1", map[string]any{"overwrite": true}), deny, false)
	show("upload to a loop", c)
	if c.err == nil || len(c.reqs) != 0 {
		t.Errorf("a loop link must be refused without asking: %v %d", c.err, len(c.reqs))
	}
	c = do("file.upload", up("dangling", map[string]any{"overwrite": true}), func(Request) error { return nil }, false)
	show("upload to a dangling link (inside my folder)", c)
	t.Logf("dangling target now: %s", linSh(t, env, "ls -la "+base+"/data | grep nothere; cat "+base+"/data/nothere.txt"))
	c = do("file.upload", up("dirlink/newfile.txt", nil), func(Request) error { return nil }, false)
	show("new file below a linked directory", c)
	t.Logf("landed at: %s", linSh(t, env, "cat "+base+"/data/newfile.txt; ls -la "+base+"/dirlink/newfile.txt"))
	c = do("file.upload", up("rel", map[string]any{"overwrite": true}), func(Request) error { return nil }, false)
	show("upload over a relative link", c)

	t.Log("== approval, then the link moves")
	h1 := linSh(t, env, "sha256sum "+base+"/data/race1.txt "+base+"/data2/race2.txt")
	c = do("file.upload", up("link_race", map[string]any{"overwrite": true}), func(Request) error {
		linSh(t, env, "ln -sfn data2/race2.txt "+base+"/link_race")
		return nil
	}, false)
	show("upload, link moved after approval", c)
	h2 := linSh(t, env, "sha256sum "+base+"/data/race1.txt "+base+"/data2/race2.txt")
	if h1 != h2 || !strings.Contains(linJSON(c.res.Data), `"status":"failed"`) {
		t.Errorf("the link moved after approval but the write went on: err=%v\n%s\n%s", c.err, h1, h2)
	}

	t.Log("== reads")
	c = do("file.diff", map[string]any{"file": fid, "server": "lin", "remote_path": base + "/link_hostname"}, nil, false)
	show("diff via a link to /etc/hostname", c)
	c = do("file.diff", map[string]any{"file": fid, "server": "lin", "remote_path": base + "/notes.txt"}, nil, false)
	show("diff, harmless name -> private key", c)
	if c.err == nil {
		t.Errorf("a link to a private key was compared")
	}
	c = do("file.diff", map[string]any{"file": fid, "server": "lin", "remote_path": base + "/link_shadow"}, nil, false)
	show("diff via link to /etc/shadow", c)
	if c.err == nil {
		t.Errorf("a link to /etc/shadow was compared")
	}
	c = do("file.diff", map[string]any{"file": fid, "server": "lin", "remote_path": base + "/loop1"}, nil, false)
	show("diff of a loop", c)
	if c.err == nil {
		t.Errorf("a loop was read")
	}
	c = do("file.diff", map[string]any{"file": fid, "server": "lin", "remote_path": base + "/dangling2"}, nil, false)
	show("diff of a missing file", c)
	for _, name := range []string{"notes.txt", "loop1", "link_shadow"} {
		c = do("file.download", map[string]any{"servers": []string{"lin"}, "remote_path": base + "/" + name, "save_to": "@save"}, nil, false)
		show("download "+name, c)
		if c.err == nil {
			t.Errorf("download of %s worked", name)
		}
	}
	os.Remove(saveTo)
	c = do("file.download", map[string]any{"servers": []string{"lin"}, "remote_path": base + "/rel", "save_to": "@save"}, nil, false)
	show("download via a relative link", c)
	if b, _ := os.ReadFile(saveTo); string(b) != "my local content\n" {
		t.Errorf("downloaded %q", b)
	}

	t.Log("== authorized_keys / known_hosts / ssh config for the assistant")
	forbidden := []string{"deepin@", "vpsm-qa-temp", "SECRETCOMMENT", "OPTCOMMENT", "command=", "from=", "AAAAC3Nza", "AAAAB3Nza", "browser-arcade", "secret-host"}
	check := func(label string, c call) {
		show(label, c)
		d, _ := json.Marshal(c.res.Data)
		all := string(d) + c.res.Summary
		for _, f := range forbidden {
			if strings.Contains(all, f) {
				t.Errorf("%s: %q appears in the answer", label, f)
			}
		}
	}
	for _, p := range []string{"/root/.ssh/authorized_keys", base + "/innocuous", base + "/link_ssh/authorized_keys", base + "/data/authorized_keys2", base + "/data/administrators_authorized_keys", base + "/data/authorized_keys.d/extra", base + "/data/known_hosts"} {
		check("diff "+strings.TrimPrefix(p, base+"/"), do("file.diff", map[string]any{"file": fid, "server": "lin", "remote_path": p}, nil, false))
	}
	c = do("file.diff", map[string]any{"file": fid, "server": "lin", "remote_path": base + "/h/.ssh/config"}, nil, false)
	show("diff of an ssh config (L2, redacted)", c)
	if d, _ := json.Marshal(c.res.Data); strings.Contains(string(d), "hunter2-secret") {
		t.Errorf("the password of the ssh config reached the answer")
	}
	// writes to these names: always high, always asked, even with auto-approval of everything
	for _, p := range []string{base + "/data/authorized_keys2", base + "/data/authorized_keys.d/new"} {
		asked := 0
		cl := do("file.upload", map[string]any{"file": fid, "servers": []string{"lin"}, "remote_path": p, "overwrite": true}, func(Request) error { asked++; return ErrDenied }, true)
		show("upload "+strings.TrimPrefix(p, base+"/")+" (auto-approve on)", cl)
		if asked != 1 {
			t.Errorf("%s: asked %d times with auto-approval on", p, asked)
		}
	}
	if got := linSh(t, env, "grep -c SECRETCOMMENT "+base+"/data/authorized_keys2"); got != "1" {
		t.Errorf("a denied write changed authorized_keys2")
	}
	t.Logf("real authorized_keys untouched: %s", linSh(t, env, "wc -l < /root/.ssh/authorized_keys"))
}
