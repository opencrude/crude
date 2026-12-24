package ui

import (
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/wm"
)

// TestFindReplaceFramePaintsValueViaNativeTextField asserts the find/replace
// popup's editable surfaces paint through the native ui.TextField surface path:
// the find/replace values written into the frame spec appear in the painted
// cell buffer (no ANSI bridge), and updating the mounted TextField repaints
// the new value on the next frame.
func TestFindReplaceFramePaintsValueViaNativeTextField(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	cw := BuildFindReplaceFrame(th, FindReplaceFrameSpec{
		FindValue:    "needle",
		ReplaceValue: "hay",
		ReplaceMode:  true,
		Width:        60,
	})

	w, h := cw.Measure(60, 8)
	surf := surface.NewSurface("fr", w, h, cell.TransparentBlank())
	ctx := &wm.RenderContext{Theme: th, Focused: true}
	cw.Render(surf, ctx)

	got := plainAll(surf)
	if !strings.Contains(got, "needle") {
		t.Fatalf("painted find surface missing value %q:\n%s", "needle", got)
	}
	if !strings.Contains(got, "hay") {
		t.Fatalf("painted replace surface missing value %q:\n%s", "hay", got)
	}

	// Repaint after mutating the mounted TextField: the next frame must show
	// the new value (proving the TextField is the live paint source).
	find := FindReplaceFrameFindField(cw)
	if find == nil {
		t.Fatal("find TextField not mounted in frame tree")
	}
	find.SetValue("updated-query")
	cw.Render(surf, ctx)
	got = plainAll(surf)
	if !strings.Contains(got, "updated-query") {
		t.Fatalf("repainted find surface missing updated value %q:\n%s", "updated-query", got)
	}
	if strings.Contains(got, "needle") {
		t.Fatalf("repainted find surface still shows stale value %q:\n%s", "needle", got)
	}
}

// findRows paints the window at width and returns its rows.
func findRows(spec FindReplaceFrameSpec, width int) (*ComponentWidget, []string) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	spec.Width = width
	cw := BuildFindReplaceFrame(th, spec)
	w, h := cw.Measure(width, 24)
	surf := surface.NewSurface("find", w, h, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: th, Focused: true})
	return cw, strings.Split(strings.TrimRight(plainAll(surf), "\n"), "\n")
}

// Find has one row: the text, the filters, the count and the steps. Replace
// adds a row with the same columns, so that the window grows down and nothing
// in it moves. A narrow pane puts the controls below their field.
func TestFindWindowRows(t *testing.T) {
	spec := FindReplaceFrameSpec{FindValue: "trimmed", ReplaceValue: "other", CanReplace: true, MatchCount: 7, CurrentIdx: 1}
	find, rows := findRows(spec, 90)
	if len(rows) != 3 || !inOrder(rows[1], "trimmed", "Aa", "ab", ".*", "->", "2 of 7", "↑", "↓") {
		t.Fatalf("Find:\n%s", strings.Join(rows, "\n"))
	}
	spec.ReplaceMode = true
	replace, both := findRows(spec, 90)
	if len(both) != 5 || both[1] != rows[1] || !inOrder(both[3], "other", "[ Replace ]", "[ Replace all ]") {
		t.Fatalf("Replace:\n%s", strings.Join(both, "\n"))
	}
	if a, _ := FindReplaceActionBounds(find, "find.next"); a.Empty() {
		t.Fatal("no Next")
	} else if b, _ := FindReplaceActionBounds(replace, "find.next"); a != b {
		t.Fatalf("Next moved from %+v to %+v", a, b)
	}

	_, narrow := findRows(spec, 50)
	if len(narrow) != 7 || !strings.Contains(narrow[1], "trimmed") || !inOrder(narrow[2], "Aa", "ab", ".*", "2 of 7", "↑", "↓") ||
		!strings.Contains(narrow[4], "other") || !inOrder(narrow[5], "[ Replace ]", "[ Replace all ]") {
		t.Fatalf("narrow:\n%s", strings.Join(narrow, "\n"))
	}
	for name, form := range map[string][]string{"find": rows, "replace": both, "narrow": narrow} {
		if !strings.HasPrefix(form[len(form)-1], "╰") {
			t.Fatalf("the last row of %s is not its border", name)
		}
	}
}

// A document that cannot change offers no Replace. A long message has a row of
// its own, and the steps wait for a match.
func TestFindWindowStates(t *testing.T) {
	cw, rows := findRows(FindReplaceFrameSpec{FindValue: "(", Error: "missing closing )", CurrentIdx: -1}, 90)
	if len(rows) != 4 || strings.Contains(rows[1], "->") || !strings.Contains(rows[2], "Not a valid pattern: missing closing )") {
		t.Fatalf("a bad pattern:\n%s", strings.Join(rows, "\n"))
	}
	if FindReplaceButtonEnabled(cw, "find.next") {
		t.Fatal("Next works without a match")
	}
	if _, rows := findRows(FindReplaceFrameSpec{FindValue: "x", CurrentIdx: -1}, 90); !strings.Contains(rows[1], "No results") {
		t.Fatalf("no match:\n%s", rows[1])
	}
	if _, rows := findRows(FindReplaceFrameSpec{CurrentIdx: -1}, 90); strings.Contains(rows[1], "No results") {
		t.Fatalf("an empty search has a result:\n%s", rows[1])
	}
}

// inOrder reports that row has the words one after the other.
func inOrder(row string, words ...string) bool {
	for _, word := range words {
		i := strings.Index(row, word)
		if i < 0 {
			return false
		}
		row = row[i+len(word):]
	}
	return true
}

// plainAll joins every row of the surface into one plain-text blob.
func plainAll(surf *surface.Surface) string {
	buf := surf.Buffer()
	var b strings.Builder
	for y := 0; y < surf.Height(); y++ {
		for x := 0; x < surf.Width(); x++ {
			c := buf.Get(x, y)
			if c.Char != 0 {
				b.WriteRune(c.Char)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}
