package gitdiff

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A changed line that has a similar line on the other side marks the words that
// differ. Preparation finds both off Update (buildBlocks); paint only reads them.

// span is a byte range of one source line.
type span struct{ start, end int }

const (
	// mateLimit bounds the pairs of lines that one change compares.
	mateLimit = 4096
	// wordLimit bounds the words of a line. A longer line is generated text.
	wordLimit = 400
	// alike is the least share of equal words that makes two lines one
	// edited line, not two lines.
	alike = 0.5
	// grownFrom is the least visible text of a line that can grow into
	// another one. A shorter line, such as a bracket, is part of many.
	grownFrom = 8
)

// words splits a line into runs of letters and digits, runs of space, and
// single other characters.
func words(line string) []span {
	line = strings.TrimRight(line, "\r\n")
	kind := func(r rune) int {
		switch {
		case r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			return 1
		case unicode.IsSpace(r):
			return 2
		}
		return 0
	}
	var out []span
	last := 0
	for at, r := range line {
		k := kind(r)
		if k != 0 && k == last {
			out[len(out)-1].end = at + utf8.RuneLen(r)
		} else {
			out = append(out, span{at, at + max(1, utf8.RuneLen(r))})
		}
		last = k
	}
	if len(out) > 0 {
		out[len(out)-1].end = len(line)
	}
	return out
}

// wordLine is one line in words, and its visible words in order, to compare.
type wordLine struct {
	text   string
	words  []span
	sorted []string
	size   int // the bytes of the visible words
}

func newWordLine(text string) wordLine {
	l := wordLine{text: text, words: words(text)}
	if len(l.words) > wordLimit {
		return wordLine{text: text}
	}
	for _, w := range l.words {
		if word := text[w.start:w.end]; strings.TrimSpace(word) != "" {
			l.sorted = append(l.sorted, word)
			l.size += len(word)
		}
	}
	slices.Sort(l.sorted)
	return l
}

// likeness is the share of the visible text that two lines have in common. A
// line that only grew or shrank is alike too, however much was added.
func likeness(a, b *wordLine) float64 {
	if a.size == 0 || b.size == 0 {
		return 0
	}
	common := 0
	for i, j := 0, 0; i < len(a.sorted) && j < len(b.sorted); {
		switch strings.Compare(a.sorted[i], b.sorted[j]) {
		case 0:
			common += len(a.sorted[i])
			i++
			j++
		case -1:
			i++
		default:
			j++
		}
	}
	share := 2 * float64(common) / float64(a.size+b.size)
	if least := min(a.size, b.size); least >= grownFrom && common*10 >= least*9 {
		share = max(share, 0.8*float64(common)/float64(least))
	}
	return share
}

// mates pairs the removed lines of a change with the added lines that they
// became, in order: mates[i] is the added line of removed line i, or -1.
func mates(removed, added []wordLine) []int {
	out := make([]int, len(removed))
	for i := range out {
		out[i] = -1
	}
	n, m := len(removed), len(added)
	if n == 0 || m == 0 || n*m > mateLimit {
		return out
	}
	// best[i][j] is the most likeness that the lines from i and j can give.
	best := make([]float64, (n+1)*(m+1))
	like := make([]float64, n*m)
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			score := max(best[(i+1)*(m+1)+j], best[i*(m+1)+j+1])
			if l := likeness(&removed[i], &added[j]); l >= alike {
				like[i*m+j] = l
				score = max(score, l+best[(i+1)*(m+1)+j+1])
			}
			best[i*(m+1)+j] = score
		}
	}
	for i, j := 0, 0; i < n && j < m; {
		here := best[i*(m+1)+j]
		switch l := like[i*m+j]; {
		case l > 0 && here == l+best[(i+1)*(m+1)+j+1]:
			out[i] = j
			i++
			j++
		case here == best[(i+1)*(m+1)+j]:
			i++
		default:
			j++
		}
	}
	return out
}

// changedWords are the ranges of two mated lines that the other one lacks. Both
// are empty when nearly nothing would stay unmarked.
func changedWords(a, b *wordLine) (inA, inB []span) {
	x, y := a.words, b.words
	equal := func(i, j int) bool { return a.text[x[i].start:x[i].end] == b.text[y[j].start:y[j].end] }
	head := 0
	for head < len(x) && head < len(y) && equal(head, head) {
		head++
	}
	tail := 0
	for tail < len(x)-head && tail < len(y)-head && equal(len(x)-1-tail, len(y)-1-tail) {
		tail++
	}
	n, m := len(x)-head-tail, len(y)-head-tail
	length := make([]int, (n+1)*(m+1)) // of the longest common run of words from i and j
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if equal(head+i, head+j) {
				length[i*(m+1)+j] = 1 + length[(i+1)*(m+1)+j+1]
			} else {
				length[i*(m+1)+j] = max(length[(i+1)*(m+1)+j], length[i*(m+1)+j+1])
			}
		}
	}
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && equal(head+i, head+j):
			i++
			j++
		case j == m || i < n && length[(i+1)*(m+1)+j] >= length[i*(m+1)+j+1]:
			inA = append(inA, x[head+i])
			i++
		default:
			inB = append(inB, y[head+j])
			j++
		}
	}
	return joinSpans(a.text, inA), joinSpans(b.text, inB)
}

// joinSpans joins marked words that only space separates, so that a changed
// phrase reads as one, and trims the space at its ends. A mark that is only
// space stays when it is all that changed. A new indent shows without one.
func joinSpans(text string, spans []span) []span {
	var out []span
	for _, s := range spans {
		if last := len(out) - 1; last >= 0 && strings.TrimSpace(text[out[last].end:s.start]) == "" {
			out[last].end = s.end
			continue
		}
		out = append(out, s)
	}
	var blank, seen []span
	for _, s := range out {
		word := text[s.start:s.end]
		if strings.TrimSpace(word) == "" {
			if s.start > 0 {
				blank = append(blank, s)
			}
			continue
		}
		s.start += len(word) - len(strings.TrimLeftFunc(word, unicode.IsSpace))
		s.end -= len(word) - len(strings.TrimRightFunc(word, unicode.IsSpace))
		seen = append(seen, s)
	}
	if len(seen) == 0 {
		return blank
	}
	return seen
}
