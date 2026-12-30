package ui

import (
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/wm"
)

func TestBuildTextPromptFrame_PaintFillsSurface(t *testing.T) {
	th := theme.DefaultDark()
	st := NewTextPromptState(TextPromptNewFile, "New file", "Create in /tmp", "")
	cw := BuildTextPromptFrame(th, st)
	w, h := cw.Measure(80, 24)
	if w < 40 || h < 5 {
		t.Fatalf("unexpected measure %dx%d", w, h)
	}
	surf := surface.NewSurface("prompt", w, h, cell.TransparentBlank())
	ctx := &wm.RenderContext{Theme: th, Focused: true}
	cw.Render(surf, ctx)
	// The title is the first line of the dialog, below a blank row.
	if text := rowText(surf.Buffer(), 0) + "|" + rowText(surf.Buffer(), 1); !strings.HasPrefix(strings.TrimLeft(text, windowEdges), "|") || !strings.Contains(text, st.Title) {
		t.Fatalf("title row = %q", text)
	}
}
