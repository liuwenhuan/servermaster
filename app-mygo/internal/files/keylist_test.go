package files

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/risk"
)

const (
	klKeyA = "AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	klKeyB = "AAAAC3NzaC1lZDI1NTE5AAAAIGa7yM+2cWf0uFbDHyxJqwpZk2cGJ3n0c5KQh5Qk5pYb"
)

func TestKeyListKind(t *testing.T) {
	for p, want := range map[string]string{
		"/root/.ssh/authorized_keys":                        KeyListAuthorized,
		"/home/bob/.ssh/authorized_keys2":                   KeyListAuthorized,
		`C:\ProgramData\ssh\administrators_authorized_keys`: KeyListAuthorized,
		"/etc/ssh/authorized_keys.d/bob":                    KeyListAuthorized,
		"/home/BOB/.SSH/Authorized_Keys":                    KeyListAuthorized,
		"/home/bob/.ssh/known_hosts":                        KeyListKnownHosts,
		"/home/bob/.ssh/known_hosts.old":                    KeyListKnownHosts,
		"/etc/ssh/ssh_known_hosts":                          "", // not a name we protect: no known_hosts prefix
		"/home/bob/.ssh/config":                             "",
		"/etc/nginx/nginx.conf":                             "",
		"/home/bob/authorized_keys_notes/readme":            KeyListAuthorized,
		"/var/lib/misc/known_hosts/readme":                  KeyListKnownHosts,
	} {
		if got := KeyListKind(p); got != want {
			t.Errorf("KeyListKind(%q) = %q, want %q", p, got, want)
		}
	}
	if l, ok := KeyListCap("/tmp/x", "/root/.ssh/authorized_keys"); !ok || l != L1 {
		t.Errorf("cap: %v %v", l, ok)
	}
	if _, ok := KeyListCap("/tmp/x"); ok {
		t.Error("cap on an ordinary path")
	}
}

func TestSummarizeAuthorizedKeysHasNoCommentsOrOptions(t *testing.T) {
	raw := "# managed by alice@laptop\n\n" +
		"ssh-ed25519 " + klKeyA + " alice@laptop.corp.example\n" +
		`command="/usr/bin/backup",from="10.1.2.3" ssh-ed25519 ` + klKeyB + " backup@db-7.internal\n" +
		"ssh-ed25519 " + klKeyA + " alice-again\n" +
		"not a key line\n"
	s := SummarizeKeyList(KeyListAuthorized, []byte(raw))
	if s.Lines != 6 || s.Entries != 3 || s.Comments != 2 || s.Unparsed != 1 || s.WithOptions != 1 || len(s.Fingerprints) != 2 {
		t.Fatalf("%+v", s)
	}
	b, _ := json.Marshal(s.Data())
	out := string(b)
	for _, leak := range []string{"alice", "laptop", "corp.example", "backup", "db-7", "10.1.2.3", klKeyA, klKeyB, "command="} {
		if strings.Contains(out, leak) {
			t.Errorf("the summary leaks %q: %s", leak, out)
		}
	}
	for _, fp := range s.Fingerprints {
		if !strings.HasPrefix(fp, "SHA256:") || len(fp) != len("SHA256:")+43 {
			t.Errorf("fingerprint %q", fp)
		}
	}
}

func TestSummarizeKnownHosts(t *testing.T) {
	raw := "|1|abcdefghijklmnopqrstuvwxyz0=|abcdefghijklmnopqrstuvwxyz1= ssh-ed25519 " + klKeyA + "\r\n" +
		"db.internal.example,10.0.0.7 ssh-ed25519 " + klKeyB + " note\r\n" +
		"@cert-authority *.corp.example ssh-ed25519 " + klKeyA + "\r\n"
	s := SummarizeKeyList(KeyListKnownHosts, []byte(raw))
	if s.Entries != 3 || s.Hashed != 1 || s.Markers != 1 || s.KeyTypes["ssh-ed25519"] != 3 {
		t.Fatalf("%+v", s)
	}
	b, _ := json.Marshal(s.Data())
	for _, leak := range []string{"db.internal", "10.0.0.7", "corp.example", "note", "|1|"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("leaks %q: %s", leak, b)
		}
	}
}

