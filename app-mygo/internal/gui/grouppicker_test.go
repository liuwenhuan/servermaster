package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The group is chosen from a dropdown that sits in front of the online count, on the same row; its last choice
// is "new group", which asks for a name and shows the group once it exists.
func TestGroupPickerCarriesTheOnlineCount(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	pick, ok1 := tt.Find("按分组筛选")
	if _, ok := tt.Find("在线 4/5"); ok {
		t.Fatal("the online count is still a text of its own: it belongs in the picker")
	}
	if !ok1 || !tt.HasText("4/5") {
		t.Fatalf("the picker %+v does not carry the online/total count", pick)
	}
	if tt.HasText("生产 3") || tt.HasText("tab-生产") {
		t.Error("the old group tabs are still there")
	}
	shot(t, tt, "group-picker")

	if err := tt.Click("按分组筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	shot(t, tt, "group-picker-open")
	if err := tt.ChooseMenuItem("新建分组"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.newGrp == nil {
		t.Fatal("the new-group window did not open")
	}
	a.newGrp.name = "生产"
	if err := tt.Click("创建"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.newGrp == nil || a.newGrp.err == "" {
		t.Fatal("an existing name was accepted")
	}
	a.newGrp.name = "测试组"
	if err := tt.Click("创建"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.newGrp != nil || a.groupIdx == 0 || a.groups[a.groupIdx-1] != "测试组" {
		t.Fatalf("new group not created and shown: dialog %v idx %d groups %v", a.newGrp != nil, a.groupIdx, a.groups)
	}
}
