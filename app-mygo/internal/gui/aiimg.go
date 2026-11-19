package gui

// Pictures in the assistant's conversation (spec/design/ai-images.md): the pictures the user sent with a message, shown
// as thumbnails in that message, and the pictures in the model's answer. Each is made smaller once (long side at most
// imgMaxSide, encoded again, which also drops its metadata) and kept with the conversation on this computer, in the
// store's ai_chat_image table; the conversation's JSON names it by id. A click opens it larger in a viewer of the window.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif" // pictures the user sends
	"image/jpeg"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/store"
)

const (
	imgMaxSide   = 1600     // a kept picture's long side, at most
	imgThumbSide = 480      // the thumbnail kept instead of a picture too big
	imgMaxBytes  = 1 << 20  // a kept picture, encoded, at most; a bigger one keeps only its thumbnail
	imgChatBytes = 12 << 20 // all the pictures of a conversation, at most; past that a picture is shown but not kept
	imgMaxPixels = 80e6     // a picture larger than this is not decoded at all
	imgMaxRead   = 40 << 20 // a file larger than this is not read
)

// chatImg is a picture of the conversation. The exported fields go in the conversation's JSON; the bytes go in the
// store (ai_chat_image), by ID.
type chatImg struct {
	ID    string `json:"i,omitempty"` // hash of the kept bytes; "" while it is being prepared, or when it failed
	Name  string `json:"n,omitempty"`
	MIME  string `json:"m,omitempty"`
	W     int    `json:"w,omitempty"` // the kept picture's size
	H     int    `json:"h,omitempty"`
	OW    int    `json:"ow,omitempty"` // the picture's size before it was made smaller
	OH    int    `json:"oh,omitempty"`
	Small bool   `json:"s,omitempty"` // only a thumbnail was kept: the picture was too big
	Drop  bool   `json:"x,omitempty"` // not kept at all: the conversation has too many pictures
	Err   string `json:"e,omitempty"` // it could not be read

	data    []byte         // the kept bytes (or, with Drop, what is shown in this session)
	pending bool           // being prepared
	saved   bool           // written to the store
	bmp     ui.ImageSource // decoded once, on the main thread
	bad     bool           // decoding failed
}

// imgPrepared is a picture made ready to keep: the picture made smaller, and its thumbnail.
type imgPrepared struct {
	full, thumb          []byte
	fullMIME             string
	w, h, tw, th, ow, oh int
}

// prepareImage decodes raw, makes it at most imgMaxSide on its long side and encodes it again (PNG for screenshots and
// drawings, JPEG for photos and anything too big as PNG), and makes a JPEG thumbnail. Encoding again drops the
// picture's metadata (place, camera).
func prepareImage(raw []byte) (imgPrepared, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return imgPrepared{}, errors.New(tr("不是能识别的图片"))
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || float64(cfg.Width)*float64(cfg.Height) > imgMaxPixels {
		return imgPrepared{}, fmt.Errorf(tr("图片尺寸过大（%d×%d）"), cfg.Width, cfg.Height)
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return imgPrepared{}, errors.New(tr("图片已损坏，无法读取"))
	}
	b := src.Bounds()
	out := imgPrepared{ow: b.Dx(), oh: b.Dy()}
	full := imgFit(src, imgMaxSide)
	out.w, out.h = full.Bounds().Dx(), full.Bounds().Dy()
	if format == "jpeg" {
		out.full, out.fullMIME = imgJPEG(full, 85), "image/jpeg"
	} else {
		out.full, out.fullMIME = imgPNG(full), "image/png"
		if len(out.full) > imgMaxBytes/2 && imgOpaque(full) { // a photo kept as PNG
			if j := imgJPEG(full, 85); len(j) < len(out.full) {
				out.full, out.fullMIME = j, "image/jpeg"
			}
		}
	}
	if len(out.full) > imgMaxBytes && out.fullMIME == "image/png" {
		out.full, out.fullMIME = imgJPEG(full, 82), "image/jpeg"
	}
	if len(out.full) > imgMaxBytes {
		out.full = nil
	}
	th := imgFit(src, imgThumbSide)
	out.thumb, out.tw, out.th = imgJPEG(th, 75), th.Bounds().Dx(), th.Bounds().Dy()
	return out, nil
}

