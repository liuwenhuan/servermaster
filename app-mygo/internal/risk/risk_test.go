package risk

import (
	"bufio"
	"bytes"
	"encoding/json"
	"testing"

	"github.com/vpsmaster/shared"
)

func TestSharedVectors(t *testing.T) {
	r, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	data, err := shared.TestData.ReadFile("testdata/risk/cases.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	n := 0
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var v struct {
			Cmd   string `json:"cmd"`
			Level string `json:"level"`
		}
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		n++
		if got := r.Classify(v.Cmd).String(); got != v.Level {
			t.Errorf("%q: got %s, want %s", v.Cmd, got, v.Level)
		}
	}
	if n == 0 {
		t.Fatal("no vectors")
	}
}
