package gui

import (
	"time"

	"github.com/vpsmaster/app-mygo/internal/duedate"
)

// The parser lives in internal/duedate so the actions (assistant, MCP, CLI) accept the same writings as the form.

func parseDue(in string, now time.Time) (string, bool) { return duedate.Parse(in, now) }

func dueExample(now time.Time) string { return duedate.Example(now) }
