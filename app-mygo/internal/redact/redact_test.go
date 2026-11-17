package redact

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/vpsmaster/shared"
)

type vector struct {
	Name    string   `json:"name"`
	Servers []Server `json:"servers"`
	Inputs  []string `json:"inputs"`
	Outputs []string `json:"outputs"`
	Count   int      `json:"count"`
}

func TestSharedVectors(t *testing.T) {
	rules, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	data, err := shared.TestData.ReadFile("testdata/redact/cases.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	n := 0
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var v vector
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		n++
		t.Run(v.Name, func(t *testing.T) {
			s := rules.NewSession(v.Servers)
			total := 0
			for i, in := range v.Inputs {
				out, c := s.Redact(in)
				total += c
				if out != v.Outputs[i] {
					t.Errorf("input %d\n got: %q\nwant: %q", i, out, v.Outputs[i])
				}
			}
			if total != v.Count {
				t.Errorf("count = %d, want %d", total, v.Count)
			}
		})
	}
	if n == 0 {
		t.Fatal("no vectors")
	}
}

func TestRestore(t *testing.T) {
	rules, _ := Default()
	s := rules.NewSession([]Server{{Alias: "fra-db-01", IP: "203.0.113.41", Password: "Xk29!pq7Lm"}})
	red, _ := s.Redact("ssh from 198.51.100.200 to 203.0.113.41 with Xk29!pq7Lm")
	if red != "ssh from ‹IP_1› to ‹fra-db-01.ip› with ‹fra-db-01.password›" {
		t.Fatalf("unexpected redaction %q", red)
	}
	got, err := s.Restore("fail2ban-client set sshd banip ‹IP_1› # on ‹fra-db-01.ip›")
	if err != nil || got != "fail2ban-client set sshd banip 198.51.100.200 # on 203.0.113.41" {
		t.Fatalf("restore = %q, %v", got, err)
	}
	if _, err := s.Restore("echo ‹fra-db-01.password›"); !errors.As(err, new(ErrSecretPlaceholder)) {
		t.Fatalf("secret restore err = %v", err)
	}
	if _, err := s.Restore("ping ‹IP_9›"); !errors.As(err, new(ErrUnknownPlaceholder)) {
		t.Fatalf("unknown restore err = %v", err)
	}
}
