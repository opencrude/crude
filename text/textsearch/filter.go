package textsearch

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/charlievieth/strcase"
)

// Filter is for interactive searches without an explicit regex switch.
// Callers with a switch, particularly replacements, always use Compile.
type Filter struct {
	text string
	re   *regexp.Regexp
}

// CompileFilter recognizes deliberate RE2 syntax, but not a lone dot, a
// filename extension or the separator in a Windows path. Incomplete input
// stays searchable with the surface's ordinary matching rules.
func CompileFilter(text string) Filter {
	f := Filter{text: text}
	if text == "" || len(text) > 4096 || strings.HasPrefix(text, `\\`) ||
		len(text) > 2 && text[1] == ':' && strings.ContainsAny(text[2:3], `/\`) {
		return f
	}
	if strings.ContainsAny(text, `^$|[(*+?{`) || strings.Contains(text, `\.`) || strings.HasPrefix(text, `\`) || strings.Contains(text, `\b`) || strings.Contains(text, `\d`) || strings.Contains(text, `\s`) || strings.Contains(text, `\w`) {
		f.re, _ = regexp.Compile("(?im)" + text)
	}
	return f
}

// Empty reports whether no search text was supplied.
func (f Filter) Empty() bool { return f.text == "" }

// Regex reports whether the query overrides the surface's default matcher.
func (f Filter) Regex() bool { return f.re != nil }

// Match checks the original fields independently, without synthetic separators.
func (f Filter) Match(fields ...string) bool {
	if f.text == "" {
		return true
	}
	for _, s := range fields {
		if f.re != nil {
			if f.re.MatchString(s) {
				return true
			}
		} else if strcase.Contains(s, f.text) {
			return true
		}
	}
	return false
}

// MatchRow preserves literal phrases spanning adjacent columns, but applies
// regex anchors to each field rather than to a synthetic line of metadata.
func (f Filter) MatchRow(fields ...string) bool {
	if f.Regex() {
		return f.Match(fields...)
	}
	return f.Empty() || f.Match(strings.Join(fields, " "))
}

// Positions returns rune offsets for the first regex match, or the usual
// fuzzy highlight when a path or tree query has no pattern.
func (f Filter) Positions(value string) ([]int, int, bool) {
	if f.re == nil {
		return Fuzzy(value, f.text, false)
	}
	match := f.re.FindStringIndex(value)
	if match == nil {
		return nil, 0, false
	}
	start := utf8.RuneCountInString(value[:match[0]])
	pos := make([]int, utf8.RuneCountInString(value[match[0]:match[1]]))
	for i := range pos {
		pos[i] = start + i
	}
	return pos, len(pos) - start, true
}

// CompileAutomatic keeps the exact byte ranges needed by comparison readers.
func CompileAutomatic(query string) (*Matcher, error) {
	if f := CompileFilter(query); f.Regex() {
		return &Matcher{re: f.re, options: Options{Regex: true}}, nil
	}
	return Compile(query, Options{})
}
