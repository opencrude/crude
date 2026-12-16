package textsearch

import (
	"slices"
	"strings"
	"unicode"

	"github.com/charlievieth/strcase"
)

// ListQuery is a case-insensitive query for small, interactive collections.
// It shares discovery's fzf matcher for meaningful subsequences, and accepts
// one ordinary spelling edit (including adjacent transposition) on longer
// identity words. Long descriptive text can match literal words, but cannot
// produce fuzzy hits from unrelated words.
type ListQuery struct {
	filter Filter
	terms  [][]rune
	text   []string
}

// CompileListQuery splits whitespace and punctuation and folds case. Every
// term must match, in any order, across the supplied fields.
func CompileListQuery(query string) ListQuery {
	f := CompileFilter(strings.TrimSpace(query))
	if f.Regex() {
		return ListQuery{filter: f}
	}
	words := strings.Fields(listQueryText(query))
	q := ListQuery{filter: f, text: words, terms: make([][]rune, len(words))}
	for i, word := range words {
		q.terms[i] = []rune(word)
	}
	return q
}

// Empty reports whether a query contains no letters or numbers.
func (q ListQuery) Empty() bool { return !q.filter.Regex() && len(q.terms) == 0 }

// Match checks labels, names and paths without requiring their painted widths.
func (q ListQuery) Match(fields ...string) bool { return q.MatchWithProse("", fields...) }

// MatchWithProse also checks a description, without taking near-matches from
// prose as spelling corrections. The input fields remain unmodified.
func (q ListQuery) MatchWithProse(prose string, fields ...string) bool {
	if q.filter.Regex() {
		return q.filter.Match(fields...) || prose != "" && q.filter.Match(prose)
	}
	if q.Empty() {
		return true
	}
	var local [4]string
	normalized := local[:0]
	for _, field := range fields {
		if field != "" {
			normalized = append(normalized, listQueryText(field))
		}
	}
	for i, word := range q.text {
		if !matchListTerm(word, q.terms[i], prose, normalized) {
			return false
		}
	}
	return true
}

// CasePenalty breaks ties in lists with their own ordering, such as recents.
func (q ListQuery) CasePenalty(fields ...string) int { return q.filter.CasePenalty(fields...) }

// Rank orders matches by exact name, prefix, word prefix, substring, then
// subsequence or spelling. Prefer the typed case within each class.
func (q ListQuery) Rank(fields ...string) int {
	if q.filter.Regex() {
		return q.CasePenalty(fields...)
	}
	query := strings.Join(q.text, " ")
	best := 9
	for _, field := range fields {
		text := strings.Join(strings.Fields(listQueryText(field)), " ")
		class := 4
		switch {
		case text == query:
			class = 0
		case strings.HasPrefix(text, query):
			class = 1
		case strings.Contains(" "+text, " "+query):
			class = 2
		case strings.Contains(text, query):
			class = 3
		}
		best = min(best, class*2+q.CasePenalty(field))
	}
	return best
}

func matchListTerm(word string, pattern []rune, prose string, fields []string) bool {
	if strcase.Contains(prose, word) {
		return true
	}
	for _, field := range fields {
		if strings.Contains(field, word) || strings.Contains(strings.ReplaceAll(field, " ", ""), word) {
			return true
		}
	}
	fuzzyInit.Do(initFuzzy)
	scratch := fuzzySlabs.Get().(*fuzzyScratch)
	defer fuzzySlabs.Put(scratch)
	for _, field := range fields {
		if _, _, ok := fuzzyTerm(field, pattern, false, scratch); ok {
			return true
		}
		for token := range strings.FieldsSeq(field) {
			if len(pattern) >= 4 && oneListEdit(pattern, []rune(token)) {
				return true
			}
			// Short names can still match a transposition, without broad
			// substitution matches on every similar three-letter word.
			if len(pattern) == 3 && swappedListLetters(pattern, []rune(token)) {
				return true
			}
		}
	}
	return false
}

func listQueryText(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) {
			return unicode.ToLower(r)
		}
		return ' '
	}, value)
}

// oneListEdit checks the distance-one cases without allocating a matrix.
func oneListEdit(a, b []rune) bool {
	if len(a) < len(b) {
		a, b = b, a
	}
	if len(a) > len(b)+1 {
		return false
	}
	for len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	if len(a) != len(b) {
		return slices.Equal(a[1:], b)
	}
	if len(a) == 0 || slices.Equal(a[1:], b[1:]) {
		return true
	}
	return swappedListLetters(a, b)
}

func swappedListLetters(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for len(a) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	return len(a) >= 2 && a[0] == b[1] && a[1] == b[0] && slices.Equal(a[2:], b[2:])
}
