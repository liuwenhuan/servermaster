package gui

// Pictures written in Markdown: ![alt](data:image/…;base64,…) is shown at once; ![alt](https://…) is never fetched by
// itself. It shows as a card (alt, site, "点击加载"), and only a click downloads it, through the app's proxy, at most
// netImgMax bytes and only as image/*. A picture downloaded stays for this run of the app.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/app-mygo/internal/redact"
)

const (
	netImgMax     = 10 << 20
	netImgTimeout = 20 * time.Second
)

// netImgClient is the client of the downloads (tests replace it).
var netImgClient = func() *http.Client { return netproxy.Default.HTTPClient(netImgTimeout) }

// mdImageRe is a picture in Markdown: ![alt](src) or ![alt](src "title").
var mdImageRe = regexp.MustCompile(`!\[([^\]]*)\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)`)

// mdImagePending is a data: picture whose end has not come yet (the answer is still streaming).
var mdImagePending = regexp.MustCompile(`!\[([^\]]*)\]\(\s*data:[^)]*$`)

// mdSplitImages cuts a paragraph into text and pictures.
func mdSplitImages(text string) []mdBlock {
	if !strings.Contains(text, "![") {
		return []mdBlock{{kind: "p", text: text}}
	}
	var out []mdBlock
	addText := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, mdBlock{kind: "p", text: s})
		}
	}
	pos := 0
	for _, m := range mdImageRe.FindAllStringSubmatchIndex(text, -1) {
		addText(text[pos:m[0]])
		out = append(out, mdBlock{kind: "img", text: text[m[2]:m[3]], lang: text[m[4]:m[5]]})
		pos = m[1]
	}
	rest := text[pos:]
	if loc := mdImagePending.FindStringSubmatchIndex(rest); loc != nil {
		addText(rest[:loc[0]])
		out = append(out, mdBlock{kind: "img", text: rest[loc[2]:loc[3]], lang: "data:"})
	} else {
		addText(rest)
	}
	return out
}

// mdImage draws a picture of Markdown: alt is b.text, the address b.lang.
func (a *App) mdImage(c *ui.Context, tk *Tokens, alt, src string) {
	switch {
	case strings.HasPrefix(src, "data:"):
		im := a.mdDataImage(src, alt)
		if im == nil {
			a.mdImageNote(c, tk, alt, tr("图片正在接收…"))
			return
		}
		a.chatImage(c, tk, im, 360, 270)
	case strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "http://"):
		a.netImageCard(c, tk, alt, src)
	default:
		a.mdImageNote(c, tk, alt, tr("不支持的图片地址"))
	}
}

func (a *App) mdImageNote(c *ui.Context, tk *Tokens, alt, why string) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(8, 10).Radius(8).Border(1, tk.Line).MaxWidthPercent(100).Children(func() {
		ui.Icon(c, fgIImage).FontSize(14).TextColor(tk.Faint).Shrink(0)
		if alt != "" {
			ui.Text(c, alt).FontSize(12).SingleLine().MinWidth(0).Unselectable()
		}
		ui.Text(c, why).FontSize(11.5).TextColor(tk.Muted).Unselectable()
	})
}

// mdDataImage decodes a data: picture once (nil while it is incomplete or when it is not a picture).
func (a *App) mdDataImage(src, alt string) *chatImg {
	key := mdImgKey(src)
	if a.img.md == nil {
		a.img.md = map[string]*chatImg{}
	}
	if im, ok := a.img.md[key]; ok {
		return im
	}
	mt, data, ok := llm.ParseDataURL(src)
	if !ok {
		return nil
	}
	im := &chatImg{Name: alt, MIME: mt, data: data}
	if im.source() == nil {
		im.Err = tr("图片已损坏，无法显示")
	}
	a.img.md[key] = im
	return im
}

// mdImgKey stands for a data: address without hashing all of it each frame: its length and three samples.
func mdImgKey(s string) string {
	n := len(s)
	sample := func(at int) string { return s[at:min(n, at+48)] }
	return fmt.Sprintf("%d|%s|%s|%s", n, sample(0), sample(n/2), sample(max(0, n-48)))
}

// netImg is a picture by address, downloaded when the user asked.
type netImg struct {
	loading bool
	err     string
	img     *chatImg
	// reveal: the address carries real values the model only saw as placeholders (display put them back); the card
	// asks before anything is sent.
	reveal []redact.Replacement
}

// mdRevealer is a session that tells which hidden values a text shown to the user carries (assistant.Session).
type mdRevealer interface {
	Revealed(text string) []redact.Replacement
}

// revealNote says what loading an address would give away: "这个地址包含你服务器的真实信息（…），打开会发给 host".
func revealNote(rv []redact.Replacement, host string) string {
	vals := make([]string, 0, len(rv))
	for _, r := range rv {
		vals = append(vals, r.Value)
	}
	return fmt.Sprintf(tr("这个地址包含你服务器的真实信息（%s），打开会发给 %s。"), strings.Join(vals, "、"), host)
}

