package gui

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"
)

// A small Markdown view for what the assistant writes: headings, paragraphs, lists, quotes, code, tables, rules and the
// usual inline marks. Headings are only a little larger than the text; weight and color tell the levels apart.

type mdBlock struct {
	kind   string // h, p, ul, ol, quote, code, table, hr, img (text is the alt, lang the address)
	level  int    // heading level; list nesting
	text   string
	marker string     // list marker
	rows   [][]string // table
	lang   string
}

var (
	mdHeading = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	mdBullet  = regexp.MustCompile(`^(\s*)([-*+])\s+(.*)$`)
	mdNumber  = regexp.MustCompile(`^(\s*)(\d{1,3})[.)]\s+(.*)$`)
	mdRule    = regexp.MustCompile(`^\s{0,3}([-*_])(\s*[-*_]){2,}\s*$`)
	mdTableSp = regexp.MustCompile(`^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$`)
)

func mdCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func parseMarkdown(src string) []mdBlock {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var out []mdBlock
	var para []string
	flush := func() {
		if len(para) > 0 {
			out = append(out, mdSplitImages(strings.Join(para, " "))...) // pictures stand as blocks of their own (aiimg_md.go)
			para = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~"):
			flush()
			fence := t[:3]
			lang := strings.TrimSpace(t[3:])
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), fence); i++ {
				code = append(code, lines[i])
			}
			out = append(out, mdBlock{kind: "code", text: strings.Join(code, "\n"), lang: lang})
		case t == "":
			flush()
		case mdHeading.MatchString(t):
			flush()
			m := mdHeading.FindStringSubmatch(t)
			out = append(out, mdBlock{kind: "h", level: len(m[1]), text: m[2]})
		case mdRule.MatchString(l) && len(para) == 0:
			out = append(out, mdBlock{kind: "hr"})
		case strings.HasPrefix(t, ">"):
			flush()
			q := []string{strings.TrimSpace(strings.TrimPrefix(t, ">"))}
			for i+1 < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i+1]), ">") {
				i++
				q = append(q, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), ">")))
			}
			out = append(out, mdBlock{kind: "quote", text: strings.Join(q, " ")})
		case strings.Contains(l, "|") && i+1 < len(lines) && mdTableSp.MatchString(lines[i+1]) && strings.Contains(lines[i+1], "-"):
			flush()
			rows := [][]string{mdCells(l)}
			for i += 2; i < len(lines) && strings.Contains(lines[i], "|") && strings.TrimSpace(lines[i]) != ""; i++ {
				rows = append(rows, mdCells(lines[i]))
			}
			i--
			out = append(out, mdBlock{kind: "table", rows: rows})
		case mdBullet.MatchString(l):
			flush()
			m := mdBullet.FindStringSubmatch(l)
			out = append(out, mdBlock{kind: "ul", level: len(m[1]) / 2, marker: "•", text: m[3]})
		case mdNumber.MatchString(l):
			flush()
			m := mdNumber.FindStringSubmatch(l)
			out = append(out, mdBlock{kind: "ol", level: len(m[1]) / 2, marker: m[2] + ".", text: m[3]})
		default:
			if n := len(out); n > 0 && len(para) == 0 && (out[n-1].kind == "ul" || out[n-1].kind == "ol") && strings.HasPrefix(l, "  ") {
				out[n-1].text += " " + t // a wrapped list item
				continue
			}
			para = append(para, t)
		}
	}
	flush()
	return out
}

var mdInline = regexp.MustCompile("`([^`]+)`|\\*\\*([^*]+)\\*\\*|__([^_]+)__|~~([^~]+)~~|\\*([^*\\s][^*]*)\\*|\\b_([^_\\s][^_]*)_\\b|\\[([^\\]]+)\\]\\(([^)\\s]+)\\)")

// mdSpans turns one run of inline Markdown into spans; base is the weight/color of the text around it.
func mdSpans(tk *Tokens, s string, base ui.Span) []ui.Span {
	var out []ui.Span
	add := func(sp ui.Span, text string) {
		sp.Text = text
		out = append(out, sp)
	}
	pos := 0
	for _, m := range mdInline.FindAllStringSubmatchIndex(s, -1) {
		if m[0] > pos {
			add(base, s[pos:m[0]])
		}
		g := func(n int) string {
			if m[2*n] < 0 {
				return ""
			}
			return s[m[2*n]:m[2*n+1]]
		}
		sp := base
		switch {
		case g(1) != "":
			sp.Font, sp.Size, sp.Background, sp.Radius, sp.PaddingX = fontMono, 12, tk.Sunken, 4, 3
			add(sp, g(1))
		case g(2) != "" || g(3) != "":
			sp.Weight = 700
			add(sp, g(2)+g(3))
		case g(4) != "":
			sp.Strikethrough = true
			add(sp, g(4))
		case g(5) != "" || g(6) != "":
			sp.Italic = true
			add(sp, g(5)+g(6))
		default:
			sp.Color, sp.Underline = tk.Accent, true
			add(sp, g(7))
		}
		pos = m[1]
	}
	if pos < len(s) {
		add(base, s[pos:])
	}
	return out
}

