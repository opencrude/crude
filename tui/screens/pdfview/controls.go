package pdfview

import (
	"context"
	"fmt"
	"math"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/pdfdoc"
	"crude/tui/rendering"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/ui"
)

type labelResult struct {
	gen  uint64
	page int
	err  error
}

func (s *Screen) cancelLabel() {
	s.labelGen++
	if s.labelCancel != nil {
		s.labelCancel()
		s.labelCancel = nil
		s.notice = ""
	}
}

func (s *Screen) resolveLabel(name string) {
	name = strings.TrimSpace(name)
	if name == "" || len(s.info.Pages) <= pdfdoc.PageWindow {
		s.notice = "Page not found. Enter a page number or label."
		return
	}
	s.cancelLabel()
	s.notice = "Looking for the page label…"
	ctx, cancel := context.WithCancel(s.renderer.ctx)
	s.labelCancel = cancel
	doc, post, gen := s.doc, s.post, s.labelGen
	go func() {
		defer cancel()
		page, err := doc.FindLabel(ctx, name)
		if ctx.Err() == nil {
			post(Msg{owner: s, doc: doc, label: &labelResult{gen, page, err}})
		}
	}()
}

// Each mode owns an editor, so paste and undo cannot cross the password,
// query and page fields. Pointer focus stays on the page owner.
type entryField struct {
	*ui.TextField
	owner *Screen
}

func (f *entryField) PointerFocusTarget() ui.ComponentID { return f.owner.ID() }
func (f *entryField) PasteActive() bool                  { return !f.owner.closed && f.owner.entry() == f }

func (f *entryField) PasteText(text string) {
	if !f.PasteActive() || len(text) > 8192 {
		return
	}
	f.TextField.PasteText(strings.ReplaceAll(ui.PastedLineBreaks(text), "\n", " "))
	f.changed()
}

func (f *entryField) changed() {
	s := f.owner
	if f == s.find {
		s.reading.area.ClearSelection()
		s.query.Text = f.Value()
		s.startSearch()
		s.refreshMarks()
		s.request()
	}
	s.passwordErr = false
	s.refreshStatus()
}

func (f *entryField) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if !f.PasteActive() {
		return ui.EventResult{}
	}
	if evt.IsKey() {
		return f.owner.handleKey(ctx, evt.Key)
	}
	return f.editEvent(ctx, evt)
}

func (f *entryField) editEvent(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	before := f.Value()
	res := f.TextField.Handle(ctx, evt)
	if res.Action != nil && res.Action.ID == ui.ActionTextPaste {
		res.Action.Payload = ui.ClipboardPasteTarget(f)
	}
	if f.Value() != before {
		f.changed()
	}
	return res
}

func (f *entryField) Paint(buf *surface.CellBuffer, x, y int, ctx ui.PaintContext) {
	ctx.Focused = f.PasteActive()
	f.TextField.Paint(buf, x, y, ctx)
}

func (s *Screen) initControls() {
	id := func(part string) ui.ComponentID { return ui.NewID(s.ID(), part) }
	s.initInk()
	s.noteField = &entryField{ui.NewTextField(id("annotation-text"), s.tokens), s}
	s.find = &entryField{ui.NewSearchInput(id("query"), s.tokens), s}
	s.find.SetPlaceholder("Find in PDF")
	s.secret = &entryField{ui.NewTextField(id("password"), s.tokens), s}
	s.secret.SetPlaceholder("Password")
	s.secret.SetPassword(true)
	s.jump = &entryField{ui.NewTextField(id("page-number"), s.tokens), s}
	s.jump.SetPlaceholder("Page number or label")
	s.back = panelchrome.NewViewerButton(id("back"), s.ID(), backAction, "Close", "Esc", "\uf00d", "×")
	s.previous = panelchrome.NewViewerButton(id("previous"), s.ID(), previousAction, "Previous match", ui.FormatShortcut(ui.PreviousMatchChord), "\uf077", "↑")
	s.submit = panelchrome.NewViewerButton(id("submit"), s.ID(), submitAction, "Enter", "Enter", "\uf2f6", "↵")
	s.scroll = ui.NewScrollModel()
	s.reading.area = ui.NewTextArea(id("text-page"), s.tokens, true)
	s.reading.area.SetReadOnly(true)
	s.bar = ui.NewScrollbarControl(id("scroll"), s.scroll, s.tokens)
	s.bar.OnScroll(func(_, offset int) {
		if s.reading.page != nil {
			return
		}
		s.scrollTo(s.scrollX, float64(offset), false)
		s.request()
		s.refreshStatus()
	})
}

