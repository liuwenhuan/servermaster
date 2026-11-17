package redact

import "testing"

// A secret typed through ask_secret is a known value afterwards: when it shows up in output it is replaced.
func TestAddSecretIsKnown(t *testing.T) {
	r, _ := Default()
	s := r.NewSession(nil)
	ph := s.AddSecret("tYp3d-Pass")
	if ph != "‹SECRET_1›" {
		t.Fatalf("placeholder %q", ph)
	}
	got, n := s.Redact("echo tYp3d-Pass > /root/.pw; cat log: user typed tYp3d-Pass")
	if got != "echo ‹SECRET_1› > /root/.pw; cat log: user typed ‹SECRET_1›" || n != 2 {
		t.Fatalf("redact = %q, %d", got, n)
	}
	if s.AddSecret("tYp3d-Pass") != ph {
		t.Fatal("same value, new placeholder")
	}
	// too short to be a known value (min_known_len): still a placeholder, not replaced everywhere
	s.AddSecret("ab")
	if got, _ := s.Redact("tab ab"); got != "tab ab" {
		t.Fatalf("short secret replaced: %q", got)
	}
}

func TestHideSecrets(t *testing.T) {
	r, _ := Default()
	s := r.NewSession([]Server{{Alias: "db", IP: "203.0.113.41", Password: "hunter2-Pr0d!"}})
	s.AddSecret("typed-Secret9")
	s.Redact("token=zz9Yq81LmX")
	got := s.HideSecrets("mysql -phunter2-Pr0d! -h 203.0.113.41; curl -H 'X: typed-Secret9' -d zz9Yq81LmX")
	want := "mysql -p‹db.password› -h 203.0.113.41; curl -H 'X: ‹SECRET_1›' -d ‹SECRET_2›"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

func TestRedactField(t *testing.T) {
	r, _ := Default()
	s := r.NewSession([]Server{{Alias: "db", IP: "203.0.113.41", Password: "hunter2-Pr0d!"}})
	cases := []struct{ key, in, want string }{
		{"password", "short", "‹SECRET_1›"},
		{"db_password", "hunter2-Pr0d!", "‹db.password›"},
		{"api-key", "‹SECRET_1›", "‹SECRET_1›"},
		{"数据库密码", "abc", "‹SECRET_2›"},
		{"password", "", ""},
		{"password_set", "yes", "yes"},
		{"note", "from 203.0.113.41", "from ‹db.ip›"},
		{"", "token=xyz12345", "token=‹SECRET_3›"},
	}
	for _, c := range cases {
		if got, _ := s.RedactField(c.key, c.in); got != c.want {
			t.Errorf("%s=%q -> %q, want %q", c.key, c.in, got, c.want)
		}
	}
}