func (a *App) netImageCard(c *ui.Context, tk *Tokens, alt, src string) {
	st := a.img.net[src]
	if st != nil && st.img != nil {
		a.chatImage(c, tk, st.img, 360, 270)
		return
	}
	host := src
	if u, err := url.Parse(src); err == nil && u.Host != "" {
		host = u.Host
	}
	title := alt
	if title == "" {
		title = tr("网络图片")
	}
	if st != nil && len(st.reveal) > 0 {
		ui.Column(c.Key("netimg-ask")).Gap(8).Padding(10, 12).Radius(8).Border(1, tk.Warn).MaxWidth(360).MaxWidthPercent(100).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, iWarn).FontSize(14).TextColor(tk.Warn).Shrink(0)
				ui.Text(c, revealNote(st.reveal, host)).FontSize(12).LineHeight(1.5).Grow(1).MinWidth(0)
			})
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if smallButton(c, tk, tr("不加载"), nil).Clicked() {
					delete(a.img.net, src)
				}
				if accentButton(c, tk, tr("仍然加载"), nil).Clicked() {
					a.loadNetImage(src, alt)
				}
			})
		})
		return
	}
	b := ui.ButtonBase(c.Key("netimg")).Row().Gap(8).AlignItems(ui.Center).Padding(8, 10).Radius(8).Border(1, tk.Line).
		Cursor(ui.CursorPointer).MaxWidth(360).MaxWidthPercent(100).Tooltip(src).Label(fmt.Sprintf(tr("网络图片「%s」（%s），点击加载"), title, host))
	if b.Hovered() {
		b.Background(tk.Sunken)
	}
	loading := st != nil && st.loading
	b.Children(func() {
		ui.Icon(c, fgIImage).FontSize(16).TextColor(tk.Faint).Shrink(0)
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, title).FontSize(12).FontWeight(600).SingleLine().Unselectable()
			ui.Text(c, host).FontSize(11).TextColor(tk.Muted).SingleLine().Unselectable()
			if st != nil && st.err != "" {
				ui.Text(c, st.err).FontSize(11).TextColor(tk.Bad).Unselectable()
			}
		})
		act := tr("点击加载")
		switch {
		case loading:
			act = tr("加载中…")
		case st != nil && st.err != "":
			act = tr("重试")
		}
		ui.Text(c, act).FontSize(11.5).FontWeight(600).TextColor(tk.Accent).Shrink(0).Unselectable()
	})
	if b.Clicked() && !loading {
		if a.mdReveal != nil {
			if rv := a.mdReveal.Revealed(src); len(rv) > 0 {
				if a.img.net == nil {
					a.img.net = map[string]*netImg{}
				}
				a.img.net[src] = &netImg{reveal: rv}
				return
			}
		}
		a.loadNetImage(src, alt)
	}
}

// loadNetImage downloads a picture the user asked for.
func (a *App) loadNetImage(src, alt string) {
	if a.img.net == nil {
		a.img.net = map[string]*netImg{}
	}
	st := &netImg{loading: true}
	a.img.net[src] = st
	go func() {
		data, err := fetchNetImage(src)
		var im *chatImg
		if err == nil {
			im = &chatImg{Name: alt, data: data}
			if im.source() == nil { // decoded here: a picture that does not decode is an error, not an empty card
				err = errors.New(tr("下载的内容不是能显示的图片"))
			}
		}
		a.update(func() {
			st.loading = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.img = im
		})
	}()
}

// fetchNetImage downloads src: http or https only, image/* only, at most netImgMax bytes.
func fetchNetImage(src string) ([]byte, error) {
	u, err := url.Parse(src)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New(tr("不支持的图片地址"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), netImgTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "image/*")
	resp, err := netImgClient().Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errors.New(tr("下载超时"))
		}
		return nil, fmt.Errorf(tr("下载失败：%v"), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf(tr("服务器返回 %d"), resp.StatusCode)
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if !strings.HasPrefix(mt, "image/") {
		if mt == "" {
			mt = tr("未知")
		}
		return nil, fmt.Errorf(tr("不是图片（内容类型 %s）"), mt)
	}
	if resp.ContentLength > netImgMax {
		return nil, fmt.Errorf(tr("图片太大（超过 %d MB）"), netImgMax>>20)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, netImgMax+1))
	if err != nil {
		return nil, fmt.Errorf(tr("下载失败：%v"), err)
	}
	if len(data) > netImgMax {
		return nil, fmt.Errorf(tr("图片太大（超过 %d MB）"), netImgMax>>20)
	}
	return data, nil
}

// mdDataImagesOut replaces the data: pictures of a text by a line naming them, for copying as Markdown.
func mdDataImagesOut(s string) string {
	if !strings.Contains(s, "](data:") {
		return s
	}
	return mdImageRe.ReplaceAllStringFunc(s, func(m string) string {
		if !strings.Contains(m, "](data:") && !strings.Contains(m, "]( data:") {
			return m
		}
		alt := mdImageRe.FindStringSubmatch(m)[1]
		if alt == "" {
			alt = tr("图片")
		}
		return "[" + tr("图片") + "：" + alt + "]"
	})
}
