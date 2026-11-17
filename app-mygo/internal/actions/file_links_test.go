package actions

// Symbolic links and key lists (spec/design/assistant-files.md, "符号链接与真实路径" and "authorized_keys 等级策略"):
// the server's links are faked with factRig.links; the real resolver is tested in internal/transfer against a local sh.

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

const (
	lnkKeyA = "AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	lnkKeyB = "AAAAC3NzaC1lZDI1NTE5AAAAIGa7yM+2cWf0uFbDHyxJqwpZk2cGJ3n0c5KQh5Qk5pYb"
)

// callAuto is call with an automatic-approval policy that approves everything (like "auto-approve high risk").
func (r *factRig) callAuto(name string, args map[string]any) (Result, error) {
	r.t.Helper()
	raw, _ := json.Marshal(args)
	c := Caller{Source: "assistant", Files: factResolver{r.set},
		Redact:  func(s string) string { return s },
		Auto:    func(Request) bool { return true },
		Approve: func(_ context.Context, q Request) error { r.asked = append(r.asked, q); return nil }}
	return r.reg.Call(context.Background(), c, name, raw)
}

func TestLinkUploadIsRatedByTheRealPath(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("x.conf", "a=1\n")
	r.links["/tmp/innocent.conf"] = "/etc/sudoers.d/90-x"
	if _, err := r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/tmp/innocent.conf"}); err != nil {
		t.Fatal(err)
	}
	q := r.lastAsked()
	if q.Level != risk.High || q.Preview.PathRisk != "high" {
		t.Fatalf("a link into /etc must be high: %v", q.Level)
	}
	if !strings.Contains(q.Describe, "实际写入 /etc/sudoers.d/90-x") || !strings.Contains(q.Preview.RemotePath, "/tmp/innocent.conf") {
		t.Fatalf("the user must see where it really goes: %q / %q", q.Describe, q.Preview.RemotePath)
	}
	if !strings.Contains(strings.Join(q.Preview.Notes, "|"), "实际写入 /etc/sudoers.d/90-x") {
		t.Fatalf("notes %v", q.Preview.Notes)
	}
	// the transfer gets the real path: nothing is left to follow
	if len(r.puts) != 1 || r.puts[0] != "web-1:/etc/sudoers.d/90-x" {
		t.Fatalf("puts %v", r.puts)
	}
}

func TestLinkBothDirectionsTakeTheHigher(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("x.conf", "a=1\n")
	// literal path is high, the real one is not: still high
	r.links["/etc/app/x.conf"] = "/srv/app/x.conf"
	r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/etc/app/x.conf"})
	if r.lastAsked().Level != risk.High {
		t.Fatalf("the literal path counts: %v", r.lastAsked().Level)
	}
	// both ordinary: medium, but the user is still told about the link
	r.asked = nil
	r.links["/tmp/a.conf"] = "/srv/b.conf"
	r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/tmp/a.conf"})
	q := r.lastAsked()
	if q.Level != risk.Medium || !strings.Contains(q.Describe, "实际写入 /srv/b.conf") {
		t.Fatalf("%v %q", q.Level, q.Describe)
	}
}

func TestLinkParentFolderAndNewFile(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("x.conf", "a=1\n")
	// the target does not exist yet, its folder is a link (the resolver walks up to the part that exists)
	r.links["/srv/site/new.conf"] = "/root/.ssh/new.conf"
	r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/srv/site/new.conf", "make_dirs": true})
	if q := r.lastAsked(); q.Level != risk.High || len(r.puts) != 1 || r.puts[0] != "web-1:/root/.ssh/new.conf" {
		t.Fatalf("%v %v", q.Level, r.puts)
	}
}

func TestLinkLoopAndUnresolvable(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("x.conf", "a=1\n")
	r.loops["/tmp/loop"] = true
	_, err := r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/tmp/loop"})
	if Code(err) != "bad_args" || !strings.Contains(err.Error(), "循环的符号链接") || len(r.puts) != 0 || len(r.asked) != 0 {
		t.Fatalf("a loop is refused before anything is asked or sent: %v %v %v", err, r.puts, r.asked)
	}
	// cannot tell: a write goes on, but as high risk and with a warning; it is written to the literal path
	r.noRsv["/tmp/odd"] = true
	if _, err := r.call("assistant", "file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/tmp/odd"}); err != nil {
		t.Fatal(err)
	}
	q := r.lastAsked()
	if q.Level != risk.High || !strings.Contains(strings.Join(q.Preview.Notes, "|"), "无法确认") || r.puts[len(r.puts)-1] != "web-1:/tmp/odd" {
		t.Fatalf("%v %v %v", q.Level, q.Preview.Notes, r.puts)
	}
}