func (a *App) mdText(c *ui.Context, tk *Tokens, s string, base ui.Span, size float32) ui.Element {
	return ui.RichText(c, mdSpans(tk, s, base)...).FontSize(size).LineHeight(1.55).Selectable()
}

// markdownView draws src; selectable text, wide code and tables scroll sideways inside their own box.
func (a *App) markdownView(c *ui.Context, tk *Tokens, src string) {
	ui.Column(c).Gap(8).Children(func() {
		prev := ""
		for i, b := range parseMarkdown(src) {
			c := c.Key(fmt.Sprintf("md%d", i))
			// Copied text keeps a blank line between blocks, one line break between the items of a list (aiclip.go).
			sep := "\n\n"
			if (b.kind == "ul" || b.kind == "ol") && (prev == "ul" || prev == "ol") {
				sep = "\n"
			}
			prev = b.kind
			switch b.kind {
			case "h":
				size, wt, col := float32(13), 600, tk.Muted
				switch b.level {
				case 1:
					size, wt, col = 15.5, 700, tk.Fg
				case 2:
					size, wt, col = 14.5, 650, tk.Accent
				case 3:
					size, wt, col = 13.5, 650, tk.Fg
				}
				ui.Column(c).Padding(4, 0, 0, 0).Children(func() {
					selNote(a.mdText(c, tk, b.text, ui.Span{Weight: wt, Color: col}, size), sep, "")
				})
			case "p":
				selNote(a.mdText(c, tk, b.text, ui.Span{}, 13), sep, "")
			case "ul", "ol":
				ui.Row(c).Padding(0, 0, 0, float32(b.level)*16).Gap(6).AlignItems(ui.Start).Children(func() {
					selNote(ui.Text(c, b.marker).Width(18).Shrink(0).TextColor(tk.Muted).TextAlign(ui.End).LineHeight(1.55), sep, " ")
					ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() { selNote(a.mdText(c, tk, b.text, ui.Span{}, 13), sep, "") })
				})
			case "quote":
				ui.Row(c).Gap(10).Children(func() {
					ui.Box(c).Width(3).Radius(2).Background(tk.Line2).Shrink(0)
					ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() { selNote(a.mdText(c, tk, b.text, ui.Span{Color: tk.Muted}, 13), sep, "") })
				})
			case "hr":
				ui.Box(c).Height(1).FillWidth().Background(tk.Line).Margin(4, 0)
			case "code":
				ui.Column(c).Radius(8).Background(tk.Sunken).Border(1, tk.Line).Clip().Children(func() {
					if b.lang != "" {
						ui.Text(c, b.lang).FontSize(10.5).TextColor(tk.Faint).Padding(5, 10, 0, 10).Unselectable() // a label, not part of the code
					}
					ui.ScrollHorizontal(c).Children(func() {
						selNote(ui.Text(c, b.text).Font(fontMono).FontSize(12).Padding(8, 10).NoWrap().Selectable().LineHeight(1.45), sep, "")
					})
				})
			case "table":
				a.mdTable(c, tk, b.rows, sep)
			case "img":
				ui.Column(c).AlignItems(ui.Start).Gap(2).Children(func() { a.mdImage(c, tk, b.text, b.lang) })
			}
		}
	})
}

func (a *App) mdTable(c *ui.Context, tk *Tokens, rows [][]string, sep string) {
	ui.Column(c).Radius(8).Border(1, tk.Line).Clip().Children(func() {
		for r, row := range rows {
			line := ui.Row(c.Key(fmt.Sprintf("tr%d", r))).Padding(6, 10).Gap(10).AlignItems(ui.Start)
			if r == 0 {
				line.Background(tk.Sunken.Alpha(0.7))
			} else {
				line.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
			}
			line.Children(func() {
				for k, cell := range row {
					base := ui.Span{}
					if r == 0 {
						base.Weight = 650
					}
					cellSep := "\t" // copied as tab-separated rows
					switch {
					case k == 0 && r == 0:
						cellSep = sep
					case k == 0:
						cellSep = "\n"
					}
					ui.Column(c.Key(fmt.Sprintf("tc%d", k))).Grow(1).Basis(0).MinWidth(0).Children(func() {
						selNote(a.mdText(c, tk, cell, base, 12.5), cellSep, "")
					})
				}
			})
		}
	})
}
