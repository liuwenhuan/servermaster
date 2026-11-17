// Package remote holds the remote-script protocol (shared/scripts): it builds the command that runs a
// shared script on a server, parses the __VPSM__ result line, and turns two collect samples into rates.
package remote

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf16"

	"github.com/vpsmaster/shared"
)

// Marker prefixes the single JSON result line every shared script prints.
const Marker = "__VPSM__"

// Family is the OS family of a target.
type Family string

const (
	Linux   Family = "linux"
	Windows Family = "windows"
)

// Script is a shared script ready to run: the remote command line and what to feed on stdin.
type Script struct {
	Command string // what the SSH exec request runs
	Stdin   []byte // the script body for Linux (sh -s); for Windows only when the script is too long for the command line (see PowerShellAuto)
}

// Shared returns the named shared script ("collect", "sysinfo") for an OS family.
func Shared(name string, fam Family) (Script, error) {
	switch fam {
	case Linux:
		b, err := shared.FS.ReadFile("scripts/linux/" + name + ".sh")
		if err != nil {
			return Script{}, fmt.Errorf("no linux script %q", name)
		}
		return Script{Command: "sh -s", Stdin: b}, nil
	case Windows:
		b, err := shared.FS.ReadFile("scripts/windows/" + name + ".ps1")
		if err != nil {
			return Script{}, fmt.Errorf("no windows script %q", name)
		}
		cmd, in := PowerShellAuto(string(b))
		return Script{Command: cmd, Stdin: in}, nil
	}
	return Script{}, fmt.Errorf("unknown OS family %q", fam)
}

// psUTF8 makes the script print UTF-8 whatever the console code page is (936 on a Chinese Windows, where the output
// would otherwise be GBK and non-ASCII text such as the edition name "专业版" arrives garbled). Progress output is off
// too: otherwise "preparing modules" records reach stderr as GBK-encoded CLIXML.
const psUTF8 = "try{[Console]::OutputEncoding=New-Object System.Text.UTF8Encoding $false;$OutputEncoding=[Console]::OutputEncoding}catch{};$ProgressPreference='SilentlyContinue';"

// PowerShell builds a command line that runs src with -EncodedCommand (UTF-16LE, base64), which avoids
// every quoting difference between cmd.exe and PowerShell as the OpenSSH default shell.
func PowerShell(src string) string {
	u := utf16.Encode([]rune(psUTF8 + src))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	return "powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " + base64.StdEncoding.EncodeToString(b)
}

// psStdinBoot reads a PowerShell script from stdin and runs it. Stdin is the script in base64, in lines of psStdinLine
// characters, and a last line "#END". Why this shape, all seen on Windows 11 26300 with OpenSSH for Windows:
//   - the end of stdin does not reach the child, so the stream ends with a marker line instead of EOF;
//   - powershell -EncodedCommand with a redirected stdin has its host read stdin itself (that is $input); reading
//     [Console]::OpenStandardInput() as well competes with it and loses data;
//   - the host decodes stdin text with the console code page (GBK), so only ASCII may travel: UTF-8 text would be damaged.
//
// The command line stays a few hundred characters whatever the size of the script (a command line is limited to 32,767
// characters, and cmd.exe as the SSH default shell to 8,191, which an -EncodedCommand of a long script exceeds many times).
const psStdinBoot = `$s=New-Object Text.StringBuilder;$ok=$false;foreach($l in $input){if($l -eq '#END'){$ok=$true;break};[void]$s.Append($l.Trim())};if(-not $ok){throw 'script stream ended before #END'};& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($s.ToString()))))`

// psStdinLine is the length of one base64 line on stdin.
const psStdinLine = 1000

// PSStdin is the stdin that psStdinBoot expects for the script src.
func PSStdin(src string) []byte {
	enc := base64.StdEncoding.EncodeToString([]byte(src))
	var b bytes.Buffer
	for len(enc) > psStdinLine {
		b.WriteString(enc[:psStdinLine])
		b.WriteString("\r\n")
		enc = enc[psStdinLine:]
	}
	b.WriteString(enc)
	b.WriteString("\r\n#END\r\n")
	return b.Bytes()
}

// psInlineMax is the longest -EncodedCommand line that is still sent inline; longer scripts go through stdin.
const psInlineMax = 7000

// PowerShellAuto is PowerShell for scripts of any length: short ones are sent inline as before (stdin nil), long ones
// as a small bootstrap on the command line with the script itself on stdin (UTF-8).
func PowerShellAuto(src string) (command string, stdin []byte) {
	if cmd := PowerShell(src); len(cmd) <= psInlineMax {
		return cmd, nil
	}
	return PowerShell(psStdinBoot), PSStdin(src)
}

