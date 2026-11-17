package actions

import "sort"

// Setting describes one user setting for the actions (settings.list / get / set) and for the coverage test. Every
// setting key the app stores is registered here (from init() in any file of this package) with what it is, or is
// listed in NotOpen with the reason; AI cannot change what it is not allowed to (AIWritable false), which is how the
// approval policy and the access tokens stay out of its reach.
type Setting struct {
	Key        string
	Label      string    // Chinese, what the settings page calls it (i18n.Tr)
	Desc       string    // English, one sentence for the model
	Type       ParamType // String, Int, Number, Bool or Enum
	Enum       []string
	Min, Max   *float64
	Default    string
	AIWritable bool // false: settings.set refuses it (security settings)
	Sensitive  bool // never shown by settings.get/list (API keys, tokens)
	// Validate, when set, vets the (trimmed, range-checked) value further, e.g. that a font family is installed.
	Validate func(v string) error
}

var registeredSettings = map[string]Setting{}

// RegisterSetting adds a setting to the registry; call it from init(). A duplicate key panics.
func RegisterSetting(s Setting) {
	if s.Key == "" {
		panic("actions: setting without a key")
	}
	if _, dup := registeredSettings[s.Key]; dup {
		panic("actions: duplicate setting " + s.Key)
	}
	registeredSettings[s.Key] = s
}

// Settings returns the registered settings sorted by key.
func Settings() []Setting {
	out := make([]Setting, 0, len(registeredSettings))
	for _, s := range registeredSettings {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// SettingByKey returns one registered setting.
func SettingByKey(key string) (Setting, bool) { s, ok := registeredSettings[key]; return s, ok }

// NotOpen lists setting keys the app stores that are deliberately not exposed as settings of the actions, with the
// reason (internal state, data that has its own actions, credentials …).
var NotOpen = map[string]string{}

// RegisterNotOpen records a stored setting key that is deliberately not a setting of the actions, with the reason;
// call it from init().
func RegisterNotOpen(key, why string) {
	if _, dup := NotOpen[key]; dup {
		panic("actions: duplicate not-open key " + key)
	}
	NotOpen[key] = why
}
