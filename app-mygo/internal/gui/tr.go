package gui

import "github.com/vpsmaster/app-mygo/internal/i18n"

// tr translates a Chinese source string into the interface language (see package i18n).
func tr(zh string) string { return i18n.Tr(zh) }