// ErrNoResult means the output had no __VPSM__ line.
var ErrNoResult = errors.New("script printed no result line")

// Result extracts the JSON payload of the last __VPSM__ line in out.
func Result(out []byte) ([]byte, error) {
	var last []byte
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := bytes.TrimRight(sc.Bytes(), "\r")
		if i := bytes.Index(line, []byte(Marker)); i >= 0 {
			last = append(last[:0], line[i+len(Marker):]...)
		}
	}
	if last == nil {
		return nil, ErrNoResult
	}
	return last, nil
}

// Collect is the parsed result of collect.sh / collect.ps1.
type Collect struct {
	V      int        `json:"v"`
	Kind   string     `json:"kind"`
	TS     int64      `json:"ts"`
	BootID string     `json:"boot_id"`
	Uptime int64      `json:"uptime"`
	Load   [3]float64 `json:"load"`
	Procs  int        `json:"procs"`
	NCPU   int        `json:"ncpu"`
	CPU    struct {
		Total  float64 `json:"total"`
		Idle   float64 `json:"idle"`
		IOWait float64 `json:"iowait"`
		Steal  float64 `json:"steal"`
	} `json:"cpu"`
	Mem struct {
		Total     int64 `json:"total"`
		Avail     int64 `json:"avail"`
		SwapTotal int64 `json:"swap_total"`
		SwapFree  int64 `json:"swap_free"`
	} `json:"mem"`
	Disks []Disk  `json:"disks"`
	Net   []Iface `json:"net"`
}

// Disk is one mounted filesystem.
type Disk struct {
	Mount string `json:"mount"`
	FS    string `json:"fs"`
	Size  int64  `json:"size"`
	Used  int64  `json:"used"`
}

// Iface is one network interface's cumulative counters.
type Iface struct {
	Name string `json:"iface"`
	RX   int64  `json:"rx"`
	TX   int64  `json:"tx"`
}

// Sysinfo is the parsed result of sysinfo.sh / sysinfo.ps1.
type Sysinfo struct {
	V  int `json:"v"`
	OS struct {
		Family  string `json:"family"`
		ID      string `json:"id"`
		IDLike  string `json:"id_like"`
		Version string `json:"version"`
		Name    string `json:"name"`
	} `json:"os"`
	Kernel   string `json:"kernel"`
	Arch     string `json:"arch"`
	Hostname string `json:"hostname"`
	CPU      struct {
		Model string `json:"model"`
		Count int    `json:"count"`
	} `json:"cpu"`
	MemTotal int64    `json:"mem_total"`
	Virt     string   `json:"virt"`
	Pkg      string   `json:"pkg"`
	Init     string   `json:"init"`
	Tools    []string `json:"tools"`
	// Agent says whether the host monitoring service is installed (sysinfo only looks at its meta file).
	Agent struct {
		Installed bool `json:"installed"`
		Version   int  `json:"version"`
		Fmt       int  `json:"fmt"`
	} `json:"agent"`
}

// PkgFamily maps sysinfo to a template script key: apt, dnf, apk or windows ("" if unknown).
func (s Sysinfo) PkgFamily() string {
	switch s.Pkg {
	case "apt-get":
		return "apt"
	case "dnf", "yum":
		return "dnf"
	case "apk":
		return "apk"
	case "winget":
		return "windows"
	}
	if s.OS.Family == "windows" {
		return "windows"
	}
	return ""
}

// ParseCollect parses script output (whole stdout) into a Collect.
func ParseCollect(out []byte) (Collect, error) {
	var c Collect
	return c, parse(out, "collect", &c)
}

// ParseSysinfo parses script output into a Sysinfo.
func ParseSysinfo(out []byte) (Sysinfo, error) {
	var s Sysinfo
	return s, parse(out, "sysinfo", &s)
}