func TestLinkChangedAfterApprovalStopsTheCall(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("x.conf", "a=1\n")
	r.links["/tmp/l"] = "/srv/ok.conf"
	raw, _ := json.Marshal(map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/tmp/l"})
	c := Caller{Source: "assistant", Files: factResolver{r.set}, Approve: func(context.Context, Request) error {
		r.links["/tmp/l"] = "/etc/passwd" // the link is repointed while the user reads the card
		return nil
	}}
	res, err := r.reg.Call(context.Background(), c, "file.upload", raw)
	b, _ := json.Marshal(res.Data)
	if len(r.puts) != 0 || !strings.Contains(string(b)+errText(err), "批准后指向变了") {
		t.Fatalf("a repointed link must stop the transfer: puts %v res %s err %v", r.puts, b, err)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestLinkDeployConfig(t *testing.T) {
	r := newFactRig(t)
	conf := r.attach("whatever.conf", "Port 22\n")
	r.links["/opt/app/app.conf"] = "/etc/ssh/sshd_config"
	if _, err := r.call("assistant", "file.deploy_config", map[string]any{"file": conf, "servers": []any{"web-1"}, "remote_path": "/opt/app/app.conf"}); err != nil {
		t.Fatal(err)
	}
	q := r.lastAsked()
	if q.Preview.PathRisk != "high" || q.Preview.ConfigType != "sshd" || !strings.Contains(q.Describe, "实际写入 /etc/ssh/sshd_config") {
		t.Fatalf("%+v %q", q.Preview, q.Describe)
	}
	if len(r.deploy) != 1 || r.deploy[0] != "web-1:/etc/ssh/sshd_config:sshd" {
		t.Fatalf("deploy %v", r.deploy)
	}
}

func TestAuthorizedKeysWriteIsHighAndAlwaysAsked(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("keys", "ssh-ed25519 "+lnkKeyA+" me\n")
	for name, c := range map[string]struct{ path, link string }{
		"in .ssh":           {"/home/bob/.ssh/authorized_keys", ""},
		"outside .ssh":      {"/home/bob/authorized_keys2", ""},
		"via a link":        {"/tmp/innocent", "/srv/keys/authorized_keys"},
		"windows admin key": {"/tmp/innocent2", "/ProgramData/ssh/administrators_authorized_keys"},
	} {
		r.asked, r.puts = nil, nil
		if c.link != "" {
			r.links[c.path] = c.link
		}
		// an "approve everything automatically" policy does not cover it: the user is asked
		if _, err := r.callAuto("file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": c.path}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(r.asked) != 1 || r.asked[0].Level != risk.High || !r.asked[0].Preview.AlwaysAsk {
			t.Fatalf("%s: asked %d times, %+v", name, len(r.asked), r.asked)
		}
	}
	// the same policy approves an ordinary upload without asking
	r.asked = nil
	r.callAuto("file.upload", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/srv/ordinary.txt"})
	if len(r.asked) != 0 {
		t.Fatalf("an ordinary upload is covered by the auto policy: %v", len(r.asked))
	}
	// deploy_config too
	r.asked = nil
	r.callAuto("file.deploy_config", map[string]any{"file": id, "servers": []any{"web-1"}, "remote_path": "/home/bob/.ssh/authorized_keys"})
	if len(r.asked) != 1 || !r.asked[0].Preview.AlwaysAsk {
		t.Fatalf("deploy: %d", len(r.asked))
	}
}

func lnkDownload(r *factRig, body string) (called *int) {
	n := 0
	factOps.Download = func(_ context.Context, _ transfer.Remote, remote, local string, o transfer.DownloadOptions) (transfer.DownloadResult, error) {
		n++
		os.WriteFile(local, []byte(body), 0o600)
		return transfer.DownloadResult{LocalPath: local, SHA256: strings.Repeat("ab", 32), Bytes: int64(len(body))}, nil
	}
	return &n
}

func TestLinkDiffRefusesKeysAndUnknowns(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("my.conf", "a=1\n")
	_ = r.set.SetLevel(id, files.L2)
	n := lnkDownload(r, "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n")
	// an innocent name that is a link to a private key: refused by the real name before anything is fetched
	r.links["/tmp/notes.txt"] = "/home/bob/.ssh/id_ed25519"
	if _, err := r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": "/tmp/notes.txt"}); Code(err) != "not_permitted" || *n != 0 {
		t.Fatalf("link to a key: %v (fetched %d)", err, *n)
	}
	// a link to a credential file by name
	r.links["/tmp/c.txt"] = "/home/bob/.aws/credentials"
	if _, err := r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": "/tmp/c.txt"}); Code(err) != "not_permitted" || *n != 0 {
		t.Fatalf("link to credentials: %v", err)
	}
	// the answer cannot be had: no comparison on a guess
	r.noRsv["/tmp/q"] = true
	if _, err := r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": "/tmp/q"}); Code(err) != "not_permitted" || *n != 0 {
		t.Fatalf("unresolvable: %v", err)
	}
	// a loop
	r.loops["/tmp/loop"] = true
	if _, err := r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": "/tmp/loop"}); Code(err) != "bad_args" || *n != 0 {
		t.Fatalf("loop: %v", err)
	}
	// an ordinary link is followed, and the fetched path is the real one
	var fetched string
	factOps.Download = func(_ context.Context, _ transfer.Remote, remote, local string, o transfer.DownloadOptions) (transfer.DownloadResult, error) {
		fetched = remote
		os.WriteFile(local, []byte("a=2\n"), 0o600)
		return transfer.DownloadResult{LocalPath: local, SHA256: strings.Repeat("cd", 32)}, nil
	}
	r.links["/tmp/app.conf"] = "/srv/app/app.conf"
	res, err := r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": "/tmp/app.conf"})
	if err != nil || fetched != "/srv/app/app.conf" {
		t.Fatalf("%v fetched %q", err, fetched)
	}
	if res.Data.(map[string]any)["remote_path_real"] != "/srv/app/app.conf" {
		t.Fatalf("the model is told where it really read: %v", res.Data)
	}
}

