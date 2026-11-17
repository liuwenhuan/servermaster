package actions

import (
	"context"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/store"
)

func TestMigrateAssistantApproval(t *testing.T) {
	if AssistantGlobalAuto {
		t.Skip("the old global level still applies to the assistant")
	}
	ctx := context.Background()
	cases := []struct{ old, max, want, notice string }{
		{"off", "", "read", ""},
		{"read", "", "read", ""},
		{"medium", "", "medium", ""},
		{"high", "", "medium", "high_dropped"},
		{"high", "read", "read", "high_dropped"},
		{"", "", "", ""}, // never set: nothing to migrate
	}
	for _, c := range cases {
		st, err := store.Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		if c.old != "" {
			_ = st.SetSetting(ctx, keyApproveAssistant, c.old)
		}
		if c.max != "" {
			_ = st.SetSetting(ctx, KeyAssistantMax, c.max)
		}
		changed := MigrateAssistantApproval(ctx, st)
		got := st.Setting(ctx, KeyAssistantDefault, "")
		if got != c.want || changed != (c.want != "") || st.Setting(ctx, KeyAssistantNotice, "") != c.notice {
			t.Errorf("%+v: default %q changed %v notice %q", c, got, changed, st.Setting(ctx, KeyAssistantNotice, ""))
		}
		if c.old != "" && MigrateAssistantApproval(ctx, st) {
			t.Errorf("%+v: migrated twice", c)
		}
		st.Close()
	}
	if _, reg := SettingByKey(keyApproveAssistant); reg || NotOpen[keyApproveAssistant] == "" {
		t.Error("approve.assistant must be not-open now")
	}
	if ClampAssistantLevel("medium", "ask") != "ask" || ClampAssistantLevel("bogus", "medium") != "read" {
		t.Error("clamp")
	}
}
