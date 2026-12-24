package textsearch

import (
	"iter"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charlievieth/strcase"
)

type Options struct{ CaseSensitive, WholeWord, Regex bool }

type Match struct {
	Start, End int
	Indices    []int
}

type Matcher struct {
	re           *regexp.Regexp
	continuation *regexp.Regexp
	options      Options
	literal      string
}

func Compile(query string, options Options) (*Matcher, error) {
	m := &Matcher{options: options}
	if query == "" {
		return m, nil
	}
	pattern := query
	if !options.Regex {
		pattern = regexp.QuoteMeta(pattern)
		m.literal = query
	}
	flags := "m"
	if !options.CaseSensitive {
		flags += "i"
	}
	re, err := regexp.Compile("(?" + flags + ")" + pattern)
	if err != nil {
		return nil, err
	}
	m.re = re
	if options.Regex && (strings.Contains(pattern, `^`) || strings.Contains(pattern, `\A`) || strings.Contains(pattern, `\b`) || strings.Contains(pattern, `\B`)) {
		// A continuation needs the preceding rune to preserve beginning and
		// word assertions. Canonicalize first: an open \Q quotes a raw suffix.
		expr, err := syntax.Parse(re.String(), syntax.Perl)
		if err != nil {
			return nil, err
		}
		m.continuation, err = regexp.Compile(`(?s:.)(?:` + expr.String() + `)`)
		if err != nil {
			return nil, err
		}
	}
	return m, nil
}

// FindAll returns non-overlapping matches against original UTF-8 bytes. A
// nonpositive limit means unlimited. Zero-width regex hits remain real matches.
func (m *Matcher) FindAll(text string, limit int) []Match {
	var matches []Match
	for hit := range m.Matches(text) {
		matches = append(matches, hit)
		if limit > 0 && len(matches) == limit {
			break
		}
	}
	return matches
}

// Matches yields non-overlapping source matches in order. Callers can stop
// at a requested result or discard non-whole words without materializing
// all occurrences and capture indices in a dense file.
func (m *Matcher) Matches(text string) iter.Seq[Match] {
	return m.scan(text, true)
}

// Spans yields the same source ranges as Matches without capture indices.
// Expand and AppendExpansion can recover captures from the original text.
func (m *Matcher) Spans(text string) iter.Seq[Match] {
	return m.scan(text, false)
}

func (m *Matcher) scan(text string, captures bool) iter.Seq[Match] {
	return func(yield func(Match) bool) {
		if m == nil || m.re == nil {
			return
		}
		// strcase retains original byte ranges even for simple folding
		// between different-width equivalents such as K/K and S/ſ.
		literal := m.literal != "" && utf8.ValidString(text)
		cut := strings.Cut
		if !m.options.CaseSensitive {
			cut = strcase.Cut
		}
		for offset, prevEnd := 0, -1; offset <= len(text); {
			var indices []int
			var start, end int
			if literal {
				before, after, found := cut(text[offset:], m.literal)
				if !found {
					return
				}
				start, end = offset+len(before), len(text)-len(after)
			} else {
				indices = m.findFrom(text, offset, captures)
				if indices == nil {
					return
				}
				start, end = indices[0], indices[1]
			}
			// As in regexp.FindAll, ignore an empty match immediately
			// following any other match, before whole-word filtering.
			if !(start == end && start == prevEnd) && (!m.options.WholeWord || wholeWord(text, start, end)) {
				if !captures {
					indices = nil
				} else if literal {
					indices = []int{start, end}
				}
				if !yield(Match{Start: start, End: end, Indices: indices}) {
					return
				}
			}
			offset, prevEnd = end, end
			if start == end {
				if end == len(text) {
					return
				}
				_, width := utf8.DecodeRuneInString(text[end:])
				offset += width
			}
		}
	}
}

func (m *Matcher) findFrom(text string, offset int, captures bool) []int {
	re := m.re
	if offset > 0 && m.continuation != nil {
		_, width := utf8.DecodeLastRuneInString(text[:offset])
		offset -= width
		re = m.continuation
	}
	var indices []int
	if captures {
		indices = re.FindStringSubmatchIndex(text[offset:])
	} else {
		indices = re.FindStringIndex(text[offset:])
	}
	if indices == nil {
		return nil
	}
	for i, index := range indices {
		if index >= 0 {
			indices[i] += offset
		}
	}
	if re == m.continuation {
		_, width := utf8.DecodeRuneInString(text[indices[0]:])
		indices[0] += width
	}
	return indices
}

// numberedGroup is a group by its number, as editors write it, or an escaped
// dollar sign, which is not one.
var numberedGroup = regexp.MustCompile(`\$\$|\$\d+`)

// Expand is the text that replaces match. In a pattern, $1 is the first group
// also before a letter: regexp alone reads $1st as a group with the name 1st,
// which is empty.
func (m *Matcher) Expand(text string, match Match, replacement string) string {
	if m == nil || !m.options.Regex || !strings.Contains(replacement, "$") {
		return replacement
	}
	return string(m.re.ExpandString(nil, groupTemplate(replacement), text, m.captures(text, match)))
}

func (m *Matcher) captures(text string, match Match) []int {
	if match.Indices != nil {
		return match.Indices
	}
	// Restart on the exact hit, not a sliced match: anchors, boundaries
	// and alternatives can depend on both surrounding runes.
	return m.findFrom(text, match.Start, true)
}

func groupTemplate(replacement string) string {
	return numberedGroup.ReplaceAllStringFunc(replacement, func(group string) string {
		if group == "$$" {
			return group
		}
		return "${" + group[1:] + "}"
	})
}

// AppendExpansion appends the replacement unless it exceeds the output budget.
// A single template can repeat a large captured range many times. Expand one
// reference at a time, keeping escaped dollar pairs together and leaving all
// group lookup and malformed-reference semantics to regexp.
func (m *Matcher) AppendExpansion(dst []byte, text string, match Match, replacement string, limit int) ([]byte, bool) {
	if limit < len(dst) {
		return nil, false
	}
	if m == nil || !m.options.Regex || !strings.Contains(replacement, "$") {
		if len(replacement) > limit-len(dst) {
			return nil, false
		}
		return append(dst, replacement...), true
	}
	indices := m.captures(text, match)
	for rest := groupTemplate(replacement); rest != ""; {
		n := 1
		if strings.HasPrefix(rest, "$$") {
			n = 2
		}
		if next := strings.IndexByte(rest[n:], '$'); next >= 0 {
			n += next
		} else {
			n = len(rest)
		}
		dst = m.re.ExpandString(dst, rest[:n], text, indices)
		if len(dst) > limit {
			return nil, false
		}
		rest = rest[n:]
	}
	return dst, true
}

func wholeWord(text string, start, end int) bool {
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || r == '_' }
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:start])
		if word(r) {
			return false
		}
	}
	if end < len(text) {
		r, _ := utf8.DecodeRuneInString(text[end:])
		if word(r) {
			return false
		}
	}
	return true
}
