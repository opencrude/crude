package snippet

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"crude/types/insight"
	"github.com/dlclark/regexp2"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// ApplyTransform evaluates a compiled template replacement over a bounded
// field value. It follows the upstream format operations, not Go's replace
// expression syntax. It never uses ambient variables or runs scripts.
func ApplyTransform(spec *insight.SnippetTransform, value string) (string, error) {
	if spec == nil {
		return value, nil
	}
	if len(value) > MaxExpandedBytes || len(spec.Pattern) > 2048 || len(spec.Format) > MaxOccurrences || !utf8.ValidString(value) {
		return "", ErrLimit
	}
	opts := regexp2.RegexOptions(regexp2.ECMAScript)
	var global, sticky bool
	for _, flag := range spec.Flags {
		switch flag {
		case 'i':
			opts |= regexp2.IgnoreCase
		case 'm':
			opts |= regexp2.Multiline
		case 's':
			opts |= regexp2.Singleline
		case 'u':
			opts |= regexp2.Unicode
		case 'g':
			global = true
		case 'y':
			sticky = true
		case 'd': // capture offsets do not change output
		default:
			return "", ErrUnsupported
		}
	}
	re, err := regexp2.Compile(spec.Pattern, opts)
	if err != nil {
		return "", err
	}
	re.MatchTimeout = 10 * time.Millisecond
	for _, part := range spec.Format {
		if part.Group != nil && (*part.Group < 0 || *part.Group > MaxStop) {
			return "", ErrInvalid
		}
	}
	runes := []rune(value)
	hit, err := re.FindRunesMatch(runes)
	if err != nil {
		return "", err
	}
	if hit == nil || sticky && hit.Index != 0 {
		for _, part := range spec.Format {
			if part.Else != nil && *part.Else != "" {
				return replaceGroups(spec, nil)
			}
		}
		return value, nil
	}
	var out strings.Builder
	last := 0
	for hit != nil {
		if sticky && hit.Index != last {
			break
		}
		out.WriteString(string(runes[last:hit.Index]))
		replacement, err := replaceGroups(spec, hit)
		if err != nil {
			return "", err
		}
		if out.Len()+len(replacement) > MaxExpandedBytes {
			return "", ErrLimit
		}
		out.WriteString(replacement)
		last = hit.Index + hit.Length
		if !global {
			break
		}
		hit, err = re.FindNextMatch(hit)
		if err != nil {
			return "", err
		}
	}
	out.WriteString(string(runes[last:]))
	if out.Len() > MaxExpandedBytes {
		return "", ErrLimit
	}
	return out.String(), nil
}

func replaceGroups(spec *insight.SnippetTransform, hit *regexp2.Match) (string, error) {
	var out strings.Builder
	for _, part := range spec.Format {
		text := part.Text
		if part.Group != nil {
			text = ""
			if hit != nil {
				if group := hit.GroupByNumber(*part.Group); group != nil {
					text = group.String()
				}
			}
			switch {
			case part.Operation != "":
				replacement, ok := formatCase(part.Operation, text)
				if !ok {
					return "", fmt.Errorf("%w: case conversion %s", ErrUnsupported, part.Operation)
				}
				text = replacement
			case text != "" && part.If != nil:
				text = *part.If
			case text == "" && part.Else != nil:
				text = *part.Else
			}
		}
		if len(text) > MaxExpandedBytes-out.Len() {
			return "", ErrLimit
		}
		out.WriteString(text)
	}
	return out.String(), nil
}

var words = regexp.MustCompile(`[\pL0-9]+`)
var camelBoundary = regexp.MustCompile(`(\p{Ll})(\p{Lu})`)
var snakeSeparators = regexp.MustCompile(`[\s-]+`)

func formatCase(op, value string) (string, bool) {
	upper, lower := cases.Upper(language.Und), cases.Lower(language.Und)
	first := func(value string, change func(string) string) string {
		if value == "" {
			return ""
		}
		_, n := utf8.DecodeRuneInString(value)
		return change(value[:n]) + value[n:]
	}
	switch op {
	case "upcase":
		return upper.String(value), true
	case "downcase":
		return lower.String(value), true
	case "capitalize":
		return first(value, upper.String), true
	case "camelcase", "pascalcase":
		parts := words.FindAllString(value, -1)
		if len(parts) == 0 {
			return value, true
		}
		for i, word := range parts {
			change := upper.String
			if i == 0 && op == "camelcase" {
				change = lower.String
			}
			parts[i] = first(word, change)
		}
		return strings.Join(parts, ""), true
	case "snakecase":
		return lower.String(snakeSeparators.ReplaceAllString(camelBoundary.ReplaceAllString(value, "${1}_${2}"), "_")), true
	case "kebabcase":
		parts := words.FindAllString(camelBoundary.ReplaceAllString(value, "${1}-${2}"), -1)
		if len(parts) == 0 {
			return value, true
		}
		return lower.String(strings.Join(parts, "-")), true
	default:
		return "", false
	}
}