// imgFit returns src made smaller so its long side is at most side (src itself when it already is).
func imgFit(src image.Image, side int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= side && h <= side {
		return src
	}
	if w >= h {
		h, w = max(1, h*side/w), side
	} else {
		w, h = max(1, w*side/h), side
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.BiLinear.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	return dst
}

func imgOpaque(m image.Image) bool {
	if o, ok := m.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	return false
}

func imgPNG(m image.Image) []byte {
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if enc.Encode(&b, m) != nil {
		return nil
	}
	return b.Bytes()
}

// imgJPEG encodes m as JPEG over white (JPEG has no transparency).
func imgJPEG(m image.Image, q int) []byte {
	if !imgOpaque(m) {
		flat := image.NewRGBA(m.Bounds())
		draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		draw.Draw(flat, flat.Bounds(), m, m.Bounds().Min, draw.Over)
		m = flat
	}
	var b bytes.Buffer
	if jpeg.Encode(&b, m, &jpeg.Options{Quality: q}) != nil {
		return nil
	}
	return b.Bytes()
}

func imgHash(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:12])
}

// imgUsed is how many bytes of pictures the conversation keeps already.
func (p *aiPanel) imgUsed() int {
	n := 0
	for _, m := range p.msgs {
		for _, im := range m.imgs {
			if !im.Drop && !im.pending {
				n += len(im.data)
			}
		}
	}
	return n
}

// imgKeep puts a prepared picture in im: the picture if the conversation has room for it, else its thumbnail, else
// nothing kept (shown in this session only).
func (im *chatImg) keep(pr imgPrepared, room int) {
	im.pending, im.OW, im.OH = false, pr.ow, pr.oh
	switch {
	case pr.full != nil && len(pr.full) <= room:
		im.data, im.MIME, im.W, im.H = pr.full, pr.fullMIME, pr.w, pr.h
	case len(pr.thumb) <= room:
		im.data, im.MIME, im.W, im.H, im.Small = pr.thumb, "image/jpeg", pr.tw, pr.th, true
	default:
		im.data, im.MIME, im.W, im.H, im.Small, im.Drop = pr.thumb, "image/jpeg", pr.tw, pr.th, true, true
	}
	if !im.Drop {
		im.ID = imgHash(im.data)
	}
}

// addImages prepares pictures aside and adds them to m once ready; read gives each picture's bytes. The conversation
// is saved again when they are.
func (p *aiPanel) addImages(m *aiMsg, names []string, read func(i int) ([]byte, error)) {
	if len(names) == 0 {
		return
	}
	ims := make([]*chatImg, len(names))
	for i, n := range names {
		ims[i] = &chatImg{Name: n, pending: true}
	}
	m.imgs = append(m.imgs, ims...)
	update := p.update
	if update == nil {
		update = func(fn func()) { fn() }
	}
	go func() {
		preps := make([]imgPrepared, len(ims))
		errs := make([]error, len(ims))
		for i := range ims {
			raw, err := read(i)
			if err == nil {
				preps[i], err = prepareImage(raw)
			}
			errs[i] = err
		}
		update(func() {
			for i, im := range ims {
				if errs[i] != nil {
					im.pending, im.Err = false, errs[i].Error()
					continue
				}
				im.keep(preps[i], imgChatBytes-p.imgUsed())
			}
			p.persist()
		})
	}()
}

