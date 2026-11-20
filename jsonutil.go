package aiconv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

func marshal(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("aiconv: %w", err)
	}
	return b, nil
}

func bytesTrim(b []byte) []byte {
	return bytes.TrimSpace(b)
}

func blank(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "null"
}

func asString(raw json.RawMessage) (string, bool) {
	if blank(raw) {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	return "", false
}

func reasoningText(raw json.RawMessage) string {
	if s, ok := asString(raw); ok {
		return s
	}
	var one struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &one) == nil && one.Text != "" {
		return one.Text
	}
	var many []struct {
		Text    string `json:"text"`
		Summary []struct {
			Text string `json:"text"`
		} `json:"summary"`
	}
	if json.Unmarshal(raw, &many) == nil {
		var b strings.Builder
		for _, m := range many {
			b.WriteString(m.Text)
			for _, s := range m.Summary {
				b.WriteString(s.Text)
			}
		}
		return b.String()
	}
	return ""
}

func decodeStrings(raw json.RawMessage) []string {
	if blank(raw) {
		return nil
	}
	if s, ok := asString(raw); ok {
		if s == "" {
			return nil
		}
		return []string{s}
	}
	var out []string
	if json.Unmarshal(raw, &out) == nil {
		return out
	}
	return nil
}

func decodeToolChoice(raw json.RawMessage) string {
	if blank(raw) {
		return ""
	}
	var name string
	if json.Unmarshal(raw, &name) == nil {
		switch strings.ToLower(name) {
		case "auto", "none", "required":
			return strings.ToLower(name)
		default:
			return ""
		}
	}
	var o struct {
		Type     string `json:"type"`
		Name     string `json:"name"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(raw, &o) != nil {
		return ""
	}
	n := o.Name
	if n == "" {
		n = o.Function.Name
	}
	switch strings.ToLower(o.Type) {
	case "function", "tool":
		if n != "" {
			return "name:" + n
		}
	case "any":
		return "required"
	case "auto", "none", "required":
		return strings.ToLower(o.Type)
	}
	if n != "" {
		return "name:" + n
	}
	return ""
}

func rawObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if blank(raw) {
		return nil, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func dropKey(raw json.RawMessage, key string) json.RawMessage {
	m, err := rawObject(raw)
	if err != nil || len(m) == 0 {
		return nil
	}
	delete(m, key)
	if len(m) == 0 {
		return nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return b
}

func putRaw(m map[string]any, k string, raw json.RawMessage) {
	if !blank(raw) {
		m[k] = raw
	}
}

func anthID(id string) string {
	if id == "" {
		return "toolu_" + newID()
	}
	var b strings.Builder
	for _, r := range id {
		if r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "toolu_" + newID()
	}
	return b.String()
}

func callID(id string) string {
	if strings.TrimSpace(id) == "" {
		return "call_" + newID()
	}
	return id
}

func mediaOr(mt, fallback string) string {
	if strings.TrimSpace(mt) == "" {
		return fallback
	}
	return mt
}