func (s *Screen) entry() *entryField {
	switch {
	case s.askPassword:
		return s.secret
	case s.editing != nil:
		return s.noteField
	case s.jumping:
		return s.jump
	case s.finding:
		return s.find
	}
	return nil
}

func (s *Screen) layoutControls() {
	s.updateTools()
	ctx := s.layoutCtx
	v := s.viewport
	s.scroll.SetContent(s.layout.height)
	s.scroll.SetViewport(s.layout.viewH)
	s.scroll.ScrollTo(int(math.Round(s.scrollY)))
	track := ui.Rect{}
	if s.doc != nil && s.barX >= 0 && !s.outlineCovers() && s.bar.Needed() {
		track = ui.Rect{X: s.barX, Y: v.Y, W: 1, H: v.H}
	}
	s.bar.Layout(ctx, track)
	field := s.entry()
	for _, f := range []*entryField{s.secret, s.jump, s.find, s.noteField} {
		if f != field && !f.Bounds().Empty() {
			f.Layout(ctx, ui.Rect{})
		}
	}
	s.entryNote = ""
	area := s.body
	button := func(b *panelchrome.ViewerButton, show bool) {
		r := ui.Rect{}
		if show && area.W >= 6 && area.H > 0 {
			area.W -= 3
			r = ui.Rect{X: area.X + area.W, Y: area.Y, W: 3, H: 1}
		}
		b.Layout(ctx, r)
	}
	button(s.back, field != nil)
	button(s.submit, field != nil)
	button(s.previous, field == s.find)
	if field == nil {
		return
	}
	note := ""
	switch field {
	case s.secret:
		s.submit.SetPresentation("Open PDF", "\uf09c", "OK")
	case s.noteField:
		s.submit.SetPresentation("Save annotation", "\uf00c", "OK")
		note = string(s.editing.Kind)
		if len(field.Value()) > 8192 {
			note = "Shorten the text"
		}
	case s.jump:
		s.submit.SetPresentation("Go to page", "\uf061", ">")
		note = fmt.Sprintf("1 to %d", len(s.info.Pages))
	case s.find:
		s.submit.SetPresentation("Next match", "\uf078", "v")
		note = s.findNote()
	}
	s.entryNote = rendering.TruncateVisual(note, max(0, area.W-8), "…")
	if s.entryNote != "" {
		area.W -= rendering.VisibleWidth(s.entryNote) + 1
		s.noteX = area.X + area.W
		area.W--
	}
	area.H = min(1, area.H)
	field.Layout(ctx, area)
}

// AskPage opens the row that takes a page number.
func (s *Screen) AskPage() {
	if s.doc != nil && len(s.info.Pages) > 0 && s.editing == nil {
		s.stopPlacing()
		s.openJump("")
		s.refreshStatus()
	}
}

func (s *Screen) openJump(value string) {
	s.outlineOpen, s.finding, s.jumping = false, false, true
	s.jump.SetValue(value)
	s.layoutControls()
}

func (s *Screen) entryKey(ctx ui.EventContext, k tea.KeyPressMsg, f *entryField) ui.EventResult {
	if f == s.noteField {
		switch k.String() {
		case "enter":
			return s.endNote(true)
		case "esc":
			return s.endNote(false)
		}
		return f.editEvent(ctx, ui.KeyEvent(k))
	}
	switch k.String() {
	case "esc":
		if f == s.secret {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: CloseAction}}
		}
		s.jumping, s.finding = false, false
		if f == s.find {
			s.reading.area.ClearSelection()
			f.SetValue("")
			f.changed()
		}
		return s.moved()
	case "enter", "shift+enter", "f3", "shift+f3":
		switch f {
		case s.secret:
			if f.Value() != "" && !s.opening {
				s.password = f.Value()
				s.startOpen()
			}
		case s.jump:
			s.jumping = false
			if p, ok := s.pageByName(f.Value()); ok {
				s.goToPage(p, true)
			} else {
				s.resolveLabel(f.Value())
			}
		case s.find:
			s.stepMatch(!k.Mod.Contains(tea.ModShift))
		}
		return s.moved()
	case "ctrl+u":
		f.ClearWithHistory()
		f.changed()
		return painted
	}
	if f == s.find {
		switch k.String() {
		case "alt+c":
			s.query.CaseSensitive = !s.query.CaseSensitive
		case "alt+w":
			s.query.WholeWord = !s.query.WholeWord
		case "alt+r":
			s.query.Regex = !s.query.Regex
		case "ctrl+f":
			f.Edit().SelectAll()
			return painted
		default:
			return f.editEvent(ctx, ui.KeyEvent(k))
		}
		f.changed()
		return painted
	}
	return f.editEvent(ctx, ui.KeyEvent(k))
}