func TestDiffFingerprints(t *testing.T) {
	a := SummarizeKeyList(KeyListAuthorized, []byte("ssh-ed25519 "+klKeyA+" x\n"))
	b := SummarizeKeyList(KeyListAuthorized, []byte("ssh-ed25519 "+klKeyA+" y\nssh-ed25519 "+klKeyB+" z\n"))
	d := DiffFingerprints(a, b)
	if d["keys_in_both"] != 1 || d["keys_only_local"] != 0 || d["keys_only_remote"] != 1 {
		t.Fatalf("%v", d)
	}
}

func TestTargetRiskTakesTheHigherOne(t *testing.T) {
	if TargetRisk("/tmp/x", "/etc/sudoers.d/x", false, false) != risk.High {
		t.Error("a link into /etc")
	}
	if TargetRisk("/etc/x", "/tmp/y", false, false) != risk.High {
		t.Error("the literal path counts too")
	}
	if TargetRisk("/tmp/x", "/srv/y", false, false) != risk.Medium {
		t.Error("two ordinary paths")
	}
	if TargetRisk("/tmp/x", "/srv/y", false, true) != risk.High {
		t.Error("overwrite")
	}
	if TargetRisk("/tmp/x", "", false, false) != risk.Medium {
		t.Error("unresolved")
	}
	if TargetRisk(`C:\Temp\x`, `C:\ProgramData\ssh\sshd_config`, true, false) != risk.High {
		t.Error("windows junction into ProgramData\\ssh")
	}
}

func TestKeyListAttachmentsStopAtL1(t *testing.T) {
	dir := t.TempDir()
	ssh := filepath.Join(dir, ".ssh")
	os.MkdirAll(ssh, 0o755)
	p := filepath.Join(ssh, "authorized_keys")
	os.WriteFile(p, []byte("ssh-ed25519 "+klKeyA+" alice@laptop\n"), 0o600)
	// the same content under an innocent name behind a link is caught by the real name
	os.Symlink(p, filepath.Join(dir, "notes.txt"))
	// and the other way round: an authorized_keys name that is a link to an ordinary file
	plain := filepath.Join(dir, "plain.txt")
	os.WriteFile(plain, []byte("hello\n"), 0o644)
	os.Symlink(plain, filepath.Join(dir, "authorized_keys"))

	s := NewSet(DefaultLimits())
	for _, path := range []string{p, filepath.Join(dir, "notes.txt"), filepath.Join(dir, "authorized_keys")} {
		added, errs := s.Add(path)
		if len(errs) > 0 {
			t.Fatal(errs[0])
		}
		a := added[0]
		if a.KeyList != KeyListAuthorized || a.HardDeny {
			t.Fatalf("%s: %+v", path, a)
		}
		if err := s.SetLevel(a.ID, L2); !errors.Is(err, ErrLevel) {
			t.Fatalf("%s: L2 allowed: %v", path, err)
		}
		if err := s.SetLevel(a.ID, L1); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Inspect(a.ID); err != nil {
			t.Fatalf("L1 summary must work: %v", err)
		}
		if _, err := s.Peek(a.ID, PeekOptions{Head: 5}); !errors.Is(err, ErrLevel) {
			t.Fatalf("peek: %v", err)
		}
		if a.ModelView()["max_level"] != "L1" {
			t.Fatalf("the model is told: %v", a.ModelView())
		}
	}
	// a restored chat cannot bring back an L2 grant
	s2 := NewSet(DefaultLimits())
	s2.Restore([]Meta{{ID: "f1", Name: "authorized_keys", Path: p, Level: L2, Kind: KindText}})
	if a, _ := s2.Get("f1"); a.Level != L1 {
		t.Fatalf("restored level %v", a.Level)
	}
	// an ordinary file is not affected
	other := filepath.Join(dir, "other.txt")
	os.WriteFile(other, []byte("something else\n"), 0o644)
	added, _ := s.Add(other)
	if err := s.SetLevel(added[0].ID, L2); err != nil {
		t.Fatal(err)
	}
}
