package voice

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// values are the named request values a template may use. A zero value
// leaves its field out of the request.
type values map[string]any

// fill returns a copy of the template with every placeholder replaced. A
// string that is exactly "{name}" takes the value's own type (a number stays
// a number) and its key is dropped when the value is empty; other strings
// interpolate. An object left empty by dropped keys is dropped too.
func fill(template map[string]any, v values) map[string]any {
	out := make(map[string]any, len(template))
	for key, raw := range template {
		if filled, keep := fillValue(raw, v); keep {
			out[key] = filled
		}
	}
	return out
}

func fillValue(raw any, v values) (any, bool) {
	switch t := raw.(type) {
	case string:
		if name, ok := placeholder(t); ok {
			value, present := v[name]
			if !present || empty(value) {
				return nil, false
			}
			return value, true
		}
		return interpolate(t, v), true
	case map[string]any:
		inner := fill(t, v)
		return inner, len(inner) > 0
	case []any:
		out := make([]any, 0, len(t))
		for _, item := range t {
			if filled, keep := fillValue(item, v); keep {
				out = append(out, filled)
			}
		}
		return out, true
	default:
		return raw, true
	}
}

func placeholder(s string) (string, bool) {
	if len(s) > 2 && s[0] == '{' && s[len(s)-1] == '}' && !strings.ContainsAny(s[1:len(s)-1], "{} ") {
		return s[1 : len(s)-1], true
	}
	return "", false
}

func interpolate(s string, v values) string {
	if !strings.Contains(s, "{") {
		return s
	}
	var b strings.Builder
	for {
		open := strings.IndexByte(s, '{')
		if open < 0 {
			b.WriteString(s)
			return b.String()
		}
		end := strings.IndexByte(s[open:], '}')
		if end < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:open])
		b.WriteString(text(v[s[open+1:open+end]]))
		s = s[open+end+1:]
	}
}

func empty(value any) bool {
	switch t := value.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case float64:
		return t == 0
	case int:
		return t == 0
	}
	return false
}

func text(value any) string {
	switch t := value.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case bool:
		return strconv.FormatBool(t)
	}
	data, _ := json.Marshal(value)
	return string(data)
}

// fillFields fills a multipart field template; empty fields are left out.
func fillFields(template map[string]string, v values) map[string]string {
	out := make(map[string]string, len(template))
	for key, raw := range template {
		if name, ok := placeholder(raw); ok {
			if value := text(v[name]); value != "" && !empty(v[name]) {
				out[key] = value
			}
			continue
		}
		out[key] = interpolate(raw, v)
	}
	return out
}

// merge returns base with extra's keys added (extra wins).
func merge[V any](base, extra map[string]V) map[string]V {
	out := maps.Clone(base)
	if out == nil {
		out = map[string]V{}
	}
	maps.Copy(out, extra)
	return out
}

// lookup reads a dotted path ("data.audio") from decoded JSON.
func lookup(doc any, path string) (any, bool) {
	current := doc
	for _, key := range strings.Split(path, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		if current, ok = object[key]; !ok {
			return nil, false
		}
	}
	return current, true
}

// lookupString reads a string at path.
func lookupString(doc any, path string) string {
	value, _ := lookup(doc, path)
	s, _ := value.(string)
	return s
}

// sortedKeys orders a template's keys so requests are reproducible.
func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}
