package actions

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/core"
)

// Every exported method of the Core is either made available by an action (Covers) or listed in Exempt with a
// reason. A new feature of the Core that nobody wired to the actions fails here.
func TestCoreMethodsCovered(t *testing.T) {
	covered := map[string]string{}
	for _, a := range Default(&Env{}).List() {
		for _, m := range a.Covers {
			covered[m] = a.Name()
		}
	}
	typ := reflect.TypeOf(&core.Core{})
	var missing []string
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i).Name
		_, isCovered := covered[m]
		_, isExempt := Exempt[m]
		switch {
		case isCovered && isExempt:
			t.Errorf("%s is both covered (%s) and exempt", m, covered[m])
		case !isCovered && !isExempt:
			missing = append(missing, m)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("Core methods with no action and no exemption: %s\nadd them to the Covers of an action (internal/actions), or to Exempt with a reason", strings.Join(missing, ", "))
	}
	for m, why := range Exempt {
		if _, ok := typ.MethodByName(m); !ok {
			t.Errorf("Exempt names %s, which is not a Core method any more", m)
		}
		if strings.TrimSpace(why) == "" {
			t.Errorf("Exempt %s has no reason", m)
		}
	}
	for m, a := range covered {
		if _, ok := typ.MethodByName(m); !ok && !strings.Contains(m, ":") {
			t.Errorf("%s covers %q, which is not a Core method (use a \"kind:name\" label for other features)", a, m)
		}
	}
}
