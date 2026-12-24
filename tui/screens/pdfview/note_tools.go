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

// CopyAction asks the shell to copy its payload, text that was selected.
const CopyAction = "pdfview.copy-text"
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

// here reports whether the open version of the file has the note's page and
// words.
func (s *Screen) here(n *annotation) bool { return !n.Lost && n.Page < len(s.layout.pages) }

func (s *Screen) revealNote(n *annotation) {
	if n.Page >= len(s.layout.pages) {
		return
	}
	s.clearSelection()
	s.outlineOpen = false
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

// PageMenu is the menu of a press at a local cell: an annotation there, else
// what the selected text or the page can do.
func (s *Screen) PageMenu(x, y int) NotesMenu {
	b := s.notes
	if b == nil || len(s.layout.pages) == 0 || !s.viewport.Contains(x, y) {
		return NotesMenu{}
	}
	open := func(res ui.EventResult) NotesMenu {
		menu, _ := res.Action.Payload.(NotesMenu)
		return menu
	}
	selected := s.HasActiveSelection()
	if !selected && s.reading.page == nil {
		for _, hit := range slices.Backward(s.noteHits) {
			if hit.rect.Contains(x, y) {
				return open(s.noteMenu(hit.note))
			}
		}
		if page, left, top, ok := s.layout.toPage(s.viewPoint(x, y)); ok {
			if n := s.noteAt(page, left, top); n != nil {
				return open(s.noteMenu(n))
			}
		}
	}
	run := func(action string) func() {
		return func() { s.queued = s.HandleAction(ui.EventContext{}, ui.Action{ID: action}).Action }
	}
	item := func(label, key, action string) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: label, Detail: key, Action: run(action)}
	}
	askKey := ui.FormatShortcut(ui.AskCrudeKey)
	var sections [][]ui.ContextMenuItem
	if selected {
		text := s.selectedText()
		mark := item("Highlight", "M", markAction)
		note := item("Add comment", "C", commentAction)
		mark.Disabled, note.Disabled = !b.ready, !b.ready
		sections = [][]ui.ContextMenuItem{
			{{Label: "Copy selection", Detail: "Ctrl+C", Disabled: text == "", Action: func() {
				s.queued = &ui.Action{ID: CopyAction, Payload: text}
				s.ClearCopySelection()
			}}, mark, note},
			{{Label: "Ask Crude", Detail: askKey, Action: func() { s.askFrom(AskChat) }}, {Label: "Explain", Action: func() { s.askFrom(AskExplain) }},
				{Label: "Solve on the page", Action: func() { s.askFrom(AskSolve) }}},
		}
	} else {
		place := func(kind noteKind) func() {
			return func() {
				s.placeNote(kind, nil)
				s.notice = ""
				s.dropNote(x, y)
			}
		}
		marked := "Bookmark page"
		if s.pageBookmark() != nil {
			marked = "Remove bookmark"
		}
		book := item(marked, "B", bookmarkAction)
		book.Disabled = !b.ready
		notes := []ui.ContextMenuItem{book}
		if s.reading.page == nil {
			notes = append([]ui.ContextMenuItem{{Label: "Add comment here", Disabled: !b.ready, Action: place(comment)},
				{Label: "Add text box here", Disabled: !b.ready, Action: place(textBox)}}, notes...)
		}
		sections = [][]ui.ContextMenuItem{
			{item("Ask about a part", askKey, askPartAction), {Label: "Select all on this page", Detail: "Ctrl+A", Action: func() { s.selectAll() }}},
			notes,
			{item("Find", "Ctrl+F", findAction), item("Go to page", "Ctrl+G", pageAction)},
		}
	}
	menu := &ui.ContextMenuState{Title: "Page"}
	for _, items := range sections {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: items})
	}
	return NotesMenu{s, menu, b, b.version}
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
					b.load(noteKey(s.notePath, s.version))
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
		if n.Lost {
			label += " · its text is gone"
		} else if !s.here(n) {
			label += " · its page is gone"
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
		var opts []ui.ContextMenuItem
		if n.Page < len(s.layout.pages) {
			opts = append(opts, ui.ContextMenuItem{Label: "Go to page", Action: func() { s.revealNote(n) }}, ui.ContextMenuItem{Label: edit, Action: func() { s.revealNote(n); s.editNote(n, n) }})
		}
		if s.here(n) && (n.Kind == textBox || n.Kind == comment || n.Kind == drawing) && len(n.Boxes) == 0 {
			opts = append(opts, ui.ContextMenuItem{Label: "Move", Action: func() { s.revealNote(n); s.placeNote(n.Kind, n) }})
		}
		if s.here(n) && (n.Kind == drawing || len(n.Boxes) > 0) {
			opts = append(opts, ui.ContextMenuItem{Label: "Ask Crude", Action: func() { s.askNote(n) }})
		}
		opts = append(opts, ui.ContextMenuItem{Label: "Delete", Danger: true, Action: func() { b.change(n); s.notice = "Annotation removed. Ctrl+Z to undo." }})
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
