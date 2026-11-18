package updates

import (
	"strconv"
	"strings"
)

// Compare compares two versions as semantic versioning does (a leading "v" and build metadata ignored, missing
// numbers are 0, a prerelease sorts before its release): -1, 0 or 1.
func Compare(a, b string) int {
	ac, ap := splitVersion(a)
	bc, bp := splitVersion(b)
	for i := 0; i < max(len(ac), len(bc)); i++ {
		x, y := part(ac, i), part(bc, i)
		if c := cmpNum(x, y); c != 0 {
			return c
		}
	}
	switch {
	case ap == "" && bp == "":
		return 0
	case ap == "":
		return 1
	case bp == "":
		return -1
	}
	as, bs := strings.Split(ap, "."), strings.Split(bp, ".")
	for i := 0; i < min(len(as), len(bs)); i++ {
		x, y := as[i], bs[i]
		xn, xerr := strconv.ParseUint(x, 10, 64)
		yn, yerr := strconv.ParseUint(y, 10, 64)
		switch {
		case xerr == nil && yerr == nil:
			if xn != yn {
				return map[bool]int{true: -1, false: 1}[xn < yn]
			}
		case xerr == nil:
			return -1 // numeric identifiers sort before alphanumeric ones
		case yerr == nil:
			return 1
		default:
			if c := strings.Compare(x, y); c != 0 {
				return c
			}
		}
	}
	return cmpNum(uint64(len(as)), uint64(len(bs)))
}

func splitVersion(v string) (core []uint64, pre string) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	v, _, _ = strings.Cut(v, "+")
	v, pre, _ = strings.Cut(v, "-")
	for _, p := range strings.Split(v, ".") {
		n, _ := strconv.ParseUint(p, 10, 64)
		core = append(core, n)
	}
	return core, pre
}

func part(p []uint64, i int) uint64 {
	if i < len(p) {
		return p[i]
	}
	return 0
}

func cmpNum(x, y uint64) int {
	switch {
	case x < y:
		return -1
	case x > y:
		return 1
	}
	return 0
}
