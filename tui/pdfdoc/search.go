package pdfdoc

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxPageMatches bounds the matches that Find returns for one page.
const MaxPageMatches = 10_000

// Query is what a search looks for.
type Query struct {
	Text          string
	CaseSensitive bool
	WholeWord     bool
	Regex         bool
}

// Span is a run of a page's text: runes Start up to End.
type Span struct{ Start, End int }

// Matcher finds a query in page text. It reads text the way a person reads
// the page: a line break counts as a space, a word hyphenated at the end of
// a line counts as one word, ligatures count as their letters, and without
// CaseSensitive, case and the kind of quote mark or dash do not matter.
type Matcher struct {
	query  Query
	needle []rune
	re     *regexp.Regexp
}

// ErrEmptyQuery is returned by Compile for a query without text.
var ErrEmptyQuery = errors.New("type something to find")

// Compile prepares a query.
func Compile(q Query) (*Matcher, error) {
	if strings.TrimSpace(q.Text) == "" {
		return nil, ErrEmptyQuery
	}
	m := &Matcher{query: q}
	if q.Regex {
		expr := q.Text
		if !q.CaseSensitive {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, errors.New("the pattern is not valid")
		}
		m.re = re
		return m, nil
	}
	m.needle, _ = normalize([]rune(q.Text), !q.CaseSensitive)
	// Spaces at the ends would never match a word boundary.
	for len(m.needle) > 0 && m.needle[0] == ' ' {
		m.needle = m.needle[1:]
	}
	for len(m.needle) > 0 && m.needle[len(m.needle)-1] == ' ' {
		m.needle = m.needle[:len(m.needle)-1]
	}
	if len(m.needle) == 0 {
		return nil, ErrEmptyQuery
	}
	return m, nil
}

// Find returns the matches in text, in order, at most MaxPageMatches.
func (m *Matcher) Find(text []rune) []Span {
	if m == nil || len(text) == 0 {
		return nil
	}
	norm, pos := normalize(text, !m.query.CaseSensitive && !m.query.Regex)
	var out []Span
	// add records a match and reports whether it was a match and whether to
	// look for more.
	add := func(ns, ne int) (bool, bool) {
		if ne <= ns {
			return false, true
		}
		if m.query.WholeWord && (ns > 0 && isWordRune(norm[ns-1]) && isWordRune(norm[ns]) ||
			ne < len(norm) && isWordRune(norm[ne]) && isWordRune(norm[ne-1])) {
			return false, true
		}
		out = append(out, Span{Start: pos[ns], End: pos[ne-1] + 1})
		return true, len(out) < MaxPageMatches
	}
	if m.re != nil {
		s := string(norm)
		byteRune := make([]int, len(s)+1)
		fillRuneOffsets(s, byteRune)
		for _, loc := range m.re.FindAllStringIndex(s, MaxPageMatches) {
			if _, more := add(byteRune[loc[0]], byteRune[loc[1]]); !more {
				break
			}
		}
		return out
	}
	n := len(m.needle)
	for i := 0; i+n <= len(norm); i++ {
		if norm[i] != m.needle[0] || !equalRunes(norm[i:i+n], m.needle) {
			continue
		}
		matched, more := add(i, i+n)
		if !more {
			break
		}
		if matched {
			i += n - 1
		}
	}
	return out
}

// fillRuneOffsets gives the bytes inside a multi-byte rune the index of
// that rune.
func fillRuneOffsets(s string, byteRune []int) {
	r := 0
	for i := 0; i < len(s); {
		_, size := utf8.DecodeRuneInString(s[i:])
		for k := range size {
			byteRune[i+k] = r
		}
		i += size
		r++
	}
	byteRune[len(s)] = r
}

func equalRunes(a, b []rune) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r)
}

// normalize returns the text as Find reads it and, for each rune of the
// result, the index of the text rune that it came from.
func normalize(text []rune, fold bool) ([]rune, []int) {
	out := make([]rune, 0, len(text))
	pos := make([]int, 0, len(text))
	space := false
	for i := 0; i < len(text); i++ {
		r := text[i]
		if r == '­' {
			continue
		}
		// A hyphen that ends a line joins the word that the line break
		// split.
		if (r == '-' || r == '‐') && i+1 < len(text) && (text[i+1] == '\r' || text[i+1] == '\n') {
			j := i + 1
			for j < len(text) && (text[j] == '\r' || text[j] == '\n') {
				j++
			}
			if j < len(text) && unicode.IsLetter(text[j]) && len(out) > 0 && unicode.IsLetter(out[len(out)-1]) {
				i = j - 1
				continue
			}
		}
		if unicode.IsSpace(r) || r == 0xfffe {
			if !space && len(out) > 0 {
				out = append(out, ' ')
				pos = append(pos, i)
			}
			space = true
			continue
		}
		space = false
		if expanded, ok := ligatures[r]; ok {
			for _, e := range expanded {
				out = append(out, e)
				pos = append(pos, i)
			}
			continue
		}
		if fold {
			r = foldRune(r)
		}
		out = append(out, r)
		pos = append(pos, i)
	}
	return out, pos
}

var ligatures = map[rune]string{
	'ﬀ': "ff", 'ﬁ': "fi", 'ﬂ': "fl", 'ﬃ': "ffi", 'ﬄ': "ffl", 'ﬅ': "st", 'ﬆ': "st",
}

// foldRune folds case and the forms of quote marks and dashes.
func foldRune(r rune) rune {
	switch r {
	case '‘', '’', '‚', '‛', '′':
		return '\''
	case '“', '”', '„', '‟', '″':
		return '"'
	case '‐', '‑', '‒', '–', '—', '−':
		return '-'
	}
	return unicode.ToLower(unicode.ToUpper(r))
}
