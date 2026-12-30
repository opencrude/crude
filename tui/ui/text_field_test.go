package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
)

func TestTextField_TypeAndSubmit(t *testing.T) {
	th := theme.DefaultDark()
	ts := NewTokenSet(th)
	f := NewTextField("q", ts)
	f.SetPlaceholder("search…")
	f.Layout(LayoutContext{}, Rect{W: 20, H: 1})

	f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: 'a', Text: "a"}))
	f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: 'b', Text: "b"}))
	if f.Value() != "ab" {
		t.Fatal(f.Value())
	}
	res := f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if res.Action == nil || res.Action.ID != "input.submit" {
		t.Fatalf("%+v", res.Action)
	}
	if res.Action.Payload != "ab" {
		t.Fatal(res.Action.Payload)
	}
}

func TestTextFieldMouseDragSelectionUsesPointerCapture(t *testing.T) {
	f := NewTextField("q", nil)
	f.SetValue("abcdef")
	f.Layout(LayoutContext{}, Rect{W: 10, H: 1})
	var copied []string
	f.SetClipboardCopy(func(text string) tea.Cmd {
		return func() tea.Msg {
			copied = append(copied, text)
			return nil
		}
	})
	clicked := f.Handle(EventContext{LocalX: 1}, MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
	if clicked.Action == nil || clicked.Action.ID != "ui.capture" || !f.IsSelecting() {
		t.Fatalf("click did not capture selection: %+v", clicked)
	}
	f.Handle(EventContext{LocalX: 4}, MouseMotionEvent(tea.MouseMotionMsg{}))
	if got := f.SelectedText(); got != "bcd" {
		t.Fatalf("selected text=%q", got)
	}
	res := f.Handle(EventContext{LocalX: 4}, MouseReleaseEvent(tea.MouseReleaseMsg{X: 4, Button: tea.MouseLeft}))
	if f.IsSelecting() || f.SelectedText() != "bcd" {
		t.Fatalf("release selection=%q selecting=%v, want 'bcd' kept for editing", f.SelectedText(), f.IsSelecting())
	}
	if res.Cmd != nil {
		t.Fatal("release of an editable drag returned a clipboard command")
	}
	f.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: 'X', Text: "X"}))
	if f.Value() != "aXef" {
		t.Fatalf("typing over the kept drag selection = %q, want aXef", f.Value())
	}
	if len(copied) != 0 {
		t.Fatalf("editable drag touched the clipboard: %q", copied)
	}

	// Read-only fields also require explicit Copy.
	f.SetReadOnly(true)
	f.Handle(EventContext{LocalX: 0}, MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
	f.Handle(EventContext{LocalX: 2}, MouseMotionEvent(tea.MouseMotionMsg{}))
	res = f.Handle(EventContext{LocalX: 2}, MouseReleaseEvent(tea.MouseReleaseMsg{X: 2, Button: tea.MouseLeft}))
	if f.SelectedText() != "aX" || res.Cmd != nil || len(copied) != 0 {
		t.Fatalf("read-only release selection=%v cmd=%v", f.HasSelection(), res.Cmd != nil)
	}
	runClipboardCmd(t, f.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})))
	if len(copied) != 1 || copied[0] != "aX" {
		t.Fatalf("copied=%q want [aX]", copied)
	}
}

// A press that never drags must not copy: it only ends the drag, so a
// Shift-click keeps its extended range while a plain click collapses it.
func TestTextFieldClickWithoutDragKeepsSelection(t *testing.T) {
	f := NewTextField("q", nil)
	f.SetValue("abcdef")
	f.Layout(LayoutContext{}, Rect{W: 10, H: 1})
	f.Edit().SetCursor(1, false)
	f.Edit().SetCursor(4, true)
	f.Handle(EventContext{LocalX: 2}, MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft, Mod: 0}))
	// A plain click collapses; no physical movement means no copy on release.
	res := f.Handle(EventContext{LocalX: 2}, MouseReleaseEvent(tea.MouseReleaseMsg{X: 2, Button: tea.MouseLeft}))
	if res.Cmd != nil {
		t.Fatal("click without drag returned a clipboard command")
	}
	if f.HasSelection() || f.Edit().Cursor() != 2 {
		t.Fatal("plain click did not collapse at hit boundary")
	}
}

