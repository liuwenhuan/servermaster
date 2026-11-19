package gui

import (
	"runtime"

	"github.com/egoist/mygo"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// systemTags are the languages the system reports, most preferred first. Android sets no LANG and the i18n package knows
// no Android, so the host's list (the languages of System Settings) is read through mygo; a test replaces it.
var systemTags = func() []string {
	if tags := i18n.SystemLanguages(); len(tags) > 0 {
		return tags
	}
	if runtime.GOOS == "android" {
		return mygo.App.PreferredLanguages()
	}
	return nil
}

// followSystemLanguage re-applies the language when the user changes the system's while the app follows it.
func (a *App) followSystemLanguage() {
	if runtime.GOOS != "android" {
		return
	}
	mygo.App.OnLocaleChanged(func(string) {
		a.update(func() {
			if a.langMode() == "auto" {
				a.applyLang()
			}
		})
	})
}
