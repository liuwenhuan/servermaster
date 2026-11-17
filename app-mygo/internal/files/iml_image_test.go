package files

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func imlPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), uint8(x ^ y), 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// imlJPEGWithEXIF makes a JPEG of w x h whose left half is red and right half blue, with an EXIF APP1 segment (an
// orientation tag, and a marker string standing for GPS data).
func imlJPEGWithEXIF(t *testing.T, w, h, orientation int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				img.Set(x, y, color.RGBA{255, 0, 0, 255})
			} else {
				img.Set(x, y, color.RGBA{0, 0, 255, 255})
			}
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	raw := b.Bytes()
	// TIFF: II, 42, offset 8, one entry (orientation, SHORT, 1), then a trailing text that stands for GPS data
	tiff := []byte{'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 0x01, 3, 0, 1, 0, 0, 0, byte(orientation), 0, 0, 0, 0, 0, 0, 0}
	tiff = append(tiff, []byte("GPS-SECRET-LOCATION")...)
	seg := append([]byte("Exif\x00\x00"), tiff...)
	app1 := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(app1[2:], uint16(len(seg)+2))
	out := append([]byte{0xFF, 0xD8}, app1...)
	out = append(out, seg...)
	return append(out, raw[2:]...)
}

func TestPrepareImageScalesAndReencodes(t *testing.T) {
	raw := imlPNG(t, 4000, 3000)
	p, err := PrepareImage(raw, ImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Scaled || p.Width != 1568 || p.Height != 1176 {
		t.Errorf("scaled to %dx%d (scaled=%v), want 1568x1176", p.Width, p.Height, p.Scaled)
	}
	if p.OrigWidth != 4000 || p.OrigHeight != 3000 {
		t.Errorf("original size %dx%d", p.OrigWidth, p.OrigHeight)
	}
	if p.MIME != "image/png" && p.MIME != "image/jpeg" {
		t.Errorf("mime %q", p.MIME)
	}
	if len(p.Data) > 3<<20 {
		t.Errorf("%d bytes is over the limit", len(p.Data))
	}
	if _, _, err := image.Decode(bytes.NewReader(p.Data)); err != nil {
		t.Errorf("the result does not decode: %v", err)
	}
}

func TestPrepareImageSmallStaysTheSizeAndKeepsPNG(t *testing.T) {
	p, err := PrepareImage(imlPNG(t, 64, 48), ImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Scaled || p.Width != 64 || p.Height != 48 || p.MIME != "image/png" {
		t.Errorf("%+v", p)
	}
}

func TestPrepareImageSizeLimitForcesSmaller(t *testing.T) {
	// noise does not compress: a tight byte limit forces JPEG, a lower quality and then a smaller picture
	img := image.NewNRGBA(image.Rect(0, 0, 800, 800))
	seed := uint32(1)
	for i := range img.Pix {
		seed = seed*1664525 + 1013904223
		img.Pix[i] = byte(seed >> 24)
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	p, err := PrepareImage(b.Bytes(), ImageLimits{MaxBytes: 60 << 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Data) > 60<<10 || p.MIME != "image/jpeg" || !p.Scaled {
		t.Errorf("%d bytes, %s, scaled=%v, %dx%d", len(p.Data), p.MIME, p.Scaled, p.Width, p.Height)
	}
}

func TestPrepareImageDropsEXIF(t *testing.T) {
	raw := imlJPEGWithEXIF(t, 120, 80, 1)
	if !bytes.Contains(raw, []byte("GPS-SECRET-LOCATION")) {
		t.Fatal("the test picture has no EXIF")
	}
	p, err := PrepareImage(raw, ImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(p.Data, []byte("GPS-SECRET-LOCATION")) || bytes.Contains(p.Data, []byte("Exif")) {
		t.Error("EXIF survived the re-encoding")
	}
	if p.MIME != "image/jpeg" {
		t.Errorf("a photo stays a JPEG, got %s", p.MIME)
	}
}

func TestPrepareImageAppliesOrientation(t *testing.T) {
	// orientation 6: the picture is stored sideways and must be turned 90 degrees clockwise: 120x80 becomes 80x120,
	// and the left (red) half ends up on top
	p, err := PrepareImage(imlJPEGWithEXIF(t, 120, 80, 6), ImageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Width != 80 || p.Height != 120 {
		t.Fatalf("%dx%d, want 80x120", p.Width, p.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(p.Data))
	if err != nil {
		t.Fatal(err)
	}
	top, _, _, _ := img.At(40, 10).RGBA()
	bottom, _, _, _ := img.At(40, 110).RGBA()
	if top>>8 < 200 || bottom>>8 > 60 {
		t.Errorf("top red=%d bottom red=%d: the picture is not upright", top>>8, bottom>>8)
	}
}

func TestPrepareImageDamaged(t *testing.T) {
	for name, raw := range map[string][]byte{
		"garbage":   []byte("this is not a picture at all"),
		"truncated": imlPNG(t, 200, 200)[:300],
		"empty":     nil,
	} {
		if _, err := PrepareImage(raw, ImageLimits{}); !errors.Is(err, ErrBadImage) {
			t.Errorf("%s: %v, want ErrBadImage", name, err)
		}
	}
}

func TestPrepareImageTooLarge(t *testing.T) {
	if _, err := PrepareImage(imlPNG(t, 100, 100), ImageLimits{MaxInput: 100}); !errors.Is(err, ErrImageTooLarge) {
		t.Errorf("input limit: %v", err)
	}
	if _, err := PrepareImage(imlPNG(t, 100, 100), ImageLimits{MaxPixels: 5000}); !errors.Is(err, ErrImageTooLarge) {
		t.Errorf("pixel limit: %v", err)
	}
}

func imlSet(t *testing.T, name string, content []byte) (*Set, Attachment) {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, content, 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewSet(DefaultLimits())
	added, errs := s.Add(p)
	if len(errs) > 0 || len(added) != 1 {
		t.Fatalf("add: %v", errs)
	}
	return s, added[0]
}

func TestSetImageLevels(t *testing.T) {
	s, a := imlSet(t, "shot.png", imlPNG(t, 50, 40))
	if a.Kind != KindImage {
		t.Fatalf("kind %s", a.Kind)
	}
	if _, err := s.Image(a.ID, ImageLimits{}); !errors.Is(err, ErrLevel) {
		t.Errorf("default level: %v, want ErrLevel", err)
	}
	if err := s.SetLevel(a.ID, L4); err != nil {
		t.Fatal(err)
	}
	p, err := s.Image(a.ID, ImageLimits{})
	if err != nil || p.Name != "shot.png" || p.SHA12 != a.Short() || p.ID != a.ID {
		t.Fatalf("%+v %v", p, err)
	}
	// taking it back stops it
	if err := s.SetLevel(a.ID, L1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Image(a.ID, ImageLimits{}); !errors.Is(err, ErrLevel) {
		t.Errorf("after withdrawing: %v", err)
	}
}

func TestSetImageNotForTextOrChanged(t *testing.T) {
	s, a := imlSet(t, "notes.txt", []byte("hello\n"))
	if err := s.SetLevel(a.ID, L4); err == nil {
		t.Error("L4 on a text file must be refused")
	}
	if _, err := s.Image(a.ID, ImageLimits{}); err == nil {
		t.Error("a text file is not a picture")
	}
	s2, b := imlSet(t, "shot.png", imlPNG(t, 30, 30))
	_ = s2.SetLevel(b.ID, L4)
	if err := os.WriteFile(b.Path, imlPNG(t, 31, 31), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Image(b.ID, ImageLimits{}); !errors.Is(err, ErrStale) {
		t.Errorf("a picture that changed after it was attached: %v", err)
	}
}

func TestSetImageDamagedFile(t *testing.T) {
	s, a := imlSet(t, "broken.png", append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1, 2, 3}, 40)...))
	if a.Kind != KindImage {
		t.Fatalf("kind %s", a.Kind)
	}
	_ = s.SetLevel(a.ID, L4)
	if _, err := s.Image(a.ID, ImageLimits{}); !errors.Is(err, ErrBadImage) {
		t.Errorf("%v, want ErrBadImage", err)
	}
}
