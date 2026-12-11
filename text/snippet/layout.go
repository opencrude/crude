package snippet

import (
	"strings"

	"crude/types/insight"
)

// LayoutTemplate applies the document's line ending and line indentation to a
// compiled template, preserving every field boundary in the resulting bytes.
func LayoutTemplate(text string, plan *insight.CompletionSnippet, indent, ending string) (string, *insight.CompletionSnippet, error) {
	if ending != "\n" && ending != "\r\n" || len(indent) > 256 || strings.Trim(indent, " \t") != "" {
		return "", nil, ErrInvalid
	}
	if !strings.Contains(text, "\n") || indent == "" && ending == "\n" && !strings.Contains(text, "\r") {
		return text, plan, nil
	}
	offsets := make([]int, len(text)+1)
	var out strings.Builder
	for pos := 0; pos < len(text); {
		offsets[pos] = out.Len()
		size := 1
		if text[pos] == '\r' && pos+1 < len(text) && text[pos+1] == '\n' {
			offsets[pos+1] = out.Len()
			size = 2
		}
		if text[pos+size-1] == '\n' {
			out.WriteString(ending)
			if pos+size < len(text) {
				out.WriteString(indent)
			}
		} else {
			out.WriteByte(text[pos])
		}
		pos += size
		if out.Len() > MaxExpandedBytes {
			return "", nil, ErrLimit
		}
	}
	offsets[len(text)] = out.Len()
	if plan != nil {
		detached := insight.CloneCompletionItem(insight.CompletionItem{Snippet: plan}).Snippet
		for i := range detached.Occurrences {
			field := &detached.Occurrences[i]
			if field.StartByte < 0 || field.EndByte < field.StartByte || field.EndByte > len(text) {
				return "", nil, ErrInvalid
			}
			field.StartByte, field.EndByte = offsets[field.StartByte], offsets[field.EndByte]
		}
		detached.TextSHA256 = textDigest(out.String())
		if err := Validate(out.String(), detached); err != nil {
			return "", nil, err
		}
		plan = detached
	}
	return out.String(), plan, nil
}