func TestFocusedEmptyTextFieldOverlaysBlockCursorWithoutShiftingPlaceholder(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	f := NewTextField("q", tokens)
	f.SetPlaceholder("Filter")
	f.cursor.MarkActivity()
	f.Layout(LayoutContext{}, Rect{W: 10, H: 1})
	buf := surface.NewCellBuffer(10, 1)
	f.Paint(buf, 0, 0, PaintContext{Focused: true})
	if buf.Get(0, 0).Char != 'F' || buf.Get(1, 0).Char != 'i' {
		t.Fatalf("focused placeholder cells=%q %q", buf.Get(0, 0).Char, buf.Get(1, 0).Char)
	}
	if !buf.Get(0, 0).Attr.Has(cell.AttrReverse) {
		t.Fatalf("placeholder cursor attrs=%v want reverse block", buf.Get(0, 0).Attr)
	}
}

func TestTextFieldBlockCursorPreservesOccupiedGlyphAndEndGeometry(t *testing.T) {
	f := NewTextField("q", NewTokenSet(theme.DefaultDark()))
	f.SetValue("abc")
	f.Edit().SetCursor(1, false)
	f.cursor.MarkActivity()
	f.Layout(LayoutContext{}, Rect{W: 8, H: 1})
	buf := surface.NewCellBuffer(8, 1)
	f.Paint(buf, 0, 0, PaintContext{Focused: true})
	if c := buf.Get(1, 0); c.Char != 'b' || !c.Attr.Has(cell.AttrReverse) {
		t.Fatalf("occupied cursor cell=%+v want preserved b with reverse", c)
	}
	if buf.Get(0, 0).Char != 'a' || buf.Get(2, 0).Char != 'c' {
		t.Fatal("cursor changed occupied text geometry")
	}

	f.Edit().MoveEnd(false)
	buf = surface.NewCellBuffer(8, 1)
	f.Paint(buf, 0, 0, PaintContext{Focused: true})
	if c := buf.Get(3, 0); c.Char != ' ' || !c.Attr.Has(cell.AttrReverse) {
		t.Fatalf("end cursor cell=%+v want reverse blank overlay", c)
	}
	if buf.Get(0, 0).Char != 'a' || buf.Get(2, 0).Char != 'c' {
		t.Fatal("end cursor consumed text width")
	}
}

func TestTextField_PasteAndUnicode(t *testing.T) {
	f := NewTextField("q", nil)
	f.Layout(LayoutContext{}, Rect{W: 30, H: 1})
	f.Handle(EventContext{Focused: true}, CustomEvent(tea.PasteMsg{Content: "日本語test"}))
	if f.Value() != "日本語test" {
		t.Fatal(f.Value())
	}
	// backspace removes one rune
	f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyBackspace}))
	if f.Value() != "日本語tes" {
		t.Fatal(f.Value())
	}
}

func TestTextField_MousePositionsCursor(t *testing.T) {
	f := NewTextField("q", nil)
	f.SetValue("hello")
	f.Layout(LayoutContext{}, Rect{W: 20, H: 1})
	f.Handle(EventContext{LocalX: 2, LocalY: 0, Focused: true}, MouseClickEvent(tea.MouseClickMsg{X: 2, Y: 0, Button: tea.MouseLeft}))
	if f.Edit().Cursor() != 2 {
		t.Fatalf("cur=%d", f.Edit().Cursor())
	}
}

func TestTextField_PaintPlaceholderAndValue(t *testing.T) {
	th := theme.DefaultDark()
	ts := NewTokenSet(th)
	f := NewTextField("q", ts)
	f.SetPrompt(">")
	f.SetPlaceholder("type here")
	f.Layout(LayoutContext{}, Rect{W: 20, H: 1})
	buf := surface.NewCellBuffer(20, 1)
	f.Paint(buf, 0, 0, PaintContext{Theme: th, Focused: true})
	// prompt at 0
	if buf.Get(0, 0).Char != '>' {
		t.Fatalf("prompt %c", buf.Get(0, 0).Char)
	}
	// type and repaint
	f.SetValue("xy")
	buf.Clear()
	f.Paint(buf, 0, 0, PaintContext{Theme: th, Focused: true})
	if buf.Get(1, 0).Char != 'x' {
		t.Fatalf("value %c", buf.Get(1, 0).Char)
	}
}

