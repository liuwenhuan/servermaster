package assistant

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

// Tool results are redacted after they are decoded, string by string, and encoded again. Redacting the JSON text
// instead would let escapes hide values from the rules: a password with a quote or a backslash in it is written \" or
// \\ in JSON and is no longer the known value, "<" may be written <, a line break is the two characters \n that
// the key=value rule would swallow into the secret. Decoding resolves every escape form, and encoding again cannot
// break the JSON whatever the replacements are.

// redactResult redacts a tool result for the model and counts the replacements. A JSON result keeps its shape and the
// order of its keys; anything else is redacted as text.
func (s *Session) redactResult(result string) (string, int) {
	if s.cfg.Trusted {
		return result, 0
	}
	trim := strings.TrimSpace(result)
	if trim != "" && (trim[0] == '{' || trim[0] == '[' || trim[0] == '"') && json.Valid([]byte(trim)) {
		if out, n, ok := redactJSON(trim, s.redactField); ok {
			return out, n
		}
	}
	return s.redactText(result)
}

// redactField is redactText for one string of structured data: key is the name of the object field it is the value
// of ("" for keys themselves, array items and the top level).
func (s *Session) redactField(key, value string) (string, int) {
	text, paths := s.hideLocalPaths(value)
	out, n := s.red.RedactField(key, text)
	n += paths
	s.mu.Lock()
	s.redacted += n
	s.mu.Unlock()
	return out, n
}

// redactJSON rewrites a JSON document with every string (object keys included) passed through f. ok is false when the
// text is not one JSON value.
func redactJSON(raw string, f func(key, value string) (string, int)) (string, int, bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	type frame struct {
		obj bool
		n   int    // tokens written in this container
		key string // the last key (objects)
	}
	var stack []frame
	var b strings.Builder
	total := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", 0, false
		}
		key, isKey := "", false
		if len(stack) > 0 {
			top := &stack[len(stack)-1]
			if d, ok := tok.(json.Delim); !ok || d == '{' || d == '[' {
				switch {
				case top.obj && top.n%2 == 0:
					if top.n > 0 {
						b.WriteByte(',')
					}
					isKey = true
				case top.obj:
					b.WriteByte(':')
					key = top.key
				case top.n > 0:
					b.WriteByte(',')
				}
				top.n++
			}
		}
		switch v := tok.(type) {
		case json.Delim:
			b.WriteRune(rune(v))
			if v == '{' || v == '[' {
				stack = append(stack, frame{obj: v == '{'})
			} else {
				stack = stack[:len(stack)-1]
			}
		case string:
			if isKey {
				stack[len(stack)-1].key = v
			}
			out, n := f(key, v)
			total += n
			b.WriteString(jsonString(out))
		case json.Number:
			b.WriteString(v.String())
		case bool:
			if v {
				b.WriteString("true")
			} else {
				b.WriteString("false")
			}
		case nil:
			b.WriteString("null")
		}
	}
	if len(stack) != 0 {
		return "", 0, false
	}
	return b.String(), total, true
}

// jsonString encodes a string without HTML escaping (the model reads "<", not "<").
func jsonString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}
