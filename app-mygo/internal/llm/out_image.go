package llm

// Pictures in what the model answers. OpenAI-compatible servers put them in a few shapes; the ones read here are:
//
//   - content as a list of parts instead of a string: {"type":"text","text":…}, {"type":"image_url","image_url":{"url":…}}
//     (or "image_url":"…"), {"type":"output_image"|"image","image_url"|"url":…, "b64_json"|"data":…, "mime_type":…},
//     and {"type":"image","source":{"type":"base64","media_type":…,"data":…}};
//   - an "images" list beside the content, as OpenRouter and some gateways send: the same parts.
//
// A data: URL or base64 becomes an Image of the Delta. An http(s) URL becomes Markdown text (![image](url)), which the
// interface shows as a card that downloads only when the user asks. Anything else is ignored, never an error.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
)

// maxOutImage is the largest picture taken from an answer (decoded bytes); a bigger one is dropped.
const maxOutImage = 20 << 20

// flexContent is a message's content as a string, a list of parts, or null.
type flexContent struct {
	Text   string
	Images []Image
	URLs   []string // pictures by address
}

func (f *flexContent) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	*f = flexContent{}
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		return json.Unmarshal(b, &f.Text)
	}
	var parts []json.RawMessage
	if b[0] == '[' {
		if json.Unmarshal(b, &parts) != nil {
			return nil
		}
	} else if b[0] == '{' {
		parts = []json.RawMessage{b}
	}
	var text strings.Builder
	for _, raw := range parts {
		var p outPart
		if json.Unmarshal(raw, &p) != nil {
			continue
		}
		switch strings.ToLower(p.Type) {
		case "text", "output_text":
			text.WriteString(p.Text)
			continue
		}
		f.addPart(p)
	}
	f.Text = text.String()
	return nil
}

// outPart is one part of content, or one entry of "images": every shape read above at once.
type outPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	ImageURL json.RawMessage `json:"image_url"`
	URL      string          `json:"url"`
	B64      string          `json:"b64_json"`
	Data     string          `json:"data"`
	MIME     string          `json:"mime_type"`
	Source   *struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
		URL       string `json:"url"`
	} `json:"source"`
}

func (f *flexContent) addPart(p outPart) {
	if len(p.ImageURL) > 0 {
		var s string
		if json.Unmarshal(p.ImageURL, &s) != nil {
			var o struct {
				URL string `json:"url"`
			}
			_ = json.Unmarshal(p.ImageURL, &o)
			s = o.URL
		}
		f.addURL(s, p.MIME)
		return
	}
	if p.Source != nil {
		if p.Source.Data != "" {
			f.addB64(p.Source.Data, p.Source.MediaType)
		} else {
			f.addURL(p.Source.URL, p.Source.MediaType)
		}
		return
	}
	switch {
	case p.B64 != "":
		f.addB64(p.B64, p.MIME)
	case p.Data != "":
		f.addURL(p.Data, p.MIME) // a data: URL or bare base64
	case p.URL != "":
		f.addURL(p.URL, p.MIME)
	}
}

func (f *flexContent) addURL(s, mime string) {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
	case strings.HasPrefix(s, "data:"):
		if m, b, ok := ParseDataURL(s); ok {
			f.add(m, b)
		}
	case strings.HasPrefix(s, "https://"), strings.HasPrefix(s, "http://"):
		f.URLs = append(f.URLs, s)
	default:
		f.addB64(s, mime)
	}
}

func (f *flexContent) addB64(s, mime string) {
	b, err := decodeB64(s)
	if err != nil {
		return
	}
	f.add(mime, b)
}

func (f *flexContent) add(mime string, b []byte) {
	if len(b) == 0 || len(b) > maxOutImage {
		return
	}
	if mime == "" || !strings.HasPrefix(mime, "image/") {
		mime = sniffImage(b)
		if mime == "" {
			return
		}
	}
	f.Images = append(f.Images, Image{MIME: mime, Data: b})
}

// markdown is the pictures by address as Markdown, to go after the text.
func (f *flexContent) markdown() string {
	var b strings.Builder
	for _, u := range f.URLs {
		b.WriteString("\n\n![image](" + strings.NewReplacer("(", "%28", ")", "%29", " ", "%20").Replace(u) + ")\n\n")
	}
	return b.String()
}

// ParseDataURL reads data:image/png;base64,…; ok is false for anything else (not base64, not a picture, bad data).
func ParseDataURL(s string) (mime string, data []byte, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(s), "data:")
	if !found {
		return "", nil, false
	}
	head, payload, found := strings.Cut(rest, ",")
	if !found {
		return "", nil, false
	}
	params := strings.Split(head, ";")
	mime = strings.ToLower(strings.TrimSpace(params[0]))
	b64 := false
	for _, p := range params[1:] {
		if strings.EqualFold(strings.TrimSpace(p), "base64") {
			b64 = true
		}
	}
	if !b64 || (mime != "" && !strings.HasPrefix(mime, "image/")) {
		return "", nil, false
	}
	b, err := decodeB64(payload)
	if err != nil || len(b) == 0 {
		return "", nil, false
	}
	if mime == "" {
		if mime = sniffImage(b); mime == "" {
			return "", nil, false
		}
	}
	return mime, b, true
}

func decodeB64(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, s)
	s = strings.TrimRight(s, "=")
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawURLEncoding.DecodeString(s)
}

// sniffImage names the format of a picture from its first bytes ("" when it is not one known).
func sniffImage(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg"
	case bytes.HasPrefix(b, []byte("GIF8")):
		return "image/gif"
	case len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	case bytes.HasPrefix(b, []byte("BM")):
		return "image/bmp"
	}
	return ""
}