func TestDiffAuthorizedKeysGivesOnlyCountsAndFingerprints(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("mine.keys", "ssh-ed25519 "+lnkKeyA+" alice@laptop\n")
	remoteText := "# deploy keys for the payments team\n" +
		"ssh-ed25519 " + lnkKeyA + " alice@laptop.corp.example\n" +
		`command="/usr/bin/restic",from="10.9.8.7" ssh-ed25519 ` + lnkKeyB + " backup@db-7.internal\n"
	lnkDownload(r, remoteText)
	for _, level := range []files.Level{files.L1, files.L2} { // L2 cannot even be set on the attachment: it is not a key list, but the remote is
		_ = r.set.SetLevel(id, level)
		for _, p := range []string{"/root/.ssh/authorized_keys", "/etc/ssh/authorized_keys.d/bob", "/tmp/via-link"} {
			if p == "/tmp/via-link" {
				r.links[p] = "/home/carol/.ssh/authorized_keys"
			}
			res, err := r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": p})
			if err != nil {
				t.Fatalf("%s: %v", p, err)
			}
			b, _ := json.Marshal(res)
			out := string(b)
			for _, leak := range []string{"alice", "laptop", "corp.example", "payments", "backup@", "db-7", "10.9.8.7", "restic", lnkKeyA, lnkKeyB, "differences"} {
				if strings.Contains(out, leak) {
					t.Fatalf("%s leaks %q: %s", p, leak, out)
				}
			}
			for _, want := range []string{`"entries":2`, `"keys_in_both":1`, `"keys_only_remote":1`, "SHA256:"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%s lacks %q: %s", p, want, out)
				}
			}
			if res.Content {
				t.Fatal("no content went to the model")
			}
		}
	}
}

