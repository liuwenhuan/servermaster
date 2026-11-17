//go:build !windows

package i18n

// SystemLanguages are the display languages of the system when they are not in the environment: none here (Linux
// and the BSDs use LANG and friends, which FromSystem reads first).
func SystemLanguages() []string { return nil }
