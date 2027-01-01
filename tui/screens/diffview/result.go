package diffview

import (
	"sort"

	"crude/tui/ui"
)

// EnableResult adds a synchronized preview between the two input versions
// for conflict regions prepared with PrepareChangesContext.
func (s *Screen) EnableResult() {
	if s.result != nil {
		return
	}
	s.result = s.newPane("result", false, false)
	split := ui.NewSplitModel(ui.Horizontal)
	split.SetMinSizes(20, 41)
	split.SetDefaultSize(func(w int) int { return w / 3 })
	split.SetProportionalResize(true)
	s.resultDivider = ui.NewSplitDivider(ui.NewID(s.ID(), "result-divider"), split)
	s.resultDivider.SetTokens(s.tokens)
}

func (s *Screen) showResult() bool {
	return s.result != nil && s.resolve.enabled && s.presented == SideBySide && s.Bounds().W >= 84
}

// A Both choice can require more rows than either side. Index only those
// insertions. The immutable input rows and their search offsets never move.
type resultGap struct{ base, start, end int }

func (s *Screen) updateResult() {
	if s.result == nil {
		return
	}
	s.result.ClearCopySelection()
	s.gaps = s.gaps[:0]
	extra := 0
	for i, c := range s.resolve.choices {
		if c != ChoiceBoth {
			continue
		}
		h := s.prepared.changes[i]
		n := min(len(h.OldLines), len(h.NewLines))
		if n == 0 {
			continue
		}
		at := s.prepared.hunks[i] + max(len(h.OldLines), len(h.NewLines))
		s.gaps = append(s.gaps, resultGap{base: at, start: at + extra, end: at + extra + n})
		extra += n
	}
	s.syncScroll()
}

func (s *Screen) displayRow(base int) int {
	if len(s.gaps) == 0 || !s.showResult() {
		return base
	}
	n := sort.Search(len(s.gaps), func(i int) bool { return s.gaps[i].base > base })
	if n == 0 {
		return base
	}
	g := s.gaps[n-1]
	return base + g.end - g.base
}

// sourceRow maps an inserted line to its preceding change. Only Result
// paints source text there. The other panes keep their alignment space.
func (s *Screen) sourceRow(row int) (int, bool) {
	if len(s.gaps) == 0 || !s.showResult() {
		return row, false
	}
	n := sort.Search(len(s.gaps), func(i int) bool { return s.gaps[i].end > row })
	if n < len(s.gaps) && s.gaps[n].start <= row {
		return s.gaps[n].base - 1, true
	}
	if n == 0 {
		return row, false
	}
	g := s.gaps[n-1]
	return row - g.end + g.base, false
}
func (s *Screen) rowCount() int { return s.displayRow(len(s.rows())) }

func (p *pane) resultPane() bool { return p == p.owner.result }

// rowAt maps a result line back to one immutable input line. Selection,
// syntax, scrolling and bidi use that same source, not a second document.
func (p *pane) rowAt(index int) Row {
	s := p.owner
	source, extra := s.sourceRow(index)
	if !p.resultPane() {
		if extra {
			return Row{}
		}
		return s.rows()[source]
	}
	change := s.changeAt(index)
	if change < 0 {
		return s.rows()[source]
	}
	h := s.prepared.changes[change]
	offset := index - s.displayRow(s.prepared.hunks[change])
	switch s.resolve.choices[change] {
	case ChoiceLeft:
		if offset >= len(h.OldLines) {
			return Row{}
		}
	case ChoiceRight:
		if offset >= len(h.NewLines) {
			return Row{}
		}
		offset += len(h.OldLines)
	case ChoiceBoth:
	default:
		return Row{}
	}
	row := s.prepared.unified[s.prepared.unifiedHunks[change]+offset]
	row.Kind = ui.ColorDiffAddition
	return row
}
