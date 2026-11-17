package sshx

import (
	"unicode/utf8"

	"bytes"
	"golang.org/x/text/encoding/simplifiedchinese"
	"html"
	"regexp"
	"strconv"
	"strings"
)

// Windows PowerShell started with -EncodedCommand reports on stderr in CLIXML: progress records (even for a script
// that prints nothing: "preparing modules for first use", in the console's code page) and errors as <S S="Error">.
// cleanCLIXML turns that back into the plain text a user expects; stderr that is not CLIXML is returned unchanged.
var (
	clixmlProgress = regexp.MustCompile(`(?s)<Obj S="progress".*?</Obj>`)
	clixmlError    = regexp.MustCompile(`(?s)<S S="(?:Error|warning|verbose)">(.*?)</S>`)
	clixmlEscape   = regexp.MustCompile(`_x([0-9A-Fa-f]{4})_`)
)

// clixmlBlock is one serialized stream: the "#< CLIXML" header line and the <Objs> element. A child process that writes
// plain text to stderr (a script's [Console]::Error.WriteLine, a native program) puts it before or after such blocks, in
// the same stream, so what is outside the blocks is kept as it is.
var clixmlBlock = regexp.MustCompile(`(?s)(?:#< CLIXML\r?\n)?<Objs\b.*?</Objs>`)

// clixmlHeader is a "#< CLIXML" line left on its own: Windows PowerShell 5.1 writes it before the first thing that
// reaches stderr, also when that is plain text from [Console]::Error and the <Objs> block comes later or never.
var clixmlHeader = regexp.MustCompile(`(?m)^#< CLIXML\r?\n?`)

func cleanCLIXML(b []byte) []byte {
	if !bytes.Contains(b, []byte("<Objs")) {
		if bytes.Contains(b, []byte("#< CLIXML")) {
			return []byte(strings.ReplaceAll(clixmlHeader.ReplaceAllString(string(b), ""), "\r\n", "\n"))
		}
		return b
	}
	out := clixmlBlock.ReplaceAllStringFunc(string(b), func(block string) string {
		block = clixmlProgress.ReplaceAllString(block, "")
		var sb strings.Builder
		for _, m := range clixmlError.FindAllStringSubmatch(block, -1) {
			// each record is decoded on its own: records of one block can differ in encoding (PowerShell's own in
			// the code page, a child's stderr passed on in UTF-8), and one line may hold several records
			t := html.UnescapeString(string(winText([]byte(m[1]))))
			t = clixmlEscape.ReplaceAllStringFunc(t, func(e string) string {
				n, _ := strconv.ParseUint(e[2:6], 16, 32)
				return string(rune(n))
			})
			sb.WriteString(t)
		}
		return sb.String()
	})
	out = clixmlHeader.ReplaceAllString(out, "")
	return []byte(strings.ReplaceAll(out, "\r\n", "\n"))
}

// winText makes the output of a Windows command valid UTF-8: output that already is stays as it is (the PowerShell
// wrapper asks for UTF-8); anything else is taken to be the GBK console code page of a Chinese Windows (cmd.exe and the
// error stream of PowerShell ignore the wrapper's setting).
//
// The stream can be a mix: on stderr the script's own [Console]::Error lines are UTF-8 while the CLIXML error records
// of PowerShell 5.1 come in GBK, so the decision is made line by line.
func winText(b []byte) []byte {
	if len(b) == 0 || utf8.Valid(b) {
		return b
	}
	lines := bytes.SplitAfter(b, []byte("\n"))
	out := make([]byte, 0, len(b)+len(b)/2)
	for _, l := range lines {
		if !utf8.Valid(l) {
			if u, err := simplifiedchinese.GBK.NewDecoder().Bytes(l); err == nil {
				l = u
			}
		}
		out = append(out, l...)
	}
	return out
}
