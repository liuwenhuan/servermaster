package sshx

import "testing"

// stderr of a Windows PowerShell session is a mix: CLIXML for PowerShell's own records and plain text for whatever a
// child process or [Console]::Error wrote; the plain text must survive (it was dropped before).
func TestCleanCLIXMLKeepsPlainText(t *testing.T) {
	in := "#< CLIXML\r\n<Objs Version=\"1.1.0.1\" xmlns=\"http://schemas.microsoft.com/powershell/2004/04\"><Obj S=\"progress\" RefId=\"0\"><MS><I64 N=\"SourceId\">1</I64></MS></Obj></Objs>to stderr\r\ntar: bad option\r\n"
	if got := string(cleanCLIXML([]byte(in))); got != "to stderr\ntar: bad option\n" {
		t.Errorf("%q", got)
	}
	mixed := "before\r\n#< CLIXML\r\n<Objs Version=\"1.1.0.1\"><S S=\"Error\">boom_x000D__x000A_</S></Objs>after"
	if got := string(cleanCLIXML([]byte(mixed))); got != "before\nboom\nafter" {
		t.Errorf("%q", got)
	}
	if got := string(cleanCLIXML([]byte("plain"))); got != "plain" {
		t.Errorf("%q", got)
	}
	only := "#< CLIXML\r\n<Objs Version=\"1.1.0.1\"><Obj S=\"progress\" RefId=\"0\"><MS/></Obj></Objs>"
	if got := cleanCLIXML([]byte(only)); len(got) != 0 {
		t.Errorf("progress-only stderr left %q", got)
	}
}

// Seen on Windows 11 / PowerShell 5.1: the header comes first, then [Console]::Error text in UTF-8, then errors in GBK.
func TestCleanCLIXMLRealMix(t *testing.T) {
	if got := string(cleanCLIXML([]byte("#< CLIXML\nto stderr\n"))); got != "to stderr\n" {
		t.Errorf("header only: %q", got)
	}
	gbk := []byte{0xd5, 0xd2, 0xb2, 0xbb, 0xb5, 0xbd} // 找不到
	in := append([]byte("#< CLIXML\r\nconsole 错误\r\n"), gbk...)
	in = append(in, "\r\n"...)
	if got := string(winText(cleanCLIXML(in))); got != "console 错误\n找不到\n" {
		t.Errorf("mixed encodings: %q", got)
	}
}