func TestTextField_PromptEndPaintsGlyphAfterValue(t *testing.T) {
	th := theme.DefaultDark()
	ts := NewTokenSet(th)
	f := NewTextField("q", ts)
	f.SetPrompt(" ⌕")
	f.SetPromptPlacement(PromptEnd)
	f.SetValue("xy")
	f.Layout(LayoutContext{}, Rect{W: 20, H: 1})
	buf := surface.NewCellBuffer(20, 1)
	f.Paint(buf, 0, 0, PaintContext{Theme: th, Focused: true})
	if buf.Get(0, 0).Char != 'x' || buf.Get(1, 0).Char != 'y' {
		t.Fatalf("value should start at column 0, got %q%q", buf.Get(0, 0).Char, buf.Get(1, 0).Char)
	}
	if buf.Get(18, 0).Char != ' ' || buf.Get(19, 0).Char != '⌕' {
		t.Fatalf("trailing prompt got %q%q", buf.Get(18, 0).Char, buf.Get(19, 0).Char)
	}
}

func TestSearchClearPromptPaintClickAndUndo(t *testing.T) {
	for _, nerd := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		ts := NewTokenSet(th)
		f := NewFilterField("query", ts)
		f.SetPrompt(SearchGlyphEnd(ts))
		f.SetPromptPlacement(PromptEnd)
		host := NewHost(th, f)
		host.Resize(18, 1)
		host.Layout()
		host.Focus(f.ID())
		var changes []string
		f.OnChanged(func(v string) { changes = append(changes, v) })
		host.Handle(tea.PasteMsg{Content: "long search pattern"})
		buf := surface.NewCellBuffer(18, 1)
		host.Paint(buf)
		cross := '×'
		if nerd {
			cross = '\uea76' // as on a tab
		}
		if got := buf.Get(16, 0).Char; got != cross {
			t.Fatalf("Nerd Font %v: missing clear control in %q", nerd, rowText(buf, 0))
		}
		host.Handle(tea.MouseClickMsg{X: 16, Button: tea.MouseRight})
		if f.Value() == "" {
			t.Fatal("right click cleared the query")
		}
		host.Handle(tea.MouseClickMsg{X: 16, Button: tea.MouseLeft})
		host.Paint(buf)
		if f.Value() != "" || len(changes) != 2 || changes[1] != "" || buf.Get(16, 0).Char == cross || host.Focused() != f.ID() {
			t.Fatalf("clear did not notify once and restore the empty field: %q, %q", changes, rowText(buf, 0))
		}
		host.Handle(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
		if f.Value() != "long search pattern" || len(changes) != 3 {
			t.Fatal("clear must be a single undoable edit")
		}
	}
}

func TestNarrowSearchFieldKeepsValueAndAdjacentBadge(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	ts := NewTokenSet(th)
	f := NewTextField("query", ts)
	f.SetPrompt(SearchGlyphEnd(ts))
	f.SetPromptPlacement(PromptEnd)
	f.SetValue("a")
	f.Layout(LayoutContext{}, Rect{W: 2, H: 1})
	buf := surface.NewCellBuffer(4, 1)
	buf.WriteString(2, 0, "22", cell.NoColor, cell.NoColor, 0)
	f.Paint(buf, 0, 0, PaintContext{Theme: th})
	if got := rowText(buf, 0); got != "a 22" {
		t.Fatalf("query or adjacent badge obscured: %q", got)
	}
}

func TestTextField_ReadOnlyDisabled(t *testing.T) {
	f := NewTextField("q", nil)
	f.SetValue("x")
	f.SetReadOnly(true)
	f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: 'a', Text: "a"}))
	if f.Value() != "x" {
		t.Fatal("readonly")
	}
	f.SetReadOnly(false)
	f.SetDisabled(true)
	res := f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: 'a', Text: "a"}))
	if res.Handled {
		t.Fatal("disabled ignores")
	}
}

