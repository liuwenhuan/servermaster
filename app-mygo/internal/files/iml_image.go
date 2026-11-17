package files

// Level L4: the picture itself. The file is decoded, turned upright (EXIF orientation), scaled down on this machine
// when it is large and encoded again, so nothing of the original container survives: EXIF (GPS, camera, time), text
// chunks, thumbnails and trailing data are all dropped. Pixels cannot be redacted: what is on the picture goes to the
// model as it is.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"

	_ "golang.org/x/image/bmp"  // decoders registered for image.Decode
	_ "golang.org/x/image/webp" // (the standard library has no WebP)
)

// ImageLimits bound what is sent for one picture.
type ImageLimits struct {
	MaxSide   int   // longest side in pixels after scaling (default 1568)
	MaxBytes  int   // encoded size (default 3 MB)
	MaxInput  int64 // file size that is read at all (default 25 MB)
	MaxPixels int   // width x height that is decoded at all (default 80 million)
}

// DefaultImageLimits are 1568 px, 3 MB, 25 MB and 80 megapixels.
func DefaultImageLimits() ImageLimits {
	return ImageLimits{MaxSide: 1568, MaxBytes: 3 << 20, MaxInput: 25 << 20, MaxPixels: 80_000_000}
}

func (l ImageLimits) norm() ImageLimits {
	d := DefaultImageLimits()
	if l.MaxSide <= 0 {
		l.MaxSide = d.MaxSide
	}
	if l.MaxBytes <= 0 {
		l.MaxBytes = d.MaxBytes
	}
	if l.MaxInput <= 0 {
		l.MaxInput = d.MaxInput
	}
	if l.MaxPixels <= 0 {
		l.MaxPixels = d.MaxPixels
	}
	return l
}

// Errors of images.
var (
	ErrBadImage      = errors.New("files: the picture is damaged or in a format that is not supported (PNG, JPEG, GIF, WebP, BMP)")
	ErrImageTooLarge = errors.New("files: the picture is too large to send")
	ErrNotImage      = errors.New("files: this attachment is not a picture")
)

// PreparedImage is a picture ready for a model.
type PreparedImage struct {
	ID, Name   string
	MIME       string
	Data       []byte // re-encoded: no metadata
	Width      int
	Height     int
	OrigWidth  int
	OrigHeight int
	OrigSize   int64
	SHA12      string // of the attached file (what the user sees on the chip), not of Data
	Scaled     bool
}

// PrepareImage turns raw file bytes into a PreparedImage. It does not look at levels; use Set.Image for that.
func PrepareImage(raw []byte, lim ImageLimits) (PreparedImage, error) {
	lim = lim.norm()
	if int64(len(raw)) > lim.MaxInput {
		return PreparedImage{}, ErrImageTooLarge
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return PreparedImage{}, ErrBadImage
	}
	if cfg.Width*cfg.Height > lim.MaxPixels || cfg.Width > 60000 || cfg.Height > 60000 {
		return PreparedImage{}, ErrImageTooLarge
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return PreparedImage{}, ErrBadImage
	}
	out := PreparedImage{OrigWidth: cfg.Width, OrigHeight: cfg.Height, OrigSize: int64(len(raw))}
	if format == "jpeg" {
		img = orient(img, jpegOrientation(raw))
	}
	b := img.Bounds()
	if m := max(b.Dx(), b.Dy()); m > lim.MaxSide {
		img = shrink(img, lim.MaxSide)
		out.Scaled = true
	}
	// A screenshot stays a PNG (text stays sharp); a photo stays a JPEG. Too big for the limit: JPEG, then smaller.
	usePNG := format != "jpeg"
	for step := 0; ; step++ {
		var data []byte
		var mime string
		if usePNG {
			data, err = encodePNG(img)
			mime = "image/png"
			if err == nil && len(data) > lim.MaxBytes {
				usePNG, step = false, -1 // start the JPEG at its best quality
				continue
			}
		} else {
			q := []int{85, 72, 58, 45}[min(step, 3)]
			data, err = encodeJPEG(img, q)
			mime = "image/jpeg"
		}
		if err != nil {
			return PreparedImage{}, ErrBadImage
		}
		if len(data) <= lim.MaxBytes {
			b = img.Bounds()
			out.Data, out.MIME, out.Width, out.Height = data, mime, b.Dx(), b.Dy()
			return out, nil
		}
		if step >= 3 {
			// still too big at the lowest quality: make it smaller
			b = img.Bounds()
			if max(b.Dx(), b.Dy()) < 256 {
				return PreparedImage{}, ErrImageTooLarge
			}
			img = shrink(img, max(b.Dx(), b.Dy())*3/4)
			out.Scaled = true
		}
	}
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	err := enc.Encode(&buf, img)
	return buf.Bytes(), err
}

