package gui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

func imlTinyPNG(t *testing.T) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	for y := 0; y < 30; y++ {
		for x := 0; x < 40; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x * 6), uint8(y * 8), 120, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// imlChipSetup opens the assistant and drops a real picture on it. The test model is named deepseek-chat, which takes
// no pictures: the tests that need one set the "assistant.vision" setting.
func imlChipSetup(t *testing.T, vision string) (*App, *fgFake, *ui.Tester) {
	t.Helper()
	a, _, fk, tt := fgSetup(t, 1100, 720, say("好的"))
	if vision != "" {
		a.saveSetting(llm.SettingVision, vision)
	}
	dir, _ := fgFiles(t)
	p := fgTmp(t, dir, "err.png", imlTinyPNG(t))
	if !tt.DropFiles(900, 300, p) {
		t.Fatal("the panel did not take the picture")
	}
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	settle(tt)
	return a, fk, tt
}

func TestImageChipSwitchAndSecondPrompt(t *testing.T) {
	a, fk, tt := imlChipSetup(t, "yes")
	if att := a.ai.fx.atts[0]; att.Kind != fgImage || att.Level != fgL0 {
		t.Fatalf("%+v", att)
	}
	if !tt.HasText("看图 · 关") {
		t.Fatalf("the switch is missing: %q", tt.Texts())
	}
	shot(t, tt, "image-l4-off")
	if err := tt.Click("err.png 的看图开关"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	// the second prompt comes first; nothing is on yet
	if a.ai.fx.find("f1").Level != fgL0 || !tt.HasText("要让助手看图片 err.png 吗？") {
		t.Fatalf("second prompt: level=%v texts=%q", a.ai.fx.find("f1").Level, tt.Texts())
	}
	if got, _ := fk.Set(a.ai.fx.sess).Get("f1"); got.Level >= files.L4 {
		t.Fatalf("the service is at %v before the second confirmation", got.Level)
	}
	shot(t, tt, "image-l4-ask")
	// cancel leaves it off
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.ai.fx.find("f1").Level != fgL0 || tt.HasText("要让助手看图片 err.png 吗？") {
		t.Fatal("cancel must leave the picture off and close the prompt")
	}
	// allow
	if err := tt.Click("err.png 的看图开关"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.Click("允许看这张图"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.ai.fx.find("f1").Level != fgL4 || !tt.HasText("看图 · 开") || !tt.HasText("已允许助手查看图片 err.png（图片无法脱敏）") {
		t.Fatalf("L4 not on: level=%v texts=%q", a.ai.fx.find("f1").Level, tt.Texts())
	}
	if got, _ := fk.Set(a.ai.fx.sess).Get("f1"); got.Level != files.L4 {
		t.Errorf("service level %v, want L4", got.Level)
	}
	shot(t, tt, "image-l4-on")
	// take it back
	if err := tt.Click("err.png 的看图开关"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.ai.fx.find("f1").Level != fgL0 || !tt.HasText("看图 · 关") || !tt.HasText("已收回助手查看图片 err.png 的权限") {
		t.Fatalf("not taken back: level=%v texts=%q", a.ai.fx.find("f1").Level, tt.Texts())
	}
	if got, _ := fk.Set(a.ai.fx.sess).Get("f1"); got.Level >= files.L4 {
		t.Errorf("service still at %v", got.Level)
	}
}

func TestImageChipGreyWhenModelTakesNoPictures(t *testing.T) {
	a, _, tt := imlChipSetup(t, "") // deepseek-chat
	if !tt.HasText("模型不看图") || tt.HasText("看图 · 关") {
		t.Fatalf("the chip must be greyed: %q", tt.Texts())
	}
	shot(t, tt, "image-l4-novision")
	if v, m := a.ai.fgVision(); v != llm.VisionNo || m != "deepseek-chat" {
		t.Errorf("vision %v for %q", v, m)
	}
	// the switch can be forced on in settings, for a model the guess got wrong
	a.saveSetting(llm.SettingVision, "yes")
	settle(tt)
	if !tt.HasText("看图 · 关") || tt.HasText("模型不看图") {
		t.Fatalf("setting yes must open the switch: %q", tt.Texts())
	}
}

func TestImageChipUnknownModelStillHasTheSwitch(t *testing.T) {
	a, _, tt := imlChipSetup(t, "")
	a.ai.info.Model = "my-finetune"
	settle(tt)
	if v, _ := a.ai.fgVision(); v != llm.VisionUnknown {
		t.Fatalf("vision %v", v)
	}
	if !tt.HasText("看图 · 关") || tt.HasText("模型不看图") {
		t.Fatalf("an unknown model gets the switch, with a notice in its tooltip: %q", tt.Texts())
	}
}

func TestImageChipNotForTextAndKeys(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("好的"))
	a.saveSetting(llm.SettingVision, "yes")
	_, ps := fgFiles(t)
	tt.DropFiles(900, 300, ps["notes"], ps["key"])
	pumpUntil(t, a, tt, "chips", func() bool { return len(a.ai.fx.atts) == 2 })
	settle(tt)
	if tt.HasText("看图 · 关") {
		t.Fatal("only pictures have the switch")
	}
	a.ai.fgSetLevel("f1", fgL4, true) // a text file refuses it
	a.ai.fgSetLevel("f2", fgL4, true) // so does a private key
	settle(tt)
	if a.ai.fx.find("f1").Level == fgL4 || a.ai.fx.find("f2").Level == fgL4 {
		t.Fatal("L4 on something that is not a picture")
	}
}
