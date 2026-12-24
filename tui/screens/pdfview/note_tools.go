package pdfview

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"crude/tui/rendering"
	"crude/tui/ui"
)

// NotesAction opens the native menu for the exact document on screen.
const NotesAction = "pdfview.annotations"
const (
	bookmarkAction = "pdfview.bookmark"
	markAction     = "pdfview.highlight"
	commentAction  = "pdfview.comment"
	boxAction      = "pdfview.box"
)

func (s *Screen) pageBookmark() *annotation {
	if s.notes != nil {
		for _, n := range s.notes.pages[s.layout.currentPage(s.scrollY)] {
			if n.Kind == bookmark {
				return n
			}
		}
	}
	return nil
}

func (s *Screen) annotationAction(action string) ui.EventResult {
	b := s.notes
	if b == nil || len(s.layout.pages) == 0 || s.editing != nil {
		return painted
	}
	if action == NotesAction {
		return s.noteMenu(nil)
	}
	if !b.ready {
		s.notice = "Wait for annotations to load."
		return painted
	}
	s.stopPlacing()
	s.outlineOpen = false
	s.jumping = false
	s.finding = false
	s.hand = false
	switch action {
	case bookmarkAction:
		if old := s.pageBookmark(); old != nil {
			b.change(old)
			s.notice = "Bookmark removed"
		} else {
			p := s.layout.currentPage(s.scrollY)
			y := max(0, (s.scrollY-float64(s.layout.pages[p].y))/s.layout.scale)
			b.change(nil, &annotation{Kind: bookmark, Page: p, Y: y})
			s.notice = "Page bookmarked"
		}
	case markAction:
		notes := s.selectedNotes()
		if len(notes) == 0 {
			s.notice = "Select text to highlight."
			return painted
		}
		s.ClearCopySelection()
		if s.ink.on {
			for _, n := range notes {
				n.Color = uint8(s.ink.color) + 1
			}
		}
		b.change(nil, notes...)
		s.notice = "Text highlighted"
	case commentAction, boxAction:
		kind := comment
		if action == boxAction {
			kind = textBox
		}
		if kind == comment && s.HasActiveSelection() {
			if ns := s.selectedNotes(); len(ns) > 0 {
				n := ns[0]
				n.Kind = comment
				s.editNote(n, nil)
				s.selectedPages = ns[1:]
				return noteLayoutResult()
			}
		}
		s.placeNote(kind, nil)
	case "ctrl+z", "ctrl+shift+z":
		b.history(action != "ctrl+z")
	}
	if b.store == nil && s.placing == "" {
		s.notice += " · This tab only"
	}
	s.refreshStatus()
	return noteLayoutResult()
}

func (s *Screen) menuAction(action string) {
	if action == inkAction {
		s.toggleInk()
		return
	}
	s.annotationAction(action)
}

func noteLayoutResult() ui.EventResult {
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
}

func (s *Screen) placeNote(kind noteKind, old *annotation) {
	s.clearSelection()
	s.hand = false
	s.stopPlacing()
	s.placing = kind
	s.moving = old
	s.reading.choice = pageImage
	s.notice = "Click the page or press Enter to place the " + strings.ToLower(string(kind)) + ". Esc cancels."
	s.request()
	s.refreshStatus()
}

func (s *Screen) dropNote(x, y int) ui.EventResult {
	if s.holdingPages() {
		return painted
	}
	px, py := s.viewPoint(x, y)
	p, left, top, inside := s.layout.toPage(px, py)
	if !inside || s.info.Pages[p].W == 0 {
		s.notice = "Choose a point on the page."
		return painted
	}
	n := &annotation{Kind: s.placing, Page: p, X: left, Y: top}
	old := s.moving
	s.placing = ""
	s.moving = nil
	if old != nil {
		moved := *old
		moved.Page, moved.X, moved.Y = n.Page, n.X, n.Y
		moved.moveInk(n.X-old.X, n.Y-old.Y)
		if s.notes.change(old, &moved) {
			s.notice = "Annotation moved"
		} else {
			s.notice = "This note changed. Open Annotations again."
		}
	} else {
		s.editNote(n, nil)
	}
	return noteLayoutResult()
}

func (s *Screen) editNote(n, old *annotation) {
	s.selectedPages = nil
	s.editing = n
	s.originalNote = old
	s.stopPlacing()
	s.finding = false
	s.outlineOpen = false
	s.jumping = false
	s.noteField.SetPlaceholder(string(n.Kind))
	s.noteField.SetValue(n.Text)
	s.noteField.Edit().SelectAll()
	s.layoutControls()
}

func (s *Screen) endNote(commit bool) ui.EventResult {
	n := s.editing
	if commit && n != nil {
		value := strings.TrimSpace(s.noteField.Value())
		if len(value) > 8192 || (value == "" && (n.Kind == comment || n.Kind == textBox)) {
			s.noteField.SetPlaceholder("Enter text")
			s.noteField.Edit().SelectAll()
			return painted
		}
		next := *n
		next.Text = value
		if s.originalNote == nil || next.Text != n.Text {
			if !s.notes.change(s.originalNote, append([]*annotation{&next}, s.selectedPages...)...) {
				s.notice = "This note changed. Open Annotations again."
			} else {
				s.notice = string(n.Kind) + " updated"
				if s.notes.store == nil {
					s.notice += " · This tab only"
				}
			}
		}
		s.ClearCopySelection()
	}
	s.selectedPages = nil
	s.editing, s.originalNote = nil, nil
	s.noteField.SetValue("")
	s.refreshStatus()
	return noteLayoutResult()
}

