package remote

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/vpsmaster/shared"
)

func TestParseFleetSamples(t *testing.T) {
	files, err := fs.Glob(shared.TestData, "testdata/collect/linux-*-*.txt")
	if err != nil || len(files) == 0 {
		t.Fatalf("no samples: %v", err)
	}
	for _, f := range files {
		out, _ := shared.TestData.ReadFile(f)
		switch {
		case strings.HasSuffix(f, "-collect.txt"):
			c, err := ParseCollect(out)
			if err != nil {
				t.Errorf("%s: %v", f, err)
				continue
			}
			if c.NCPU < 1 || c.Mem.Total <= 0 || c.CPU.Total <= 0 || len(c.Disks) == 0 || c.BootID == "" {
				t.Errorf("%s: implausible %+v", f, c)
			}
		case strings.HasSuffix(f, "-sysinfo.txt"):
			s, err := ParseSysinfo(out)
			if err != nil {
				t.Errorf("%s: %v", f, err)
				continue
			}
			if s.OS.ID == "" || s.PkgFamily() == "" || s.CPU.Count < 1 {
				t.Errorf("%s: implausible %+v", f, s)
			}
		}
	}
}

func TestResultTakesLastMarkerAmongNoise(t *testing.T) {
	out := []byte("warning: x\n__VPSM__{\"a\":1}\nmore\r\n__VPSM__{\"a\":2}\r\n")
	got, err := Result(out)
	if err != nil || string(got) != `{"a":2}` {
		t.Fatalf("got %s, %v", got, err)
	}
	if _, err := Result([]byte("nothing")); err != ErrNoResult {
		t.Fatalf("want ErrNoResult, got %v", err)
	}
}

func TestRatesVectors(t *testing.T) {
	data, _ := shared.TestData.ReadFile("testdata/collect/rates.jsonl")
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var v struct {
			Name string  `json:"name"`
			Prev Collect `json:"prev"`
			Cur  Collect `json:"cur"`
			Want Rates   `json:"want"`
		}
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		got := ComputeRates(&v.Prev, v.Cur)
		if got.Reset != v.Want.Reset || !eqp(got.CPU, v.Want.CPU) || !eqp(got.RXBps, v.Want.RXBps) || !eqp(got.TXBps, v.Want.TXBps) ||
			got.MemUsed != v.Want.MemUsed || got.MemTotal != v.Want.MemTotal || got.DiskUsed != v.Want.DiskUsed || got.DiskTotal != v.Want.DiskTotal {
			gj, _ := json.Marshal(got)
			wj, _ := json.Marshal(v.Want)
			t.Errorf("%s:\n got %s\nwant %s", v.Name, gj, wj)
		}
	}
}

func eqp(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return math.Abs(*a-*b) < 1e-9
}

func TestPowerShellEncoding(t *testing.T) {
	// UTF-16LE base64 of the UTF-8 preamble plus the script, as [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes(...)).
	u := utf16.Encode([]rune(psUTF8 + "Get-Date"))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	want := "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " + base64.StdEncoding.EncodeToString(b)
	if got := PowerShell("Get-Date"); got != want {
		t.Fatalf("got %s", got)
	}
}

func TestQuote(t *testing.T) {
	for in, want := range map[string]string{"nginx": "nginx", "a b": "'a b'", "it's": `'it'\''s'`, "": "''", "$(rm)": "'$(rm)'"} {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestPowerShellAutoKeepsShortScriptsInlineAndMovesLongOnesToStdin(t *testing.T) {
	cmd, in := PowerShellAuto("Write-Output 'hi'")
	if in != nil || cmd != PowerShell("Write-Output 'hi'") {
		t.Errorf("short: %q %q", cmd, in)
	}
	long := strings.Repeat("Write-Output 'x'\n", 3000) // ~50 KB
	cmd, in = PowerShellAuto(long)
	if !bytes.Equal(in, PSStdin(long)) {
		t.Error("the script is not on stdin")
	}
	if len(cmd) > 2000 || !strings.HasPrefix(cmd, "powershell -NoProfile") {
		t.Errorf("the command line is %d characters: %.80s", len(cmd), cmd)
	}
}

func TestPowerShellForcesUTF8(t *testing.T) {
	cmd := PowerShell("Write-Output 'x'")
	const pre = "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand "
	b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(cmd, pre))
	if err != nil {
		t.Fatal(err)
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	if got := string(utf16.Decode(u)); !strings.Contains(got, "OutputEncoding") || !strings.HasSuffix(got, "Write-Output 'x'") {
		t.Fatalf("script %q", got)
	}
}

func TestPSStdinShape(t *testing.T) {
	src := strings.Repeat("Write-Output '中文'\r\n", 400)
	in := string(PSStdin(src))
	if !strings.HasSuffix(in, "\r\n#END\r\n") {
		t.Fatal("no end marker")
	}
	body := strings.TrimSuffix(in, "\r\n#END\r\n")
	var all strings.Builder
	for _, l := range strings.Split(body, "\r\n") {
		if len(l) > psStdinLine {
			t.Fatalf("line of %d characters", len(l))
		}
		for _, c := range l {
			if c > 127 {
				t.Fatalf("non-ASCII in stdin: %q", c)
			}
		}
		all.WriteString(l)
	}
	got, err := base64.StdEncoding.DecodeString(all.String())
	if err != nil || string(got) != src {
		t.Fatalf("round trip failed: %v", err)
	}
	if strings.Contains(psStdinBoot, "OpenStandardInput") || !strings.Contains(psStdinBoot, "$input") {
		t.Fatal("the boot must read through $input only")
	}
}

// With PowerShell 7 at hand (VPSM_PWSH or pwsh on PATH) the real boot runs scripts of sizes around the buffer sizes.
func TestPSStdinBootRuns(t *testing.T) {
	pw := os.Getenv("VPSM_PWSH")
	if pw == "" {
		pw, _ = exec.LookPath("pwsh")
	}
	if pw == "" {
		t.Skip("no pwsh")
	}
	for _, size := range []int{4090, 4100, 8190, 8200, 20000, 65530, 65600, 150000} {
		var sb strings.Builder
		sb.WriteString("$h = 'start 中文'\r\n")
		for sb.Len() < size {
			sb.WriteString("# 填充 padding line with some text to make the script long\r\n")
		}
		sb.WriteString("Write-Output $h; Write-Output 'end-ok'\r\n")
		cmd, in := PowerShellAuto(sb.String())
		if in == nil {
			t.Fatalf("%d: not sent through stdin", size)
		}
		c := exec.Command(pw, strings.Fields(strings.Replace(cmd, "powershell ", "", 1))...)
		c.Stdin = bytes.NewReader(in)
		out, err := c.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "start 中文") || !strings.Contains(string(out), "end-ok") {
			t.Errorf("size %d: %v %q", size, err, out)
		}
	}
}