// sentImages takes the pictures among the files attached to a message, for the message's thumbnails.
func (p *aiPanel) sentImages(m *aiMsg, files []fgAttachment) {
	var names, paths []string
	for _, f := range files {
		if f.Kind == fgImage && !f.HardDeny && !f.Invalid && f.Path != "" {
			names, paths = append(names, f.Name), append(paths, f.Path)
		}
	}
	p.addImages(m, names, func(i int) ([]byte, error) {
		fi, err := os.Stat(paths[i])
		if err != nil {
			return nil, err
		}
		if fi.Size() > imgMaxRead {
			return nil, fmt.Errorf(tr("图片文件过大（%s）"), fgSize(fi.Size()))
		}
		return os.ReadFile(paths[i])
	})
}

// modelImages adds the pictures of the model's answer to the answer being written.
func (p *aiPanel) modelImages(list []llm.Image) {
	m := p.last()
	if m == nil || m.kind != aiText {
		m = &aiMsg{kind: aiText}
		p.msgs = append(p.msgs, m)
	}
	names := make([]string, len(list))
	for i := range list {
		names[i] = fmt.Sprintf(tr("助手的图片 %d"), len(m.imgs)+i+1)
	}
	p.addImages(m, names, func(i int) ([]byte, error) { return list[i].Data, nil })
}

// imgSaves lists the pictures not yet written to the store, and marks them written.
func (p *aiPanel) imgSaves() []*chatImg {
	var out []*chatImg
	for _, m := range p.msgs {
		for _, im := range m.imgs {
			if im.ID != "" && !im.Drop && !im.saved && len(im.data) > 0 {
				im.saved = true
				out = append(out, im)
			}
		}
	}
	return out
}

// saveChatImages writes pictures of the conversation chat (off the main thread, after the conversation itself).
func saveChatImages(st *store.Store, chat string, list []*chatImg) {
	for _, im := range list {
		if err := st.SaveAIChatImage(context.Background(), chat, im.ID, im.MIME, im.data); err != nil {
			log.Printf("save assistant picture: %v", err)
		}
	}
}

// fillChatImages gives the pictures of a stored conversation their bytes.
func fillChatImages(st *store.Store, chat string, msgs []*aiMsg) {
	if st == nil || chat == "" {
		return
	}
	has := false
	for _, m := range msgs {
		has = has || len(m.imgs) > 0
	}
	if !has {
		return
	}
	got, err := st.AIChatImages(context.Background(), chat)
	if err != nil {
		log.Printf("load assistant pictures: %v", err)
		return
	}
	for _, m := range msgs {
		for _, im := range m.imgs {
			if g, ok := got[im.ID]; ok && im.ID != "" {
				im.data, im.saved = g.Data, true
				if im.MIME == "" {
					im.MIME = g.MIME
				}
			}
		}
	}
}

func imgRecs(list []*chatImg) []chatImg {
	if len(list) == 0 {
		return nil
	}
	out := make([]chatImg, len(list))
	for i, im := range list {
		out[i] = chatImg{ID: im.ID, Name: im.Name, MIME: im.MIME, W: im.W, H: im.H, OW: im.OW, OH: im.OH, Small: im.Small, Drop: im.Drop, Err: im.Err}
		if im.pending {
			out[i].Err = tr("已中断")
		}
	}
	return out
}

func imgsFromRecs(list []chatImg) []*chatImg {
	var out []*chatImg
	for _, r := range list {
		r := r
		out = append(out, &r)
	}
	return out
}

// imgMarkdown is what a picture becomes in a conversation copied as Markdown: a line of text, never its bytes.
func imgMarkdown(list []*chatImg) string {
	var b strings.Builder
	for _, im := range list {
		name := im.Name
		if name == "" {
			name = tr("图片")
		}
		b.WriteString("[" + tr("图片") + "：" + fgEscName(name) + "]\n")
	}
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	return b.String()
}

// ---- showing ----

