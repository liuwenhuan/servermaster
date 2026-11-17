package sshx

import "testing"

func TestCleanCLIXML(t *testing.T) {
	progress := `<Obj S="progress" RefId="0"><TN RefId="0"><T>x</T></TN><MS><I64 N="SourceId">1</I64></MS></Obj>`
	in := "#< CLIXML\r\n<Objs Version=\"1.1.0.1\" xmlns=\"http://schemas.microsoft.com/powershell/2004/04\">" + progress +
		`<S S="Error">boom &lt;1&gt;_x000D__x000A_</S><S S="Error">second_x000A_</S></Objs>`
	if got := string(cleanCLIXML([]byte(in))); got != "boom <1>\nsecond\n" {
		t.Fatalf("got %q", got)
	}
	if got := string(cleanCLIXML([]byte("#< CLIXML\r\n<Objs>" + progress + "</Objs>"))); got != "" {
		t.Fatalf("progress only: %q", got)
	}
	if got := string(cleanCLIXML([]byte("plain error"))); got != "plain error" {
		t.Fatalf("plain: %q", got)
	}
}

func TestWinText(t *testing.T) {
	gbk := []byte{0xd6, 0xd0, 0xce, 0xc4} // 中文 in GBK
	if got := string(winText(gbk)); got != "中文" {
		t.Fatalf("got %q", got)
	}
	if got := string(winText([]byte("中文 ok"))); got != "中文 ok" {
		t.Fatalf("utf8 changed: %q", got)
	}
}
