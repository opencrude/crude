package pdfview

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// The text view is a projection of the current page, never a second file or
// a guessed OCR layer. A scan, failed extraction or missing text keeps the
// real page. Returning to the page image keeps its zoom and position.
type reading struct {
	area   *ui.TextArea
	page   *pageText
	choice readingMode
}

type readingMode uint8

const (
	automatic readingMode = iota
	pageImage
	pageWords
)

func (s *Screen) wantsText() bool {
	return s.reading.choice == pageWords || s.reading.choice == automatic && !s.native()
}

func (s *Screen) toggleText() ui.EventResult {
	s.hand = false
	if s.wantsText() {
		s.reading.choice = pageImage
	} else {
		s.reading.choice = pageWords
	}
	s.clearSelection()
	return s.moved()
}

func (s *Screen) syncText() {
	r := &s.reading
	var page *pageText
	if s.wantsText() && s.doc != nil && !s.viewport.Empty() {
		page = s.texts[s.layout.currentPage(s.scrollY)]
		if page != nil && (page.text == nil || len(page.text.Text) == 0) {
			page = nil
		}
	}
	if r.page != page {
		r.area.Clear()
		r.page = page
		if page != nil {
			r.area.SetValue(strings.ReplaceAll(string(page.text.Text), "\r\n", "\n"))
			s.styleNotes()
			r.area.SetCursorFlat(0)
			r.area.SetScrollOffset(0)
		}
		s.syncWide()
	}
	if page != nil {
		rect := s.viewport
		pad, w := ui.ContentInset(rect.W, s.tokens.PadLR())
		rect.X += pad
		rect.W = w
		if r.area.Bounds() != rect {
			r.area.Layout(s.layoutCtx, rect)
		}
		s.bar.SetScroll(r.area.Scroll())
	} else {
		s.bar.SetScroll(s.scroll)
	}
}

func (s *Screen) showTextMatch(m match) {
	s.goToPage(m.page, false)
	s.syncText()
	r := &s.reading
	if r.page == nil || r.page.page != m.page {
		s.pendingShow = s.current
	} else {
		text := r.page.text.Text
		pos := func(n int) int { return n - strings.Count(string(text[:min(n, len(text))]), "\r\n") }
		start, end := pos(m.start), pos(m.end)
		r.area.SetCursorFlat(start)
		r.area.EnsureCursorVisible()
		r.area.SetSelection(start, end)
	}
	s.request()
}

func (s *Screen) readScroll(delta int) ui.EventResult {
	a := s.reading.area
	before := a.ScrollOffset()
	a.SetScrollOffset(before + delta)
	if before == a.ScrollOffset() {
		step := 1
		if delta < 0 {
			step = -1
		}
		s.goToPage(s.reading.page.page+step, false)
		return s.moved()
	}
	return painted
}

func (s *Screen) readKey(ctx ui.EventContext, k tea.KeyPressMsg) ui.EventResult {
	a := s.reading.area
	switch k.String() {
	case "esc":
		if a.HasActiveSelection() {
			a.ClearSelection()
			return painted
		}
	case "j", "down":
		return s.readScroll(1)
	case "k", "up":
		return s.readScroll(-1)
	case "pgdown", "space", " ":
		return s.readScroll(max(1, s.viewport.H-1))
	case "pgup", "shift+space":
		return s.readScroll(-max(1, s.viewport.H-1))
	case "ctrl+a", "shift+left", "shift+right", "shift+up", "shift+down":
		return a.Handle(ctx, ui.KeyEvent(k))
	}
	return ui.EventResult{}
}
