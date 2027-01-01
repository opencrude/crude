package ui

import (
	"slices"
	"strings"
	"testing"
	"unicode"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/wm"
)

// windowEdges is what a row of a window shows beside its text: the thin lines of
// its edge and blank space.
const windowEdges = "▏▕▔▁ "

func TestBuildDirtyCloseFrame_PaintsAndFocusesCancel(t *testing.T) {
	th := theme.DefaultDark()
	cw := BuildDirtyCloseFrame(th, "doc.go", 2)
	w, h := cw.Measure(80, 40)
	if w < 50 || h < 6 {
		t.Fatalf("unexpected size %dx%d", w, h)
	}
	surf := surface.NewSurface("dirty", w, h, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
	buf := surf.Buffer()
	// The question names the window, so its title row stays blank, and the
	// answers end where the text can end.
	if row := strings.Trim(rowText(buf, 0), windowEdges); row != "" {
		t.Fatalf("the title row repeats the question: %q", row)
	}
	if last := strings.Trim(rowText(buf, h-1), windowEdges); last != "" {
		t.Fatalf("no space below the answers: %q", last)
	}
	if r, ok := cw.Host().ScreenRect(ConfirmButtonID(2)); !ok || r.X+r.W != w-1-WindowInset || r.Y != h-2 {
		t.Fatalf("Cancel is not at the end of the last row: %+v in %dx%d", r, w, h)
	}
	if cw.Host().Focused() != ConfirmButtonID(2) {
		t.Fatalf("expected Cancel focused, got %q", cw.Host().Focused())
	}
}

func TestBuildTreeDeleteFrame_DefaultNo(t *testing.T) {
	th := theme.DefaultDark()
	cw := BuildTreeDeleteFrame(th, `Delete "x"?`, "/tmp/x", 1)
	if cw.Host().Focused() != ConfirmButtonID(1) {
		t.Fatalf("expected No focused, got %q", cw.Host().Focused())
	}
	// Hit-test Yes button region exists
	w, h := cw.Measure(80, 40)
	cw.Host().Resize(w, h)
	cw.Host().Layout()
	found := false
	for y := range h {
		for x := range w {
			if ConfirmButtonIndexFromID(cw.Host().HitTest(x, y)) == 0 {
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatal("expected Yes button hit region")
	}
}

func TestConfirmButtonIndexFromID(t *testing.T) {
	if ConfirmButtonIndexFromID(ConfirmButtonID(0)) != 0 {
		t.Fatal("btn 0")
	}
	if ConfirmButtonIndexFromID(ComponentID("confirm/btn-2")) != 2 {
		t.Fatal("btn 2")
	}
	if ConfirmButtonIndexFromID(ComponentID("other")) != -1 {
		t.Fatal("other")
	}
}

// Regression for the full-width accent slab: buttons in the confirm row must
// size to their labels, not stretch to the dialog width.
func TestConfirmButtonRowStaysLabelSized(t *testing.T) {
	th := theme.DefaultDark()
	cw := BuildTreeDeleteFrame(th, `Delete "vm"?`, "/tmp/vm", 1)
	w, h := cw.Measure(80, 40)
	cw.Host().Resize(w, h)
	cw.Host().Layout()
	no := cw.Host().registry[ConfirmButtonID(1)].(*Button)
	// "[ Cancel ]" measures 10; anything near dialog width means the old
	// last-child stretch leaked back in.
	if bw := no.Bounds().W; bw > len("[ Cancel ]")+2 {
		t.Fatalf("No button stretched to %d of %d dialog width", bw, w)
	}
	yes := cw.Host().registry[ConfirmButtonID(0)].(*Button)
	if yes.Bounds().W != len("[ Delete ]") {
		t.Fatalf("Delete width=%d want 10", yes.Bounds().W)
	}
}

func TestConfirmTwoLongChoicesFitPhone(t *testing.T) {
	labels := []string{"Trust folder", "Open in restricted mode"}
	frame := BuildConfirmFrame(theme.DefaultDark(), ConfirmFrameSpec{Width: 43, Buttons: []ConfirmButtonSpec{{Label: labels[0], ActionID: ConfirmActionYes}, {Label: labels[1], ActionID: ConfirmActionNo}}})
	w, h := frame.Measure(47, 24)
	frame.Host().Resize(w, h)
	frame.Host().Layout()
	for i, label := range labels {
		r, ok := frame.Host().ScreenRect(ConfirmButtonID(i))
		if !ok || r.W != ButtonWidth(label) || r.X+r.W > w || r.Y >= h {
			t.Fatalf("choice %q not fully visible: %+v in %dx%d", label, r, w, h)
		}
	}
}

func TestConfirmActionsUseAvailableRowWidth(t *testing.T) {
	labels := []string{"Paste text", "Attach", "Open", "Copy", "Place…", "Cancel"}
	for width, want := range map[int]int{76: 1, 50: 2, 40: 2} {
		spec := ConfirmFrameSpec{Width: width, Question: "Choose a destination."}
		for _, label := range labels {
			spec.Buttons = append(spec.Buttons, ConfirmButtonSpec{Label: label})
		}
		cw := BuildConfirmFrame(theme.DefaultDark(), spec)
		w, h := cw.Measure(width, 18)
		cw.Host().Resize(w, h)
		cw.Host().Layout()
		rows := map[int]int{}
		for i, label := range labels {
			r, ok := cw.Host().ScreenRect(ConfirmButtonID(i))
			if !ok || r.W != ButtonWidth(label) || r.Y >= h || r.X < rows[r.Y] || r.X+r.W >= w ||
				cw.Host().HitTest(r.X+1, r.Y) != ConfirmButtonID(i) {
				t.Fatalf("%d: %s has invalid hit bounds %+v", width, label, r)
			}
			rows[r.Y] = r.X + r.W + 1
		}
		if len(rows) != want {
			t.Errorf("%d: %d rows, want %d", width, len(rows), want)
		}
	}
}

// The tool confirmation's four-button row (with Auto Review) fits inside its
// 70-column dialog: every button keeps its full label and no button leaves the
// frame, so the last choice is never clipped.
func TestConfirmFourButtonRowFitsToolConfirmation(t *testing.T) {
	th := theme.DefaultDark()
	cw := BuildConfirmFrame(th, ConfirmFrameSpec{
		Title: "Confirmation required", Question: "Allow this operation?",
		Buttons: []ConfirmButtonSpec{
			{Label: "Allow", ActionID: ConfirmActionYes}, {Label: "Always allow", ActionID: ConfirmActionSave},
			{Label: "Deny", ActionID: ConfirmActionNo}, {Label: "Auto Review…", ActionID: ConfirmActionAuto},
		},
		Width: 70,
	})
	w, h := cw.Measure(80, 40)
	cw.Host().Resize(w, h)
	cw.Host().Layout()
	labels := []string{"Allow", "Always allow", "Deny", "Auto Review…"}
	for i, label := range labels {
		btn := cw.Host().registry[ConfirmButtonID(i)].(*Button)
		b := btn.Bounds()
		if b.W < len([]rune("[ "+label+" ]")) {
			t.Fatalf("button %d %q clipped to width %d", i, label, b.W)
		}
		if b.X+b.W > w {
			t.Fatalf("button %d %q ends at %d past dialog width %d", i, label, b.X+b.W, w)
		}
	}
}

// Danger dialogs get the error-colored border accent via the severity path in
// themes with lines. Without them the sign has the color, and the edge is quiet.
func TestConfirmFrameSeverityAccent(t *testing.T) {
	th := theme.DefaultDark()
	th.Lines = true
	cw := BuildTreeDeleteFrame(th, `Delete "x"?`, "/tmp/x", 1)
	frame, ok := cw.Root().(*WindowFrame)
	if !ok {
		t.Fatal("expected WindowFrame root")
	}
	if !frame.hasBorderAccent || frame.borderAccent != ColorError {
		t.Fatalf("danger frame should carry the error accent: %v %v", frame.hasBorderAccent, frame.borderAccent)
	}
	w, h := cw.Measure(80, 40)
	surf := surface.NewSurface("danger", w, h, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
	if got, want := surf.Buffer().Get(0, 0).FG, rendering.ThemeColorToCell(th.Colors.Error); got != want {
		t.Fatalf("border=%v want error %v", got, want)
	}
}

// Switching the theme while a dialog is open painted the old theme's colors
// inside the new frame: every text row had the old popup background and ink
// baked in. All of the dialog's colors are roles of the host's tokens.
func TestConfirmFrameFollowsThemeSwitch(t *testing.T) {
	dark, light := theme.DefaultDark(), theme.DefaultLight()
	light.Lines = true // the border is one of the colors
	light.Tree.Config.UseNerdFont = new(false)
	cw := BuildTreeDeleteFrame(dark, `Delete "x"?`, "/tmp/x", 1)
	cw.Host().SetTheme(light)
	w, h := cw.Measure(80, 40)
	surf := surface.NewSurface("switched", w, h, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: light, Focused: true})
	buf := surf.Buffer()
	tokens := NewTokenSet(light)
	if got, want := buf.Get(0, 0).FG, tokens.Color(ColorError); got != want {
		t.Fatalf("border keeps the old theme: %v want %v", got, want)
	}
	question := -1
	for y := range h {
		if strings.Contains(rowText(buf, y), `"x"?`) {
			question = y
			break
		}
	}
	if question < 0 {
		t.Fatalf("no question row:\n%s", testBufferText(buf))
	}
	fill := tokens.Color(ColorPopupBg)
	for x := 1; x < w-1; x++ {
		c := buf.Get(x, question)
		if c.BG != fill {
			t.Fatalf("question row cell %d has background %v, want the light popup %v", x, c.BG, fill)
		}
		if x >= 3+dialogIconColumns && unicode.IsLetter(c.Char) && c.FG != tokens.Color(ColorFg) {
			t.Fatalf("question ink %v at %d, want the light foreground %v", c.FG, x, tokens.Color(ColorFg))
		}
	}
}

// Long paths wrap instead of clipping mid-word.
func TestConfirmFrameDetailWraps(t *testing.T) {
	th := theme.DefaultDark()
	long := "/very/long/path/that/overflows/any/reasonable/dialog/width/deeply/nested/file.txt"
	cw := BuildTreeDeleteFrame(th, `Delete "file.txt"?`, long, 1)
	w, _ := cw.Measure(80, 40)
	if w != 60+dialogIconColumns {
		t.Fatalf("width=%d", w)
	}
	_, h := cw.Measure(80, 40)
	surf := surface.NewSurface("detail", w, h, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
	var joined strings.Builder
	rows := 0
	for line := range strings.SplitSeq(testBufferText(surf.Buffer()), "\n") {
		inner := strings.Trim(line, windowEdges+"│")
		if strings.ContainsAny(inner, "/") && !strings.Contains(inner, "Delete") {
			rows++
			joined.WriteString(inner)
		}
	}
	if rows < 2 {
		t.Fatalf("the path did not wrap:\n%s", testBufferText(surf.Buffer()))
	}
	if !strings.Contains(joined.String(), long) {
		t.Fatalf("the wrapped path lost text: %q\n%s", joined.String(), testBufferText(surf.Buffer()))
	}
}

// The sign has a column of its own, and all text starts beside it.
func TestConfirmTextStandsBesideItsSign(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	cw := BuildDirtyCloseFrame(th, "a.go", 2)
	w, h := cw.Measure(80, 40)
	surf := surface.NewSurface("dialog", w, h, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
	rows := strings.Split(strings.NewReplacer("▏", " ", "▕", " ").Replace(testBufferText(surf.Buffer())), "\n")
	if strings.Index(rows[1], "!") != 3 || strings.Index(rows[1], "Save the changes") != 6 || strings.Index(rows[2], "If you discard") != 6 {
		t.Fatalf("the text is not on one column beside the sign:\n%s", strings.Join(rows, "\n"))
	}
}

// A text button is a chip with round ends in the columns of its brackets, and
// only the main action takes the accent: a focused Cancel is a bright chip, not
// a second main action.
func TestTextButtonsAreChips(t *testing.T) {
	th := theme.DefaultDark()
	th.Shapes = theme.RasterCurves
	th.Tree.Config.UseNerdFont = new(true)
	cw := BuildDirtyCloseFrame(th, "a.go", 2)
	w, h := cw.Measure(80, 40)
	surf := surface.NewSurface("dialog", w, h, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
	tokens, fills := NewTokenSet(th), []cell.Color(nil)
	for i := range 3 {
		r, _ := cw.Host().ScreenRect(ConfirmButtonID(i))
		left, fill, right := surf.Buffer().Get(r.X, r.Y), surf.Buffer().Get(r.X+1, r.Y).BG, surf.Buffer().Get(r.X+r.W-1, r.Y)
		if left.Char != dropLeft || right.Char != dropRight || left.FG != fill || right.FG != fill || left.BG != tokens.Color(ColorPopupBg) {
			t.Errorf("button %d has no round ends: %+v %+v", i, left, right)
		}
		fills = append(fills, fill)
		if ratio := cell.ContrastRatio(surf.Buffer().Get(r.X+2, r.Y).FG, fill); ratio < 4.5 {
			t.Errorf("button %d has contrast %.2f", i, ratio)
		}
	}
	popup := tokens.Color(ColorPopupBg)
	if focused := popup.Blend(tokens.Color(ColorFg), .3); fills[2] != focused || fills[0] == fills[1] || fills[0] == focused || slices.Contains(fills, tokens.Color(ColorPopupButtonBg)) {
		t.Errorf("Save, Discard and the focused Cancel have the fills %v", fills)
	}
	th.Lines = true
	plain := BuildDirtyCloseFrame(th, "a.go", 2)
	plain.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
	if text := testBufferText(surf.Buffer()); !strings.Contains(text, "[ Save ]") {
		t.Errorf("few colors need brackets:\n%s", text)
	}
}

// testBufferText renders a cell buffer to plain text (test-local helper).
func testBufferText(buf *surface.CellBuffer) string {
	var b strings.Builder
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			r := buf.Get(x, y).Char
			if r == 0 {
				b.WriteByte(' ')
			} else {
				b.WriteRune(r)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// Action semantics drive button variants: destructive = danger (error fill),
// affirmative = primary (accent fill), neutral = secondary (accent2 fill).
func TestConfirmButtonVariants(t *testing.T) {
	th := theme.DefaultDark()
	cw := BuildDirtyCloseFrame(th, "a.go", 2)
	w, h := cw.Measure(80, 40)
	cw.Host().Resize(w, h)
	cw.Host().Layout()
	want := []ButtonVariant{VariantPrimary, VariantDanger, VariantSecondary}
	for i, v := range want {
		btn := cw.Host().registry[ConfirmButtonID(i)].(*Button)
		if btn.variant != v {
			t.Fatalf("btn %d variant=%d want %d", i, btn.variant, v)
		}
	}
}

// Focus moves in place without rebuilding: MoveConfirmFocus wraps at both ends.
func TestMoveConfirmFocusWraps(t *testing.T) {
	th := theme.DefaultDark()
	cw := BuildDirtyCloseFrame(th, "a.go", 2)
	if cw.Host().Focused() != ConfirmButtonID(2) {
		t.Fatalf("start focus=%q", cw.Host().Focused())
	}
	if n := MoveConfirmFocus(cw, 1, 3); n != 0 {
		t.Fatalf("wrap forward: n=%d", n)
	}
	if cw.Host().Focused() != ConfirmButtonID(0) {
		t.Fatalf("focus after forward wrap=%q", cw.Host().Focused())
	}
	if n := MoveConfirmFocus(cw, -1, 3); n != 2 {
		t.Fatalf("wrap backward: n=%d", n)
	}
	if cw.Host().Focused() != ConfirmButtonID(2) {
		t.Fatalf("focus after backward wrap=%q", cw.Host().Focused())
	}
}

// Visual changes bridge to the compositor: the WM wires the dirty callback,
// and focus/hover moves mark window content dirty (the stale-surface bug).
func TestConfirmVisualChangeMarksWindowDirty(t *testing.T) {
	th := theme.DefaultDark()
	cw := BuildDirtyCloseFrame(th, "a.go", 2)
	dirty := 0
	cw.SetMarkContentDirty(func() { dirty++ })
	MoveConfirmFocus(cw, 1, 3)
	if dirty == 0 {
		t.Fatal("focus move did not mark window content dirty")
	}
	SetConfirmHover(cw, 1)
	if dirty < 2 {
		t.Fatal("hover move did not mark window content dirty")
	}
	// Same target again: no redundant dirty marks.
	SetConfirmHover(cw, 1)
	if dirty != 2 {
		t.Fatalf("redundant hover marked dirty %d times", dirty)
	}
}

// Hover and keyboard focus paint differently: focused button takes the
// variant accent fill, hovered (unfocused) takes the subtle ColorHover tint.
func TestConfirmHoverDistinctFromFocus(t *testing.T) {
	th := theme.DefaultDark()
	tokens := NewTokenSet(th)
	cw := BuildDirtyCloseFrame(th, "a.go", 2)
	w, h := cw.Measure(80, 40)
	cw.Host().Resize(w, h)
	cw.Host().Layout()
	cw.Host().Focus(ConfirmButtonID(0)) // keyboard focus on Save
	SetConfirmHover(cw, 1)              // mouse over Discard
	surf := surface.NewSurface("hv", w, h, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
	buf := surf.Buffer()
	// screen rects are surface-absolute (bounds are parent-relative per the
	// paint contract); probe via Host hit-test geometry.
	fr, okF := cw.Host().ScreenRect(ConfirmButtonID(0))
	hr, okH := cw.Host().ScreenRect(ConfirmButtonID(1))
	if !okF || !okH {
		t.Fatal("button screen rects missing")
	}
	focusCell := buf.Get(fr.X+2, fr.Y)
	hoverCell := buf.Get(hr.X+2, hr.Y)
	if !focusCell.BG.Equal(tokens.Color(ColorAccent)) {
		t.Fatalf("focused fill=%v want accent", focusCell.BG)
	}
	if !hoverCell.BG.Equal(tokens.Color(ColorHover)) {
		t.Fatalf("hovered fill=%v want hover", hoverCell.BG)
	}
}
