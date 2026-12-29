package voicelink

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Tidy repairs the spaces that captions have around punctuation, for example
// "a walk .That's a typo , so". The words stay as they are, also ".env".
func Tidy(text string) string {
	var out strings.Builder
	for word := range strings.FieldsSeq(text) {
		rest := strings.TrimLeft(word, ".,?!;:")
		marks := word[:len(word)-len(rest)]
		first, size := utf8.DecodeRuneInString(rest)
		second, _ := utf8.DecodeRuneInString(rest[size:])
		sentence := unicode.IsUpper(first) && !unicode.IsUpper(second) || unicode.IsLetter(first) && marks != "." || first == '¿' || first == '¡'
		if marks != "" && (rest == "" || sentence) {
			if out.Len() > 0 {
				out.WriteString(marks) // they belong to the word before
			}
			word = rest
		}
		if word != "" && out.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(word)
	}
	return out.String()
}
