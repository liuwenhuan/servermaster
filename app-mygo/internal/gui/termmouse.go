package gui

import (
	"bytes"
	"fmt"
)

// A terminal in a tmux session has tmux take the mouse (mouse on), so the terminal widget reports a secondary click
// to tmux, as it does to any program that takes the mouse, instead of showing its own menu. What tmux does with it is
// its own pane menu, whose Paste pastes tmux's buffer and not what the user copied on this computer. In such a terminal
// the report is taken out of what goes to the server and answered here, with ServerMaster's menu at the click: Paste
// from this computer's clipboard, and the way on to tmux's own menu (Shift+click is not reported to the program and
// still opens the widget's menu).

// mouseCell is where a click was, in cells (from 1, as the report has it).
type mouseCell struct{ col, row int }

// splitRightClicks takes the SGR mouse reports of the secondary button (ESC [ < b ; x ; y M or m, whatever the
// modifiers and whether it is a press, a drag or a release) out of p, and lists where its presses were. A report cut
// between two writes is not recognized and goes through, as does everything else.
func splitRightClicks(p []byte) (rest []byte, presses []mouseCell) {
	if !bytes.Contains(p, []byte("\x1b[<")) {
		return p, nil
	}
	var out []byte
	for len(p) > 0 {
		i := bytes.Index(p, []byte("\x1b[<"))
		if i < 0 {
			out = append(out, p...)
			break
		}
		out = append(out, p[:i]...)
		p = p[i:]
		b, x, y, n, final, ok := sgrMouse(p)
		if !ok {
			out = append(out, p[:3]...) // not a whole report: it goes on as it is
			p = p[3:]
			continue
		}
		if b&0x43 == 2 { // the secondary button: not the wheel (64), not another button
			if final == 'M' && b&32 == 0 {
				presses = append(presses, mouseCell{x, y})
			}
		} else {
			out = append(out, p[:n]...)
		}
		p = p[n:]
	}
	return out, presses
}

// sgrMouse reads one report at the start of p ("ESC [ <" b ";" x ";" y "M"/"m"): the button code, the column and the
// row, its length and its final byte.
func sgrMouse(p []byte) (b, x, y, n int, final byte, ok bool) {
	n = 3
	fields := [3]int{}
	for f := 0; f < 3; f++ {
		digits := 0
		for n < len(p) && p[n] >= '0' && p[n] <= '9' && digits < 6 {
			fields[f] = fields[f]*10 + int(p[n]-'0')
			n++
			digits++
		}
		if digits == 0 || n >= len(p) {
			return 0, 0, 0, 0, 0, false
		}
		if f < 2 {
			if p[n] != ';' {
				return 0, 0, 0, 0, 0, false
			}
			n++
		}
	}
	if p[n] != 'M' && p[n] != 'm' {
		return 0, 0, 0, 0, 0, false
	}
	return fields[0], fields[1], fields[2], n + 1, p[n], true
}

// rightClickReport is the secondary click at cell c as the widget reports it to a program that takes the mouse: what
// goes to tmux when the user asks for its menu.
func rightClickReport(c mouseCell) []byte {
	return []byte(fmt.Sprintf("\x1b[<2;%d;%dM\x1b[<2;%d;%dm", c.col, c.row, c.col, c.row))
}
