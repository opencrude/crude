package pdfview

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"time"

	"crude/tui/pdfdoc"
)

// maxMatches bounds the matches a search keeps for the whole document.
const maxMatches = 100_000

// match is one place the query was found.
type match struct {
	page       int
	start, end int // runes of the page's text
}

// searchBatch is the progress of a search: the matches of the pages read
// since the last batch.
type searchBatch struct {
	hasText bool
	gen     uint64
	matches []match
	pages   int  // pages read so far
	done    bool // every page was read
	err     error
	capped  bool
}

// search reads every page's text on a goroutine, starting at the page the
// reader is on, and sends the matches in batches.
type search struct {
	gen    uint64
	cancel context.CancelFunc
}

func (s *Screen) startSearch() {
	if s.search.cancel != nil {
		s.search.cancel()
		s.search.cancel = nil
	}
	s.search.gen++
	s.searchHasText = false
	s.pendingShow = -1
	s.matches, s.matchPages, s.current = nil, nil, -1
	s.searchDone, s.searchRead, s.searchErr, s.searchCapped = false, 0, nil, false
	s.marksVersion++
	if s.doc == nil || s.query.Text == "" || !s.findOpen {
		s.searchDone = true
		return
	}
	query := s.query
	ctx, cancel := context.WithCancel(context.Background())
	s.search.cancel = cancel
	doc, gen, owner, post := s.doc, s.search.gen, s, s.post
	first := s.layout.currentPage(s.scrollY)
	pages := len(doc.Info().Pages)
	s.searchFrom = first
	go func() {
		defer cancel()
		batch := &searchBatch{gen: gen}
		m, err := pdfdoc.Compile(query)
		if err != nil {
			batch.done, batch.err = true, err
			post(Msg{owner: owner, doc: doc, found: batch})
			return
		}
		last := time.Now()
		total := 0
		send := func() {
			post(Msg{owner: owner, doc: doc, found: batch})
			batch = &searchBatch{gen: gen, pages: batch.pages}
			last = time.Now()
		}
		for i := range pages {
			if ctx.Err() != nil {
				return
			}
			page := (first + i) % pages
			text, err := doc.Plain(ctx, page)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				batch.err = err
			}
			batch.hasText = batch.hasText || len(text) > 0
			runes := []rune(text)
			for _, sp := range m.Find(runes) {
				if total >= maxMatches {
					batch.capped = true
					break
				}
				batch.matches = append(batch.matches, match{page: page, start: sp.Start, end: sp.End})
				total++
			}
			batch.pages = i + 1
			if batch.capped {
				break
			}
			// The first matches show at once; then a few batches a second.
			if len(batch.matches) > 0 && (total == len(batch.matches) || time.Since(last) > 120*time.Millisecond) ||
				time.Since(last) > 250*time.Millisecond {
				send()
			}
		}
		batch.done = true
		send()
	}()
}

// applySearch adds a batch of matches. It reports whether the view must
// paint again.
func (s *Screen) applySearch(b *searchBatch) bool {
	if b.gen != s.search.gen {
		return false
	}
	s.searchHasText = s.searchHasText || b.hasText
	s.searchRead, s.searchDone = b.pages, b.done
	s.searchCapped = s.searchCapped || b.capped
	if b.err != nil && s.searchErr == nil {
		s.searchErr = b.err
	}
	if len(b.matches) > 0 {
		s.matches = append(s.matches, b.matches...)
		sort.SliceStable(s.matches, func(i, j int) bool {
			a, c := s.matches[i], s.matches[j]
			if a.page != c.page {
				return a.page < c.page
			}
			return a.start < c.start
		})
		s.indexMatches()
		if s.current < 0 {
			// The first match at or after where the reader started.
			s.current = 0
			for i, m := range s.matches {
				if m.page >= s.searchFrom {
					s.current = i
					break
				}
			}
			s.revealMatch(s.current)
		} else {
			s.current = s.findMatch(s.currentMatch)
		}
		if s.current >= 0 {
			s.currentMatch = s.matches[s.current]
		}
		s.marksVersion++
		s.refreshMarks()
		s.request()
	}
	s.refreshStatus()
	return true
}

// indexMatches records where each page's matches start in s.matches.
func (s *Screen) indexMatches() {
	s.matchPages = make(map[int][2]int)
	for i, m := range s.matches {
		r, ok := s.matchPages[m.page]
		if !ok {
			r = [2]int{i, i}
		}
		r[1] = i + 1
		s.matchPages[m.page] = r
	}
}

func (s *Screen) findMatch(m match) int {
	i := sort.Search(len(s.matches), func(i int) bool {
		c := s.matches[i]
		return c.page > m.page || c.page == m.page && c.start >= m.start
	})
	if i < len(s.matches) {
		return i
	}
	return len(s.matches) - 1
}

// stepMatch moves to the next or previous match and shows it.
func (s *Screen) stepMatch(forward bool) {
	n := len(s.matches)
	if n == 0 {
		return
	}
	switch {
	case s.current < 0:
		s.current = 0
	case forward:
		s.current = (s.current + 1) % n
	default:
		s.current = (s.current + n - 1) % n
	}
	s.currentMatch = s.matches[s.current]
	s.marksVersion++
	s.refreshMarks()
	s.revealMatch(s.current)
	s.refreshStatus()
}

// matchBoxes returns the boxes of a match on its page in points, merged
// line by line, or nil when the page's text is not read yet.
func (s *Screen) matchBoxes(m match) []pdfdoc.Box {
	pt := s.texts[m.page]
	if pt == nil || pt.text == nil {
		return nil
	}
	return runBoxes(pt.text, m.start, m.end)
}

// runBoxes joins adjacent ink in either direction. A bidi run may jump
// across a word and return to it later. Join those fragments in visual
// order without reordering the logical text or filling a column gutter.
func runBoxes(t *pdfdoc.PageText, start, end int) []pdfdoc.Box {
	var out []pdfdoc.Box
	line := 0
	flush := func() {
		if len(out)-line > 1 {
			parts := out[line:]
			slices.SortFunc(parts, func(a, b pdfdoc.Box) int { return cmp.Compare(a.X0, b.X0) })
			out = out[:line+1]
			for _, b := range parts[1:] {
				last := &out[len(out)-1]
				if adjacent(*last, b) {
					*last = last.Union(b)
				} else {
					out = append(out, b)
				}
			}
		}
		line = len(out)
	}
	end = min(end, len(t.Boxes))
	for i := max(0, start); i < end; i++ {
		b := t.Boxes[i]
		if b.Empty() {
			if i < len(t.Text) && (t.Text[i] == '\n' || t.Text[i] == '\r') {
				flush()
			}
			continue
		}
		if n := len(out); n > line {
			last := out[n-1]
			overlap := min(last.Y1, b.Y1) - max(last.Y0, b.Y0)
			if overlap < .4*min(last.Y1-last.Y0, b.Y1-b.Y0) {
				flush()
			} else if adjacent(last, b) {
				out[n-1] = last.Union(b)
				continue
			}
		}
		out = append(out, b)
	}
	flush()
	return out
}

func adjacent(a, b pdfdoc.Box) bool {
	gap := max(a.X0-b.X1, b.X0-a.X1)
	return gap <= .7*max(a.Y1-a.Y0, b.Y1-b.Y0)
}