func TestKnownHostsDiffIsAlsoFingerprintsOnly(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("kh.txt", "db.example ssh-ed25519 "+lnkKeyA+"\n")
	lnkDownload(r, "db.internal.example,10.0.0.7 ssh-ed25519 "+lnkKeyA+" mynote\n")
	res, err := r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": "/home/bob/.ssh/known_hosts"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	for _, leak := range []string{"db.internal", "10.0.0.7", "mynote", "db.example"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("leaks %q: %s", leak, b)
		}
	}
	// authorized_keys2 inside .ssh is refused outright (the older, stricter rule for key files in .ssh)
	if _, err := r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": "/home/bob/.ssh/authorized_keys2"}); Code(err) != "not_permitted" {
		t.Fatalf("authorized_keys2: %v", err)
	}
	// the ssh config stays an ordinary readable file
	_ = r.set.SetLevel(id, files.L2)
	lnkDownload(r, "Host web\n  HostName 10.1.1.1\n")
	res, err = r.call("assistant", "file.diff", map[string]any{"file": id, "server": "web-1", "remote_path": "/home/bob/.ssh/config"})
	if err != nil || !res.Content {
		t.Fatalf("ssh config: %v %v", err, res.Content)
	}
}

func TestKeyListAttachmentCannotBePeeked(t *testing.T) {
	r := newFactRig(t)
	id := r.attach("authorized_keys", "ssh-ed25519 "+lnkKeyA+" alice@laptop\n")
	if err := r.set.SetLevel(id, files.L2); err == nil {
		t.Fatal("L2 on a key list")
	}
	if _, err := r.call("assistant", "file.peek", map[string]any{"file": id, "head": 5}); Code(err) != "not_permitted" {
		t.Fatalf("peek: %v", err)
	}
	res, err := r.call("assistant", "file.inspect", map[string]any{"file": id})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(res.Data); strings.Contains(string(b), "alice") {
		t.Fatalf("inspect leaks: %s", b)
	}
}

func TestLinkDownload(t *testing.T) {
	d := newDlcRig(t)
	// a link with an innocent name to a private key: refused by the real name, nothing probed or fetched
	d.links["/tmp/report.txt"] = "/root/.ssh/id_rsa"
	if _, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/tmp/report.txt"}); Code(err) != "not_permitted" || len(d.downs) != 0 {
		t.Fatalf("link to a key: %v", err)
	}
	// a link whose target is fine by name but whose content is a key
	d.links["/tmp/data.txt"] = "/srv/data.txt"
	d.probe = func(p string) (int64, []byte, error) {
		return 40, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nabc"), nil
	}
	if _, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/tmp/data.txt"}); Code(err) != "not_permitted" || len(d.downs) != 0 {
		t.Fatalf("link to a key by content: %v", err)
	}
	d.probe = func(p string) (int64, []byte, error) { return 11, []byte("hello world"), nil }
	// cannot resolve: nothing is fetched on a guess
	d.noRsv["/tmp/odd"] = true
	if _, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/tmp/odd"}); Code(err) != "not_permitted" || len(d.downs) != 0 {
		t.Fatalf("unresolvable: %v", err)
	}
	// a link into /etc is high and says so; the real path is what is fetched
	d.links["/tmp/hosts.txt"] = "/etc/hosts"
	d.asked = nil
	if _, err := d.callAs("assistant", "file.download", map[string]any{"servers": []any{"web-1"}, "remote_path": "/tmp/hosts.txt"}); err != nil {
		t.Fatal(err)
	}
	q := d.lastAsked()
	if q.Level != risk.High || !strings.Contains(q.Describe, "实际读取 /etc/hosts") {
		t.Fatalf("%v %q", q.Level, q.Describe)
	}
	if len(d.downs) != 1 || !strings.Contains(d.downs[0], ":/etc/hosts->") {
		t.Fatalf("downs %v", d.downs)
	}
	// repointed after approval
	d.downs, d.asked = nil, nil
	d.links["/tmp/r.txt"] = "/srv/r.txt"
	raw, _ := json.Marshal(map[string]any{"servers": []any{"web-1"}, "remote_path": "/tmp/r.txt"})
	c := Caller{Source: "assistant", Files: d.res, Approve: func(context.Context, Request) error { d.links["/tmp/r.txt"] = "/etc/shadow"; return nil }}
	res, _ := d.reg.Call(context.Background(), c, "file.download", raw)
	b, _ := json.Marshal(res.Data)
	if len(d.downs) != 0 || !strings.Contains(string(b), "批准后指向变了") {
		t.Fatalf("repointed link: downs %v %s", d.downs, b)
	}
}