func (s *Screen) revealNote(n *annotation) {
	s.clearSelection()
	s.outlineOpen = false
	s.finding = false
	s.jumping = false
	s.stopPlacing()
	if n.Kind != bookmark {
		s.reading.choice = pageImage
	}
	x, y := s.layout.toDoc(n.Page, n.X, n.Y)
	if n.Kind == bookmark {
		s.goToPlace(n.Page, n.Y, false)
	} else if vx, vy := s.view(); x < float64(vx) || x >= float64(vx+s.layout.viewW) ||
		y < float64(vy) || y >= float64(vy+s.layout.viewH) {
		s.scrollTo(x-float64(s.layout.viewW)/3, y-float64(s.layout.viewH)/3, false)
	}
	s.notice = rendering.SanitizeForTerminal(cmp.Or(n.Text, string(n.Kind)))
	s.request()
	s.refreshStatus()
}

// NotesMenu carries a captured document version. The shell checks the pane
// again at activation, including for submenu items and reloaded files.
type NotesMenu struct {
	Target  *Screen
	Menu    *ui.ContextMenuState
	book    *notebook
	version uint64
}

// Current rejects a stale click after a change in another pane.
func (n NotesMenu) Current() bool {
	return n.Target != nil && !n.Target.closed && n.Target.notes == n.book && n.book != nil && n.book.version == n.version
}

func (s *Screen) noteMenu(only *annotation) ui.EventResult {
	b := s.notes
	if b == nil {
		return painted
	}
	menu := &ui.ContextMenuState{Title: "Annotations"}
	if b.store == nil {
		menu.Title += " · This tab only"
	} else {
		menu.Title += " · Private"
	}
	if only == nil {
		var actions []ui.ContextMenuItem
		if b.failed {
			actions = append(actions, ui.ContextMenuItem{Label: "Retry", Action: func() {
				if b.ready {
					b.save()
				} else {
					b.failed = false
					b.load(len(s.info.Pages))
				}
			}})
		}
		label := "Bookmark page"
		if s.pageBookmark() != nil {
			label = "Remove bookmark"
		}
		for _, spec := range []struct {
			label, key, action string
			disabled           bool
		}{
			{label, "B", bookmarkAction, false}, {"Highlight selection", "M", markAction, !s.HasActiveSelection()},
			{"Draw", "D", inkAction, false}, {"Add comment", "C", commentAction, false}, {"Add text box", "X", boxAction, false},
			{"Undo annotation", "Ctrl+Z", "ctrl+z", len(b.undo) == 0}, {"Redo annotation", "Ctrl+Shift+Z", "ctrl+shift+z", len(b.redo) == 0},
		} {
			actions = append(actions, ui.ContextMenuItem{Label: spec.label, Detail: spec.key, Disabled: !b.ready || spec.disabled, Action: func() { s.menuAction(spec.action) }})
		}
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{
			{Label: "Ask Crude", Detail: ui.FormatShortcut(ui.AskCrudeKey), Action: func() { s.askFrom(AskChat) }},
			{Label: "Explain", Action: func() { s.askFrom(AskExplain) }},
			{Label: "Solve on the page", Action: func() { s.askFrom(AskSolve) }},
		}}, ui.ContextMenuSection{Items: actions})
	}
	notes := slices.Clone(b.items)
	if only != nil {
		notes = []*annotation{only}
	}
	slices.SortStableFunc(notes, func(a, b *annotation) int {
		return cmp.Or(cmp.Compare(a.Page, b.Page), cmp.Compare(a.Y, b.Y), cmp.Compare(a.X, b.X))
	})
	var rows []ui.ContextMenuItem
	for i, n := range notes {
		label := fmt.Sprintf("%d · %s", n.Page+1, n.Kind)
		if n.Text != "" {
			label += " · " + rendering.SanitizeForTerminal(n.Text)
		} else if n.Kind == highlightNote {
			// Distinguish highlights without storing any source text in the profile.
			label += fmt.Sprintf(" · %d–%d", n.Start+1, n.End)
		}
		edit := "Edit"
		switch n.Kind {
		case bookmark, drawing:
			edit = "Rename"
		case highlightNote:
			edit = "Edit comment"
			if n.Text == "" {
				edit = "Add comment"
			}
		}
		opts := []ui.ContextMenuItem{{Label: "Go to page", Action: func() { s.revealNote(n) }}, {Label: edit, Action: func() { s.revealNote(n); s.editNote(n, n) }}}
		if (n.Kind == textBox || n.Kind == comment || n.Kind == drawing) && len(n.Boxes) == 0 {
			opts = append(opts, ui.ContextMenuItem{Label: "Move", Action: func() { s.revealNote(n); s.placeNote(n.Kind, n) }})
		}
		if n.Kind == drawing || len(n.Boxes) > 0 {
			opts = append(opts, ui.ContextMenuItem{Label: "Ask Crude", Action: func() { s.askNote(n) }})
		}
		opts = append(opts, ui.ContextMenuItem{Label: "Delete", Action: func() { b.change(n); s.notice = "Annotation removed. Ctrl+Z to undo." }})
		sub := ui.QuickMenu(label, opts...)
		if only != nil {
			menu = sub
			break
		}
		rows = append(rows, ui.ContextMenuItem{ID: fmt.Sprint(i), Label: label, SearchText: label, Submenu: sub})
	}
	if len(rows) > 0 {
		menu.SearchPlaceholder = "Find an annotation…"
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Searchable: true, SectionLabel: "On these pages", Items: rows})
	}
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: NotesAction, Payload: NotesMenu{s, menu, b, b.version}}}
}
