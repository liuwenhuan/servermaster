package gui

import (
	"log"
	"os"
	"path/filepath"

	"github.com/vpsmaster/app-mygo/docs"
)

// openCommandSpec opens the specification of the custom commands: the copy shipped with the app (a docs directory next
// to the executable), or, when the program runs from source and there is none, the built-in copy written to the
// user's config directory.
func (a *App) openCommandSpec() {
	exe, _ := os.Executable()
	p := filepath.Join(docs.ShippedPath(exe), "commands-spec.md")
	if _, err := os.Stat(p); err != nil {
		dir, derr := os.UserConfigDir()
		if derr != nil {
			dir = os.TempDir()
		}
		dir = filepath.Join(dir, "servermaster", "docs")
		if err := docs.Extract(dir); err != nil {
			log.Printf("docs: %v", err)
			return
		}
		p = filepath.Join(dir, "commands-spec.md")
	}
	a.open("file://" + filepath.ToSlash(p))
}
