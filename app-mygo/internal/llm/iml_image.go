package llm

// Images in messages and what a model is known to see. The client speaks the OpenAI-compatible chat API only: an image
// goes as an "image_url" content part holding a data: URL. Anthropic's native API (kind "anthropic") is not spoken by
// this client at all. A message without images is encoded exactly as before.

import (
	"encoding/base64"
	"encoding/json"
	"strings"
)

// Image is a picture that goes with a message. It is never part of the JSON of a stored message: it is encoded into
// the request only (see Message.MarshalJSON).
type Image struct {
	ID   string // the attachment it came from, so a withdrawn permission can take it out of the history
	Name string
	MIME string // image/png, image/jpeg
	Data []byte
}

// MarshalJSON writes Content as a string, or as a list of parts (text, then one image_url per image) when the message
// has images.
func (m Message) MarshalJSON() ([]byte, error) {
	type plain Message
	if len(m.Images) == 0 {
		return json.Marshal(plain(m))
	}
	type part struct {
		Type     string            `json:"type"`
		Text     string            `json:"text,omitempty"`
		ImageURL map[string]string `json:"image_url,omitempty"`
	}
	parts := make([]part, 0, 1+len(m.Images))
	if m.Content != "" {
		parts = append(parts, part{Type: "text", Text: m.Content})
	}
	for _, im := range m.Images {
		mime := im.MIME
		if mime == "" {
			mime = "image/png"
		}
		parts = append(parts, part{Type: "image_url", ImageURL: map[string]string{"url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(im.Data)}})
	}
	return json.Marshal(struct {
		plain
		Content []part `json:"content"`
	}{plain(m), parts})
}

// Vision says whether a model takes images.
type Vision int

const (
	VisionUnknown Vision = iota // nothing is known about the model: sending is allowed, with a notice
	VisionYes
	VisionNo
)

func (v Vision) String() string { return [...]string{"unknown", "yes", "no"}[v] }

// SettingVision is the setting that overrides the guess: "auto" (default, from the model name), "yes" or "no".
const SettingVision = "assistant.vision"

// ModelVision decides whether a model takes images. override is the value of SettingVision: "yes" and "no" win over
// the name; anything else guesses from the model name, and a name that is not recognised is VisionUnknown.
func ModelVision(model, override string) Vision {
	switch strings.ToLower(strings.TrimSpace(override)) {
	case "yes", "true", "on":
		return VisionYes
	case "no", "false", "off":
		return VisionNo
	}
	m := strings.ToLower(model)
	if m == "" {
		return VisionUnknown
	}
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(m, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("vision", "-vl", "vl-", "_vl", "llava", "minicpm-v", "moondream", "pixtral", "bakllava", "qwen2.5vl", "qwen2-vl", "qwen3-vl", "internvl", "glm-4v", "gemma3", "llama3.2-vision", "llama4", "granite3.2-vision"):
		return VisionYes
	case has("embed", "rerank", "whisper", "tts", "coder", "gpt-3.5", "deepseek", "o1-mini", "o3-mini", "gpt-4-32k", "gpt-4-0613", "text-"):
		return VisionNo
	case has("gpt-4o", "gpt-4.1", "gpt-4.5", "gpt-5", "gpt-4-turbo", "claude", "gemini", "o1", "o3", "o4", "grok-4", "grok-2-vision", "mistral-medium", "mistral-large-2", "mistral-small-3"):
		return VisionYes
	}
	return VisionUnknown
}
