package textsearch

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// PathQuery applies one discovery query to slash-separated relative paths.
type PathQuery struct {
	fuzzy           *FuzzyMatcher
	exact           *Matcher
	preference      Filter
	usePath         bool
	includeContents bool
}

// CompilePathFilter uses automatic regex detection for trees and pickers.
func CompilePathFilter(query string) PathQuery {
	f := CompileFilter(query)
	var matcher *Matcher
	if f.Regex() {
		matcher = &Matcher{re: f.re, options: Options{Regex: true}}
	} else {
		f.text = strings.ReplaceAll(strings.TrimSpace(query), `\`, "/")
	}
	q := NewPathQuery(query, matcher)
	q.preference = f
	return q
}

// NewPathQuery respects the explicit case, whole-word and regex choices of
// a project search. Without a matcher, use case-insensitive fuzzy discovery.
func NewPathQuery(query string, matcher *Matcher) PathQuery {
	var opts Options
	if matcher != nil {
		opts = matcher.options
	}
	if !opts.Regex {
		query = strings.ReplaceAll(query, `\`, "/")
	}
	q := PathQuery{usePath: strings.Contains(query, "/"), includeContents: opts.Regex || strings.HasSuffix(query, "/")}
	if opts.Regex || opts.WholeWord {
		q.exact = matcher
	} else {
		q.fuzzy = CompileFuzzy(query, opts.CaseSensitive)
	}
	return q
}

// MatchPath returns rune positions in the relative path. A name match must
// come from the leaf, not a parent that happens to contain the query.
func (q PathQuery) MatchPath(relative string) ([]int, int, bool) {
	leaf := strings.LastIndexByte(relative, '/') + 1
	start := leaf
	if q.usePath {
		start = 0
	}
	positions, score, ok := q.positions(relative[start:])
	if !ok && start != 0 && q.fuzzy != nil && len(q.fuzzy.patterns) > 1 {
		// A phrase may qualify a name with a folder, e.g. "src main".
		start = 0
		positions, score, ok = q.positions(relative)
	}
	if !ok {
		return nil, 0, false
	}
	// "src/lib" means the entry, not every file below it. A trailing
	// separator or an explicit path expression can request the contents.
	if start < leaf && !q.includeContents && (len(positions) == 0 || positions[len(positions)-1] < utf8.RuneCountInString(relative[:leaf])) {
		return nil, 0, false
	}
	if !q.preference.Empty() {
		score = score*2 - q.casePenalty(relative[start:], positions)
	}
	offset := utf8.RuneCountInString(relative[:start])
	for i := range positions {
		positions[i] += offset
	}
	return positions, score, true
}

func (q PathQuery) casePenalty(target string, positions []int) int {
	if q.fuzzy == nil || len(q.fuzzy.patterns) != 1 {
		return q.preference.CasePenalty(target)
	}
	// Compare the actual alignment, including gaps in abbreviations. Positions
	// are rune offsets, not bytes, and are still relative to this target.
	term := q.preference.text
	i := 0
	for _, r := range target {
		if i == positions[0] {
			want, size := utf8.DecodeRuneInString(term)
			if r != want {
				return 1
			}
			term, positions = term[size:], positions[1:]
			if len(positions) == 0 {
				break
			}
		}
		i++
	}
	return 0
}

func (q PathQuery) positions(target string) ([]int, int, bool) {
	if q.fuzzy != nil {
		pos, score, ok := q.fuzzy.Match(target)
		// fzf gives a whole name and an equally good prefix identical scores.
		if ok && len(pos) == utf8.RuneCountInString(target) {
			score++
		}
		return pos, score, ok && len(pos) != 0
	}
	hits := q.exact.FindAll(target, 1)
	if len(hits) == 0 {
		return nil, 0, false
	}
	hit := hits[0]
	first := utf8.RuneCountInString(target[:hit.Start])
	pos := make([]int, utf8.RuneCountInString(target[hit.Start:hit.End]))
	for i := range pos {
		pos[i] = first + i
	}
	return pos, len(pos) - first, true
}

// PathDepth counts parent components of a slash-separated, root-relative hit.
// A catalog entry's recorded depth may be relative to a different root.
func PathDepth(relative string) int {
	return strings.Count(relative, "/")
}

// FolderDepth returns the number of levels below the root for a relative folder.
func FolderDepth(folder string) int {
	if folder == "" || folder == "." {
		return 0
	}
	return 1 + PathDepth(folder)
}

// SortTree orders search hits by distance from the search root. Relevance
// breaks ties only within a level. With no tie-breaker, retain source order.
func SortTree[T any](hits []T, depth func(i int) int, less func(i, j int) bool) {
	if len(hits) < 2 {
		return
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := depth(i), depth(j)
		if a != b {
			return a < b
		}
		return less != nil && less(i, j)
	})
}