// imgState is the window's picture state: the open viewer, and pictures downloaded on request.
type imgState struct {
	view     *chatImg // the picture open in the viewer
	viewRoot uint64   // the window it was opened in (its root element)
	viewSite uint64   // the thumbnail clicked, which draws the viewer (a picture may show twice)
	focus    bool     // give the viewer the focus (so Escape reaches it, not the composer)
	md       map[string]*chatImg
	net      map[string]*netImg
}

// imgFitSize is the size a w×h picture is shown at within maxW×maxH.
func imgFitSize(w, h int, maxW, maxH float32) (float32, float32) {
	if w <= 0 || h <= 0 {
		return maxW, maxH
	}
	fw, fh := float32(w), float32(h)
	s := min(1, maxW/fw, maxH/fh)
	return max(1, fw*s), max(1, fh*s)
}

// imgSource decodes the picture once.
func (im *chatImg) source() ui.ImageSource {
	if im.bmp == nil && !im.bad && len(im.data) > 0 {
		src, err := ui.DecodeImage(im.data)
		if err != nil {
			im.bad = true
			return nil
		}
		im.bmp = src
		if im.W == 0 || im.H == 0 {
			w, h := ui.ImageSize(src)
			im.W, im.H = int(w), int(h)
		}
	}
	return im.bmp
}

// chatImage draws a picture of the conversation at most maxW×maxH (and never wider than its column); a click opens it.
func (a *App) chatImage(c *ui.Context, tk *Tokens, im *chatImg, maxW, maxH float32) {
	w, _ := imgFitSize(im.W, im.H, maxW, maxH)
	src := im.source()
	if src == nil {
		why := im.Err
		switch {
		case im.pending:
			why = tr("正在处理图片…")
		case why == "" && im.bad:
			why = tr("图片已损坏，无法显示")
		case why == "":
			why = tr("图片没有保存在对话记录里")
		}
		box := ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(8, 10).Radius(8).Border(1, tk.Line).Background(tk.Sunken).MaxWidthPercent(100).
			Label(tr("图片") + " " + im.Name)
		box.Children(func() {
			ui.Icon(c, fgIImage).FontSize(14).TextColor(tk.Faint).Shrink(0)
			ui.Column(c).Gap(1).MinWidth(0).Children(func() {
				if im.Name != "" {
					ui.Text(c, im.Name).FontSize(11.5).FontWeight(600).SingleLine().Unselectable()
				}
				ui.Text(c, why).FontSize(11).TextColor(tk.Muted).Unselectable()
			})
		})
		return
	}
	label := im.Name
	if label == "" {
		label = tr("图片")
	}
	tip := tr("点击放大")
	if im.Small {
		tip += "\n" + tr("图片较大，对话记录里只保存了缩略图")
	}
	if im.Drop {
		tip += "\n" + tr("对话里的图片已超过上限，这张没有保存到对话记录")
	}
	b := ui.ButtonBase(c.Key("img")).Radius(8).Clip().Border(1, tk.Line).Background(tk.Sunken).Cursor(ui.CursorPointer).
		MaxWidthPercent(100).Tooltip(tip).Label(fmt.Sprintf(tr("图片 %s，点击放大"), label))
	if b.Hovered() {
		b.BorderColor(tk.Accent.Alpha(0.6))
	}
	b.Children(func() {
		ui.Image(c.Key("bmp"), src).Width(w).MaxWidthPercent(100).Unselectable()
	})
	if b.Clicked() {
		a.img.view, a.img.viewRoot, a.img.viewSite, a.img.focus = im, c.Root().ID(), b.ID(), true
	}
	if im.Small || im.Drop {
		note := tr("仅保存了缩略图")
		if im.Drop {
			note = tr("未保存到对话记录")
		}
		ui.Text(c.Key("imgnote"), note).FontSize(10.5).TextColor(tk.Faint).Unselectable()
	}
	if a.img.view == im && a.img.viewSite == b.ID() && a.img.viewRoot == c.Root().ID() {
		a.imgViewer(c, tk, im)
	}
}

