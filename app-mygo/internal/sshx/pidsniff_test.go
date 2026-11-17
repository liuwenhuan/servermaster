package sshx

import "testing"

func TestPidSnifferAfterStartupNoise(t *testing.T) {
	for name, parts := range map[string][]string{
		"first":        {"__VPSM_PID__123\nreal\n"},
		"after noise":  {"bash: /root/.x: No such file\n", "__VPSM_PID__456\n", "real\n"},
		"split marker": {"noise\n__VPSM_P", "ID__789", "\nreal"},
	} {
		p := &pidSniffer{}
		for _, s := range parts {
			p.Write([]byte(s))
		}
		want := map[string][2]any{"first": {123, "real\n"}, "after noise": {456, "bash: /root/.x: No such file\nreal\n"}, "split marker": {789, "noise\nreal"}}[name]
		if p.PID() != want[0] || string(p.Bytes()) != want[1] {
			t.Errorf("%s: pid=%d bytes=%q, want %v", name, p.PID(), p.Bytes(), want)
		}
	}
	// no marker at all (a non-POSIX remote): everything is kept
	p := &pidSniffer{}
	p.Write([]byte("hello\n"))
	if p.PID() != 0 || string(p.Bytes()) != "hello\n" {
		t.Errorf("no marker: %d %q", p.PID(), p.Bytes())
	}
}
