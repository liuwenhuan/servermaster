// Package groupby is how the home page sorts hosts into sections: by their group (the default), by country or by
// provider. The GUI (the 分组方式 picker) and the actions (group.list by=…) share it, so both count the same way.
package groupby

import (
	"slices"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// By is a way of grouping hosts.
type By string

const (
	Group    By = "group"
	Country  By = "country"
	Provider By = "provider"
	None     By = "none" // no sections: one list of all the hosts
)

// SettingKey is where the chosen way is kept (an Enum setting of the actions).
const SettingKey = "ui.group_by"

// All are the ways, in the order the picker lists them.
var All = []By{Group, Country, Provider, None}

// Values are All as strings (the setting's enum).
func Values() []string {
	out := make([]string, len(All))
	for i, b := range All {
		out[i] = string(b)
	}
	return out
}

// Parse reads a stored value; anything unknown is Group.
func Parse(s string) By {
	b := By(strings.TrimSpace(strings.ToLower(s)))
	if slices.Contains(All, b) {
		return b
	}
	return Group
}

// Label is the name of the way as the picker shows it.
func (b By) Label() string {
	switch b {
	case Country:
		return i18n.Tr("国家")
	case Provider:
		return i18n.Tr("服务商")
	case None:
		return i18n.Tr("不分组")
	}
	return i18n.Tr("分组名")
}

// Unset is the key of the hosts that have no country (or no provider). It is listed last.
const Unset = ""

// Sectioned says whether the way splits the hosts into sections (all but None).
func (b By) Sectioned() bool { return b != None }

// SectionsKey is the setting that keeps the order of the sections of a way that is not Group (the groups have their
// own, ui.group_order); HostsKey keeps the order of the hosts (the groups use the servers' own sort order). Both are
// JSON lists, written when the user drags on the home page.
func SectionsKey(b By) string { return "ui.order_sections." + string(b) }
func HostsKey(b By) string    { return "ui.order_hosts." + string(b) }

// OrderKeys are the setting keys of the remembered orders (for the registry).
func OrderKeys() []string {
	return []string{SectionsKey(Country), SectionsKey(Provider), HostsKey(Country), HostsKey(Provider), HostsKey(None)}
}

// Ordered sorts names by a saved order: the saved ones first, in that order; the rest (new ones) after them in the
// order they came. Names in the saved order that are gone are ignored.
func Ordered(names, saved []string) []string {
	out := make([]string, 0, len(names))
	have := make(map[string]bool, len(names))
	for _, n := range names {
		have[n] = true
	}
	used := map[string]bool{}
	for _, o := range saved {
		if have[o] && !used[o] {
			used[o] = true
			out = append(out, o)
		}
	}
	for _, n := range names {
		if !used[n] {
			used[n] = true
			out = append(out, n)
		}
	}
	return out
}

// Key is the category of a host for country or provider ("" = not filled in). For Group it is the group name as
// stored ("" = no group); callers that name the ungrouped group differently map it themselves.
func Key(s store.Server, b By) string {
	switch b {
	case Country:
		return strings.ToUpper(strings.TrimSpace(s.Country))
	case Provider:
		return strings.TrimSpace(s.Provider)
	case None:
		return ""
	}
	return strings.TrimSpace(s.Group)
}

// UnsetLabel is what the hosts without a country or provider are listed as.
func UnsetLabel() string { return i18n.Tr("未设置") }

// country is a row of the generated table (countries.go).
type country struct{ cc, zh, en string }

var countryIdx = func() map[string]int {
	m := make(map[string]int, len(countries))
	for i, c := range countries {
		m[c.cc] = i
	}
	return m
}()

// CountryName is the name of a country code in the interface language ("JP" → 日本 / Japan): Chinese for the Chinese
// interface, English for any other. A code it does not know comes back as it is.
func CountryName(cc string) string {
	cc = strings.ToUpper(strings.TrimSpace(cc))
	i, ok := countryIdx[cc]
	if !ok {
		return cc
	}
	if i18n.Get() == i18n.ZH {
		return countries[i].zh
	}
	return countries[i].en
}

// CategoryLabel is how a category key is shown: the country name with its code, the provider as it is, 未设置 for
// the unset key.
func CategoryLabel(b By, key string) string {
	if b == None {
		return i18n.Tr("全部")
	}
	if key == Unset && b != Group {
		return UnsetLabel()
	}
	if b == Country {
		if n := CountryName(key); n != key {
			return n + " " + key
		}
	}
	return key
}

// Categories are the country or provider keys present among the hosts, sorted by how they are shown, with Unset
// (when some host has none) last. For Group the caller keeps the user's own order, so it is not handled here.
func Categories(list []store.Server, b By) []string {
	if b == None {
		if len(list) == 0 {
			return nil
		}
		return []string{""}
	}
	seen := map[string]bool{}
	var keys []string
	unset := false
	for _, s := range list {
		k := Key(s, b)
		if k == Unset {
			unset = true
			continue
		}
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	slices.SortStableFunc(keys, func(x, y string) int { return compare(b, x, y) })
	if unset {
		keys = append(keys, Unset)
	}
	return keys
}

// compare orders two keys: known countries by name (pinyin for Chinese, from the table's order), then unknown codes;
// providers (and unknown codes) alphabetically without regard to case.
func compare(b By, x, y string) int {
	if b == Country {
		i, okx := countryIdx[x]
		j, oky := countryIdx[y]
		switch {
		case okx && oky && i18n.Get() == i18n.ZH:
			return i - j
		case okx && oky:
			return strings.Compare(countries[i].en, countries[j].en)
		case okx != oky:
			if okx {
				return -1
			}
			return 1
		}
	}
	if c := strings.Compare(strings.ToLower(x), strings.ToLower(y)); c != 0 {
		return c
	}
	return strings.Compare(x, y)
}
