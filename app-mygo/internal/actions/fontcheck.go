package actions

import "fmt"

// FontFamilyExists is set by the GUI: whether the family is installed (and, with mono, monospaced). Without a
// GUI (CLI, tests) any name passes, since nothing can be checked.
var FontFamilyExists func(name string, mono bool) bool

func checkFontFamily(v string, mono bool) error {
	if v == "" || FontFamilyExists == nil || FontFamilyExists(v, mono) {
		return nil
	}
	if mono {
		return fmt.Errorf("%q is not an installed monospaced font family", v)
	}
	return fmt.Errorf("%q is not an installed font family", v)
}
