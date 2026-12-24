package pdfview

import (
	"crude/tui/pdfdoc"
	"crude/tui/ui"
)

// AskAction gives the shell a part of the document that the user asks about.
// Its payload is an AskRequest.
const AskAction = "pdfview.ask"

const (
	askPartAction = "pdfview.ask-part"
	maxAsked      = 8
)

// askArea is what the pointer places while the user marks a part.
const askArea noteKind = "Part to ask about"

// AskTask is what the user wants with a part of a page.
type AskTask uint8

const (
	// AskChat attaches the part. The user writes the question.
	AskChat AskTask = iota
	// AskExplain asks for an explanation at once.
	AskExplain
	// AskSolve asks for a worked solution on the page at once.
	AskSolve
)

// AskRequest is a part of a page. Text is the selected text; it is empty for
// a marked area, which only a picture shows.
type AskRequest struct {
	Target *Screen
	Task   AskTask
	Page   int // from one
	Area   Area
	Text   string
	Marked bool // the user marked Area; without it, Area is what the view shows
}

// asking is a part that the user is marking: from its first cell to the
// pointer, in points, so that a scroll or a zoom does not move it.
type asking struct {
	task      AskTask
	started   bool
	marking   bool
	page      int
	first, to pdfdoc.Box
}

// Ask asks about the selected text, or lets the user mark a part of the page.
func (s *Screen) Ask(task AskTask) ui.EventResult { return s.ask(task) }

func (s *Screen) ask(task AskTask) ui.EventResult {
	if s.doc == nil || len(s.layout.pages) == 0 || s.editing != nil {
		return painted
	}
	if s.placing == askArea {
		s.stopPlacing() // the command again ends it
		s.notice = ""
		s.refreshStatus()
		return noteLayoutResult()
	}
	if text := s.selectedText(); text != "" {
		page, area := s.layout.currentPage(s.scrollY)+1, Area{}
		if notes := s.selectedNotes(); len(notes) > 0 {
			page, area = notes[0].Page+1, boxArea(unionBoxes(notes[0].Boxes))
		}
		return s.send(AskRequest{Target: s, Task: task, Page: page, Area: area, Text: text})
	}
	s.stopPlacing()
	s.jumping, s.outlineOpen, s.hand = false, false, false
	s.placing = askArea
	s.asking.task = task
	s.reading.choice = pageImage
	s.notice = "Drag over a part, or press Enter for all. Esc cancels."
	s.request()
	s.refreshStatus()
	return noteLayoutResult()
}

func (s *Screen) send(req AskRequest) ui.EventResult {
	s.stopPlacing()
	if at := (PageArea{req.Page, req.Area}); req.Area != (Area{}) {
		s.asked = append(s.asked, at)
		if len(s.asked) > maxAsked {
			s.asked = append([]PageArea(nil), s.asked[len(s.asked)-maxAsked:]...)
		}
	}
	s.request()
	s.refreshStatus()
	res := noteLayoutResult()
	res.Action = &ui.Action{ID: AskAction, Payload: req}
	return res
}

// askShown asks about what the view shows of the current page.
func (s *Screen) askShown() ui.EventResult {
	page := s.layout.currentPage(s.scrollY)
	for _, v := range s.State().Visible {
		if v.Page == page+1 {
			return s.send(AskRequest{Target: s, Task: s.asking.task, Page: v.Page, Area: v.Area})
		}
	}
	return painted
}

// cellBox is the part of a page under a cell of the view, in points.
func (s *Screen) cellBox(page, x, y int) pdfdoc.Box {
	l := s.layout
	px, py := s.viewPoint(x, y)
	left, top := l.toDoc(page, 0, 0)
	w, h := float64(l.cellW)/2, float64(l.cellH)/2
	return s.clip(page, pdfdoc.Box{X0: (px - w - left) / l.scale, Y0: (py - h - top) / l.scale,
		X1: (px + w - left) / l.scale, Y1: (py + h - top) / l.scale})
}

// askCorner takes a press: the first corner, or the opposite one when a
// click without a drag set the first. A finger can mark a part this way.
func (s *Screen) askCorner(x, y int) ui.EventResult {
	a := &s.asking
	px, py := s.viewPoint(x, y)
	page, _, _, inside := s.layout.toPage(px, py)
	if s.holdingPages() || !inside && !a.started || s.info.Pages[page].W == 0 {
		s.notice = "Choose a part of the page."
		return painted
	}
	if a.started && page == a.page {
		a.marking = true
		s.askTo(x, y)
		return s.askEnd()
	}
	box := s.cellBox(page, x, y)
	a.started, a.marking, a.page, a.first, a.to = true, true, page, box, box
	s.askPaint()
	return s.moved()
}

func (s *Screen) askTo(x, y int) {
	a := &s.asking
	if box := s.cellBox(a.page, x, y); !box.Empty() {
		a.to = a.first.Union(box)
		s.askPaint()
	}
}

func (s *Screen) askPaint() {
	s.marksVersion++
	s.refreshMarks()
}

// askEnd ends a press. A click without a drag keeps the first corner.
func (s *Screen) askEnd() ui.EventResult {
	a := &s.asking
	a.marking = false
	if a.to == a.first {
		s.notice = "Click the opposite corner. Esc cancels."
		s.refreshStatus()
		return painted
	}
	return s.send(AskRequest{Target: s, Task: a.task, Page: a.page + 1, Area: boxArea(a.to), Marked: true})
}

// askNote asks about an annotation, such as an answer on the page.
func (s *Screen) askNote(n *annotation) {
	s.queued = s.send(AskRequest{Target: s, Page: n.Page + 1, Area: n.area(), Marked: true}).Action
}

// askFrom starts a question from the menu, which has no event to answer.
func (s *Screen) askFrom(task AskTask) { s.queued = s.ask(task).Action }

// TakeAction returns what a menu command asks of the shell, once: a question,
// or the Find window.
func (s *Screen) TakeAction() *ui.Action {
	action := s.queued
	s.queued = nil
	return action
}

// stopPlacing ends whatever the pointer was about to place or mark.
func (s *Screen) stopPlacing() {
	s.placing, s.moving = "", nil
	started := s.asking.started
	s.asking = asking{}
	if started {
		s.askPaint()
	}
}