// encodeJPEG flattens transparency onto white (JPEG has none).
func encodeJPEG(img image.Image, q int) ([]byte, error) {
	b := img.Bounds()
	flat := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), img, b.Min, draw.Over)
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, flat, &jpeg.Options{Quality: q})
	return buf.Bytes(), err
}

// shrink scales img so that its longest side is side pixels, averaging the source pixels under each target pixel.
func shrink(img image.Image, side int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if side < 1 || max(w, h) <= side {
		return img
	}
	nw, nh := max(1, w*side/max(w, h)), max(1, h*side/max(w, h))
	src := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		y0, y1 := y*h/nh, max(y*h/nh+1, (y+1)*h/nh)
		for x := 0; x < nw; x++ {
			x0, x1 := x*w/nw, max(x*w/nw+1, (x+1)*w/nw)
			var r, g, bl, a, wsum uint64
			for sy := y0; sy < y1; sy++ {
				row := src.Pix[sy*src.Stride:]
				for sx := x0; sx < x1; sx++ {
					p := row[sx*4 : sx*4+4]
					al := uint64(p[3])
					r += uint64(p[0]) * al
					g += uint64(p[1]) * al
					bl += uint64(p[2]) * al
					a += al
					wsum++
				}
			}
			o := dst.Pix[y*dst.Stride+x*4:]
			if a > 0 {
				o[0], o[1], o[2] = uint8(r/a), uint8(g/a), uint8(bl/a)
			}
			o[3] = uint8(a / wsum)
		}
	}
	return dst
}

// jpegOrientation reads the EXIF orientation (1-8) of a JPEG; 1 when there is none.
func jpegOrientation(raw []byte) int {
	if len(raw) < 4 || raw[0] != 0xFF || raw[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(raw) {
		if raw[i] != 0xFF {
			return 1
		}
		marker := raw[i+1]
		if marker == 0xDA || marker == 0xD9 { // start of scan: no more headers
			return 1
		}
		n := int(binary.BigEndian.Uint16(raw[i+2:]))
		if n < 2 || i+2+n > len(raw) {
			return 1
		}
		seg := raw[i+4 : i+2+n]
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	off := int(bo.Uint32(t[4:]))
	if off < 8 || off+2 > len(t) {
		return 1
	}
	n := int(bo.Uint16(t[off:]))
	for k := 0; k < n; k++ {
		e := off + 2 + 12*k
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:]) == 0x0112 {
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// orient turns an image upright for EXIF orientation o.
func orient(img image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch o {
			case 2:
				nx, ny = w-1-x, y
			case 3:
				nx, ny = w-1-x, h-1-y
			case 4:
				nx, ny = x, h-1-y
			case 5:
				nx, ny = y, x
			case 6:
				nx, ny = h-1-y, x
			case 7:
				nx, ny = h-1-y, w-1-x
			case 8:
				nx, ny = y, w-1-x
			}
			dst.Set(nx, ny, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

var _ = gif.Decode // the GIF decoder is registered by importing image/gif (first frame only)

// Image rechecks an attachment and returns its picture for the model. The user must have allowed it (level L4); a
// protected file, a stale attachment or something that is not a picture is refused.
func (s *Set) Image(id string, lim ImageLimits) (PreparedImage, error) {
	if err := s.Recheck(id); err != nil {
		return PreparedImage{}, err
	}
	a, ok := s.Get(id)
	if !ok {
		return PreparedImage{}, ErrNoSuchAttachment
	}
	if a.HardDeny {
		return PreparedImage{}, ErrHardDeny
	}
	if a.Kind != KindImage {
		return PreparedImage{}, ErrNotImage
	}
	if a.Level < L4 {
		return PreparedImage{}, ErrLevel
	}
	if a.Size > lim.norm().MaxInput {
		return PreparedImage{}, ErrImageTooLarge
	}
	r, err := a.open()
	if err != nil {
		return PreparedImage{}, err
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, lim.norm().MaxInput+1))
	if err != nil {
		return PreparedImage{}, err
	}
	p, err := PrepareImage(raw, lim)
	if err != nil {
		return PreparedImage{}, err
	}
	p.ID, p.Name, p.SHA12 = a.ID, a.Name, a.Short()
	return p, nil
}
