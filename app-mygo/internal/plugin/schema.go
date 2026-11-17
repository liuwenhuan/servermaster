package plugin

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
)

// Schema is the JSON Schema of plugin.yaml. It is generated from the Go types of the manifest (their yaml names,
// omitempty, and the enum / pattern / desc struct tags), so the schema cannot drift from what Parse accepts; the
// file docs/plugin-manifest.schema.json is held equal to it by a test.
func Schema() []byte {
	defs := map[string]any{}
	root := schemaOf(reflect.TypeOf(Manifest{}), defs, true)
	root["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	root["title"] = "ServerMaster plugin manifest (plugin.yaml), api 1"
	root["$defs"] = defs
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(root)
	return buf.Bytes()
}

func schemaOf(t reflect.Type, defs map[string]any, top bool) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int64:
		return map[string]any{"type": "integer"}
	case reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Interface:
		return map[string]any{}
	case reflect.Slice:
		return map[string]any{"type": "array", "items": schemaOf(t.Elem(), defs, false)}
	case reflect.Map:
		if t.Elem().Kind() == reflect.Interface {
			return map[string]any{"type": "object"}
		}
		return map[string]any{"type": "object", "additionalProperties": schemaOf(t.Elem(), defs, false)}
	case reflect.Struct:
		if !top {
			if _, ok := defs[t.Name()]; !ok {
				defs[t.Name()] = map[string]any{} // guards recursion
				defs[t.Name()] = structSchema(t, defs)
			}
			return map[string]any{"$ref": "#/$defs/" + t.Name()}
		}
		return structSchema(t, defs)
	}
	return map[string]any{}
}

func structSchema(t reflect.Type, defs map[string]any) map[string]any {
	props := map[string]any{}
	var required []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("yaml")
		if tag == "-" || !f.IsExported() {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if name == "" {
			name = strings.ToLower(f.Name)
		}
		s := schemaOf(f.Type, defs, false)
		if _, isRef := s["$ref"]; isRef && (f.Tag.Get("desc") != "") {
			s = map[string]any{"allOf": []any{s}}
		}
		if v := f.Tag.Get("desc"); v != "" {
			s["description"] = v
		}
		if v := f.Tag.Get("enum"); v != "" {
			s["enum"] = strings.Split(v, ",")
		}
		if v := f.Tag.Get("pattern"); v != "" {
			s["pattern"] = v
		}
		props[name] = s
		if !strings.Contains(opts, "omitempty") {
			required = append(required, name)
		}
	}
	m := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}