// chatImages draws the pictures of a message in a row that wraps.
func (a *App) chatImages(c *ui.Context, tk *Tokens, list []*chatImg, maxW, maxH float32, end bool) {
	if len(list) == 0 {
		return
	}
	row := ui.Row(c.Key("imgs")).Gap(6).Wrap().AlignItems(ui.End).MaxWidthPercent(100)
	if end {
		row.Justify(ui.End)
	}
	row.Children(func() {
		for i, im := range list {
			ui.Column(c.Key(i)).Gap(2).MinWidth(0).AlignItems(ui.End).Children(func() { a.chatImage(c, tk, im, maxW, maxH) })
		}
	})
}

// imgViewer draws the viewer of the picture open (by the thumbnail that opened it).
func (a *App) imgViewer(c *ui.Context, tk *Tokens, im *chatImg) {
	st := &a.img
	src := im.source()
	if src == nil {
		st.view = nil
		return
	}
	ww, wh := safeSize(c)
	close := func() { st.view = nil }
	ui.Overlay(c, func() {
		back := ui.Column(c.Key("imgview")).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			close()
			return
		}
		back.Children(func() {
			w, h := imgFitSize(im.W, im.H, max(80, ww-64), max(80, wh-120))
			a.dialogSurface(ui.Column(c.Key("imgbox")).Radius(12), tk).Border(1, tk.Line).Padding(10).Gap(8).MaxWidthPercent(100).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					name := im.Name
					if name == "" {
						name = tr("图片")
					}
					ui.Column(c).Grow(1).Basis(0).MinWidth(120).Gap(1).Children(func() {
						ui.Text(c, name).FontSize(12.5).FontWeight(650).SingleLine()
						sub := fmt.Sprintf("%d×%d", im.W, im.H)
						if im.OW > im.W {
							sub = fmt.Sprintf(tr("%d×%d（原图 %d×%d）"), im.W, im.H, im.OW, im.OH)
						}
						if im.Small {
							sub += " · " + tr("仅保存了缩略图")
						}
						ui.Text(c, sub).FontSize(11).TextColor(tk.Muted).SingleLine()
					})
					if smallButton(c, tk, tr("复制图片"), iCopy).Clicked() {
						if b := imgAsPNG(im); b != nil {
							c.Services().WriteClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, b))))
							c.Toast(tr("已复制图片"))
						}
					}
					if smallButton(c, tk, tr("另存为"), iSave).Clicked() {
						a.saveChatImage(im)
					}
					cb := smallButton(c, tk, tr("关闭"), iX)
					if st.focus {
						st.focus = false
						cb.Focus()
					}
					if cb.Clicked() {
						close()
					}
				})
				ui.Image(c.Key("big"), src).Size(w, h).Fit(ui.Contain).Radius(6).Unselectable()
			})
		})
		if back.Clicked() {
			close()
		}
	})
}

// imgAsPNG is the picture as PNG, for the clipboard.
func imgAsPNG(im *chatImg) []byte {
	if im.MIME == "image/png" {
		return im.data
	}
	m, _, err := image.Decode(bytes.NewReader(im.data))
	if err != nil {
		return nil
	}
	return imgPNG(m)
}

// saveChatImage asks where to save the picture and writes it there.
func (a *App) saveChatImage(im *chatImg) {
	ext := ".png"
	switch im.MIME {
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	case "image/webp":
		ext = ".webp"
	case "image/svg+xml":
		ext = ".svg"
	}
	name := strings.TrimSuffix(im.Name, filepath.Ext(im.Name))
	if name == "" || strings.ContainsAny(name, `/\`) {
		name = "image"
	}
	data := im.data
	a.pickSaveAny(tr("另存图片"), name+ext, func(dest string) {
		if dest == "" {
			return
		}
		if err := os.WriteFile(dest, data, 0o600); err != nil {
			a.toastMsg = tr("图片没能保存：") + err.Error()
			return
		}
		a.toastMsg = tr("图片已保存")
	})
}
