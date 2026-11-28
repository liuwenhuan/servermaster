package gui

import (
	"fmt"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/termexec"
)

func TestSplitRightClicks(t *testing.T) {
	for _, c := range []struct {
		name, in, rest string
		presses        []mouseCell
	}{
		{"nothing", "ls -l\r", "ls -l\r", nil},
		{"a right click", "\x1b[<2;37;15M\x1b[<2;37;15m", "", []mouseCell{{37, 15}}},
		{"two right clicks", "\x1b[<2;1;1M\x1b[<2;1;1m\x1b[<2;5;9M\x1b[<2;5;9m", "", []mouseCell{{1, 1}, {5, 9}}},
		{"left click kept", "\x1b[<0;37;15M\x1b[<0;37;15m", "\x1b[<0;37;15M\x1b[<0;37;15m", nil},
		{"middle click kept", "\x1b[<1;3;4M\x1b[<1;3;4m", "\x1b[<1;3;4M\x1b[<1;3;4m", nil},
		{"wheel kept", "\x1b[<64;3;4M\x1b[<65;3;4M", "\x1b[<64;3;4M\x1b[<65;3;4M", nil},
		{"left drag kept", "\x1b[<32;3;4M", "\x1b[<32;3;4M", nil},
		{"right drag leaves, is no press", "\x1b[<34;3;4M", "", nil},
		{"right with ctrl", "\x1b[<18;3;4M\x1b[<18;3;4m", "", []mouseCell{{3, 4}}},
		{"around other bytes", "a\x1b[<2;3;4Mb\x1b[<2;3;4mc", "abc", []mouseCell{{3, 4}}},
		{"between kept reports", "\x1b[<0;1;1M\x1b[<2;2;2M\x1b[<2;2;2m\x1b[<0;1;1m", "\x1b[<0;1;1M\x1b[<0;1;1m", []mouseCell{{2, 2}}},
		{"other escapes kept", "\x1b[A\x1bOP\x1b[200~x\x1b[201~", "\x1b[A\x1bOP\x1b[200~x\x1b[201~", nil},
		{"a cut report goes through", "\x1b[<2;37", "\x1b[<2;37", nil},
		{"a lone ESC [ <", "\x1b[<", "\x1b[<", nil},
		{"not a report", "\x1b[<x;1;1M", "\x1b[<x;1;1M", nil},
		{"a pasted text keeps its escapes", "\x1b[200~\x1b[<2;1;1 not a report\x1b[201~", "\x1b[200~\x1b[<2;1;1 not a report\x1b[201~", nil},
	} {
		rest, n := splitRightClicks([]byte(c.in))
		if string(rest) != c.rest || fmt.Sprint(n) != fmt.Sprint(c.presses) {
			t.Errorf("%s: got %q, presses %v; want %q, %v", c.name, rest, n, c.rest, c.presses)
		}
	}
}

// rightClickReport is the report of the click at a cell as the widget sends it: tmux gets it back when the user asks
// for tmux's own menu, and it reads as what it was.
func TestRightClickReportIsTheClick(t *testing.T) {
	at := mouseCell{37, 15}
	rest, presses := splitRightClicks(rightClickReport(at))
	if len(rest) != 0 || len(presses) != 1 || presses[0] != at {
		t.Fatalf("got %q, %v", rest, presses)
	}
	if got := string(rightClickReport(at)); got != "\x1b[<2;37;15M\x1b[<2;37;15m" {
		t.Fatalf("%q", got)
	}
}

type sinkConn struct{ got []byte }

func (s *sinkConn) Read([]byte) (int, error)    { select {} }
func (s *sinkConn) Write(p []byte) (int, error) { s.got = append(s.got, p...); return len(p), nil }
func (s *sinkConn) Close() error                { return nil }

// A terminal in a tmux session has its secondary clicks answered here, with where they were, and not sent; any other
// terminal sends everything. sendRaw goes round the filter (it is how tmux's own menu is asked for).
func TestTeeConnRightClick(t *testing.T) {
	mgr := termexec.NewManager(nil, termexec.Options{})
	report := "\x1b[<2;5;7M\x1b[<2;5;7m"
	for _, kept := range []bool{false, true} {
		sink := &sinkConn{}
		var clicks []mouseCell
		c := &teeConn{rwc: sink, m: mgr}
		if kept {
			c.rightClick = func(at mouseCell) { clicks = append(clicks, at) }
		}
		in := "ab" + report + "\x1b[<0;1;1M"
		n, err := c.Write([]byte(in))
		if err != nil || n != len(in) {
			t.Fatalf("kept %v: wrote %d of %d, %v", kept, n, len(in), err)
		}
		if !kept {
			if string(sink.got) != in || len(clicks) != 0 {
				t.Errorf("plain: sent %q, want everything", sink.got)
			}
			continue
		}
		if string(sink.got) != "ab\x1b[<0;1;1M" || fmt.Sprint(clicks) != "[{5 7}]" {
			t.Errorf("kept: sent %q, clicks %v", sink.got, clicks)
		}
		// only a click: nothing is written at all, and the write still counts as done
		sink.got = nil
		if n, err := c.Write([]byte(report)); err != nil || n != len(report) || len(sink.got) != 0 || len(clicks) != 2 {
			t.Errorf("kept, only a click: n=%d err=%v sent %q clicks %v", n, err, sink.got, clicks)
		}
		// the report asked for tmux's menu is not filtered
		c.sendRaw(rightClickReport(mouseCell{5, 7}))
		if string(sink.got) != report {
			t.Errorf("sendRaw sent %q, want %q", sink.got, report)
		}
	}
}