func TestTextField_CtrlASelectAll(t *testing.T) {
	f := NewTextField("q", nil)
	f.SetValue("hello")
	f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl}))
	if !f.Edit().HasSelection() || f.Edit().SelectedText() != "hello" {
		t.Fatal(f.Edit().SelectedText())
	}
}

func TestTextFieldMatureEditingContract(t *testing.T) {
	f := NewTextField("field", NewTokenSet(theme.DefaultDark()))
	f.Layout(LayoutContext{}, Rect{W: 8, H: 1})
	f.SetValue("one two")
	f.Edit().SetCursor(4, false)
	f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyDelete, Mod: tea.ModCtrl}))
	if got := f.Value(); got != "one " {
		t.Fatalf("ctrl+delete=%q", got)
	}
	f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl}))
	if got := f.Value(); got != "one two" {
		t.Fatalf("undo=%q", got)
	}
	f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl | tea.ModShift}))
	if got := f.Value(); got != "one " {
		t.Fatalf("redo=%q", got)
	}

	f.SetValue("alpha beta")
	click := MouseClickEvent(tea.MouseClickMsg{X: 2, Button: tea.MouseLeft})
	f.Handle(EventContext{LocalX: 2}, click)
	f.Handle(EventContext{LocalX: 2}, click)
	if got := f.SelectedText(); got != "alpha" {
		t.Fatalf("double-click selection=%q", got)
	}
	if res := f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})); !res.Handled || res.Cmd == nil {
		t.Fatalf("ctrl+c result=%+v", res)
	}
	// A keyboard action ends the prior multi-click sequence.
	f.Handle(EventContext{LocalX: 2}, click)
	f.Handle(EventContext{LocalX: 2}, click)
	f.Handle(EventContext{LocalX: 2}, click)
	if got := f.SelectedText(); got != "alpha beta" {
		t.Fatalf("triple-click selection=%q", got)
	}
	if res := f.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})); !res.Handled || res.Cmd == nil || f.Value() != "" {
		t.Fatalf("ctrl+x result=%+v value=%q", res, f.Value())
	}
}

func TestTextFieldDragOutsideAutoscrollsSelection(t *testing.T) {
	f := NewTextField("field", nil)
	f.SetValue("0123456789abcdef")
	f.Layout(LayoutContext{}, Rect{W: 5, H: 1})
	f.Edit().SetCursor(0, false)
	f.Handle(EventContext{LocalX: 0}, MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
	for range 12 {
		f.Handle(EventContext{LocalX: 12}, MouseMotionEvent(tea.MouseMotionMsg{Button: tea.MouseLeft}))
	}
	if f.ViewStart() == 0 || !f.HasSelection() {
		t.Fatalf("outside drag viewStart=%d selection=%q", f.ViewStart(), f.SelectedText())
	}
}

func TestTextFieldWideGraphemeCursorAndShiftClick(t *testing.T) {
	f := NewTextField("field", NewTokenSet(theme.DefaultDark()))
	f.SetValue("界alpha")
	f.Edit().SetCursor(0, false)
	f.Layout(LayoutContext{}, Rect{W: 10, H: 1})
	f.cursor.MarkActivity()
	buf := surface.NewCellBuffer(10, 1)
	f.Paint(buf, 0, 0, PaintContext{Focused: true})
	if c := buf.Get(0, 0); c.Content != "界" || c.Width != 2 || !c.Attr.Has(cell.AttrReverse) {
		t.Fatalf("wide cursor cell=%+v", c)
	}
	f.Handle(EventContext{LocalX: 2}, MouseClickEvent(tea.MouseClickMsg{X: 2, Button: tea.MouseLeft}))
	f.Handle(EventContext{LocalX: 5}, MouseClickEvent(tea.MouseClickMsg{X: 5, Button: tea.MouseLeft, Mod: tea.ModShift}))
	if got := f.SelectedText(); got != "alp" {
		t.Fatalf("shift-click selection=%q", got)
	}
}
