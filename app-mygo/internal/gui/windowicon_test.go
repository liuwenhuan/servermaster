package gui

import (
	"bytes"
	"image/png"
	"testing"
)

// The window icon is a real 256 px PNG, and giving it to no window is harmless.
func TestWindowIconIsAPNG(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(windowIconPNG()))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 256 || b.Dy() != 256 {
		t.Fatalf("icon is %v", b)
	}
	if _, _, _, a := img.At(128, 128).RGBA(); a == 0 {
		t.Fatal("the icon is empty in the middle")
	}
	SetWindowIcon(nil)
}
