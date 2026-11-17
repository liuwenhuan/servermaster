package share

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/vpsmaster/shared"
)

// go test ./internal/share -update rewrites the snapshots in shared/testdata/share.
var update = flag.Bool("update", false, "rewrite shared snapshots")

type snapCase struct {
	Name    string  `json:"name"`
	Kind    string  `json:"kind"` // test | batch
	Input   string  `json:"input"`
	Options Options `json:"options"`
}

func TestSnapshots(t *testing.T) {
	raw, err := shared.TestData.ReadFile("testdata/share/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []snapCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			in, err := shared.TestData.ReadFile("testdata/share/" + c.Input)
			if err != nil {
				t.Fatal(err)
			}
			var got string
			switch c.Kind {
			case "test":
				var r TestReport
				if err := json.Unmarshal(in, &r); err != nil {
					t.Fatal(err)
				}
				got = Test(r, c.Options)
			case "batch":
				var r BatchReport
				if err := json.Unmarshal(in, &r); err != nil {
					t.Fatal(err)
				}
				got = Batch(r, c.Options)
			}
			file := c.Name + "." + c.Options.Format
			if *update {
				dst := filepath.Join("..", "..", "..", "shared", "testdata", "share", file)
				if err := os.WriteFile(dst, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := shared.TestData.ReadFile("testdata/share/" + file)
			if err != nil {
				t.Fatalf("missing snapshot %s (run with -update)", file)
			}
			if got != string(want) {
				t.Errorf("snapshot %s differs\n--- got\n%s\n--- want\n%s", file, got, want)
			}
		})
	}
}

func TestWidthAndPad(t *testing.T) {
	if Width("香港 · DMIT") != 11 || Width("abc") != 3 || Width("（UTC+8）") != 9 {
		t.Fatal(Width("香港 · DMIT"), Width("（UTC+8）"))
	}
	if Pad("节点", 6, false) != "节点  " || Pad("12", 4, true) != "  12" {
		t.Fatal("pad")
	}
}
