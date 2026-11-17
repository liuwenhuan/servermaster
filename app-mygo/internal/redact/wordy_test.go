package redact

import "testing"

// Long file paths and names are not keys: the entropy rule used to turn every path of 32+ characters into ‹SECRET_n›.
func TestEntropyRuleSkipsPathsAndNames(t *testing.T) {
	r, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	s := r.NewSession(nil)
	for _, in := range []string{
		"/home/deepin/codework/vpsmaster/app-mygo/build/linux-amd64/servermaster_0.0.1_amd64.deb",
		`C:/Users/deepin/Documents/projects/server-master/build/windows-amd64/ServerMaster.exe`,
		"/usr/lib/x86_64-linux-gnu/libayatana-appindicator3.so.1",
		"some_really_long_configuration_value_name_for_testing",
		"/var/lib/docker/overlay2/merged/etc/nginx/sites-enabled/default",
	} {
		if out, n := s.Redact(in); n != 0 {
			t.Errorf("a path or name was redacted: %q -> %q", in, out)
		}
	}
	for _, key := range []string{
		"Zx8Kq2LmN4pR7tVw9YbC3dFg6HjK1sQ5uX0zA2eB",
		"wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		"ghp_A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8",
	} {
		if out, n := s.Redact("key " + key); n == 0 {
			t.Errorf("a key was not redacted: %q", out)
		}
	}
}