func parse(out []byte, kind string, v any) error {
	payload, err := Result(out)
	if err != nil {
		return err
	}
	var head struct {
		V    int    `json:"v"`
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(payload, &head); err != nil {
		return fmt.Errorf("%s result: %w", kind, err)
	}
	if head.Kind != kind || head.V != 1 {
		return fmt.Errorf("expected %s v1, got %s v%d", kind, head.Kind, head.V)
	}
	return json.Unmarshal(payload, v)
}

// Rates are the values derived from two consecutive samples.
type Rates struct {
	Reset     bool     `json:"reset"`  // no previous sample, reboot, or clock went back: rates are nil
	CPU       *float64 `json:"cpu"`    // percent, 1 decimal
	RXBps     *float64 `json:"rx_bps"` // bytes per second, all interfaces
	TXBps     *float64 `json:"tx_bps"`
	MemUsed   int64    `json:"mem_used"`
	MemTotal  int64    `json:"mem_total"`
	DiskUsed  int64    `json:"disk_used"`
	DiskTotal int64    `json:"disk_total"`
}

// ComputeRates derives rates from prev (may be nil) and cur, as specified in spec/architecture.md.
func ComputeRates(prev *Collect, cur Collect) Rates {
	r := Rates{MemUsed: cur.Mem.Total - cur.Mem.Avail, MemTotal: cur.Mem.Total}
	for _, d := range cur.Disks {
		r.DiskUsed += d.Used
		r.DiskTotal += d.Size
	}
	if prev == nil || cur.TS-prev.TS <= 0 || cur.BootID != prev.BootID {
		r.Reset = true
		return r
	}
	dt := float64(cur.TS - prev.TS)
	cpu := 0.0
	if dTotal := cur.CPU.Total - prev.CPU.Total; dTotal > 0 {
		cpu = 100 * (1 - (cur.CPU.Idle-prev.CPU.Idle)/dTotal)
		cpu = math.Round(math.Min(100, math.Max(0, cpu))*10) / 10
	}
	old := map[string]Iface{}
	for _, i := range prev.Net {
		old[i.Name] = i
	}
	var rx, tx int64
	for _, i := range cur.Net {
		o, ok := old[i.Name]
		if !ok {
			continue
		}
		if d := i.RX - o.RX; d > 0 {
			rx += d
		}
		if d := i.TX - o.TX; d > 0 {
			tx += d
		}
	}
	rxBps, txBps := float64(rx)/dt, float64(tx)/dt
	r.CPU, r.RXBps, r.TXBps = &cpu, &rxBps, &txBps
	return r
}

// Quote shell-quotes s for a POSIX shell.
func Quote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '-' || r == '_' || r == '.' || r == '/' || r == ':' || r == '=' || r == '@' || r == ',' || r == '+' ||
			(r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// AsRoot makes a shell command line run as root when the login user is not: as is for root, through `sudo -n` when
// the user may use sudo without a password, else as the login user (the script itself says what it lacked). The
// script on stdin goes to whichever shell is exec'd, so nothing is read before the choice is made.
func AsRoot(cmd string) string {
	return shC(`if [ "$(id -u)" = 0 ]; then exec ` + cmd + `; elif command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then exec sudo -n ` + cmd + `; else exec ` + cmd + `; fi`)
}

// shC wraps a shell program as one `sh -c` command line, whatever the login shell is.
func shC(body string) string {
	return "sh -c '" + strings.ReplaceAll(body, "'", `'\''`) + "'"
}

// AsRootWithPassword is AsRoot for a login user whose password may also be the sudo password. The first line of stdin
// must be that password, followed by the script (SudoStdin builds it). The password is read into a shell variable,
// tried once against sudo (so a wrong one is one failed attempt, not the script's lines taken as more attempts) and
// then handed to `sudo -S` on stdin in front of the script: it is never on a command line, in the environment or on
// disk. -k makes both sudo calls ignore a cached credential: with one (the default timestamp_timeout) the second call
// would not read the password line and the script would run with it as its first line. Root and passwordless sudo discard that line; without a working sudo the script runs as the login user.
func AsRootWithPassword(cmd string) string {
	return shC(`read -r PW
if [ "$(id -u)" = 0 ]; then exec ` + cmd + `
elif command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then exec sudo -n ` + cmd + `
elif command -v sudo >/dev/null 2>&1 && printf '%s\n' "$PW" | sudo -S -p '' -k true >/dev/null 2>&1; then
  { printf '%s\n' "$PW"; cat; } | sudo -S -p '' -k ` + cmd + `
else exec ` + cmd + `
fi`)
}

// Elevate gives the command line and the stdin for running a script as root: AsRoot when there is no password to offer
// sudo, AsRootWithPassword (the password on the first line of stdin) when the login password is known.
func Elevate(cmd string, script []byte, password string) (string, []byte) {
	if password == "" {
		return AsRoot(cmd), script
	}
	return AsRootWithPassword(cmd), SudoStdin(password, script)
}

// SudoStdin puts the password in front of the script for AsRootWithPassword.
func SudoStdin(password string, script []byte) []byte {
	return append([]byte(password+"\n"), script...)
}
