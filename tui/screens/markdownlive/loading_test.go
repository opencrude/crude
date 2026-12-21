package markdownlive

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
)

func TestLivePictureTideSizeAndLifetime(t *testing.T) {
	const src = "before $x^2$ after\n\n$$\nx^2\n$$\n\n```mermaid\nclassDiagram\nA <|-- B\n```\n\n![img](a.png)\n\nend"
	v, ed := testView(t, src, 62, 40)
	defer v.Close()
	msgs := make(chan tea.Msg, 16)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(fakePictures{graphics: true})
	ed.PlaceCaret(len(src), false)
	paint := func(frame int) *surface.CellBuffer {
		buf := surface.NewCellBuffer(62, 40)
		v.Paint(buf, 0, 0, ui.PaintContext{Focused: true, Frame: frame})
		return buf
	}
	first := paint(0)
	if !v.NeedsFrame() {
		t.Fatal("the pending pictures did not animate")
	}
	start := v.layouts[v.top.block]
	next := paint(1200)
	if v.layouts[v.top.block] != start {
		t.Fatal("the clock reflowed the document")
	}
	var sizes []int
	var changed int
	for y := range 40 {
		width := 0
		for x := range 62 {
			a, b := first.Get(x, y), next.Get(x, y)
			if a.Char != '▒' {
				continue
			}
			if b.Char != a.Char {
				t.Fatal("motion changed the loading footprint")
			}
			width++
			if a.FG != b.FG {
				changed++
			}
		}
		if width > 0 {
			sizes = append(sizes, width)
		}
	}
	if changed == 0 || len(sizes) < 11 || sizes[0] < 8 || sizes[3] < 40 {
		t.Fatalf("display, diagram and image footprints: %v, changes: %d", sizes, changed)
	}
	settle(t, v, msgs)
	last := paint(0)
	if v.NeedsFrame() {
		t.Fatal("the clock stayed active after completion")
	}
	for y := range 40 {
		if last.Get(v.pad+3, y).Attr&cell.AttrReverse != 0 && last.Get(v.pad, y).Char == 'e' {
			return
		}
	}
	t.Fatal("resolving pictures lost the caret after end")
}

func TestInlineWaitShowsReadableTextWithoutMotion(t *testing.T) {
	for _, syntax := range []Syntax{Markdown, Typst} {
		src := "Start\n\nUse $a^2$ and $b_i$ here."
		v, _ := testView(t, src, 60, 12)
		defer v.Close()
		msgs := make(chan tea.Msg, 8)
		v.pics.deliver = func(m tea.Msg) { msgs <- m }
		v.SetSyntax(syntax, "")
		v.SetPictures(fakePictures{graphics: true})
		for range 2 {
			got := strings.Join(screen(v), "\n")
			if !v.PicturesPending() || v.NeedsFrame() || strings.Contains(got, "▒") || !strings.Contains(got, "Use a^2 and b_i here.") {
				t.Fatalf("pending inline text: %q, animated=%v", got, v.NeedsFrame())
			}
		}
		settle(t, v, msgs)
		if v.PicturesPending() || strings.Contains(strings.Join(screen(v), "\n"), "a^2") {
			t.Fatal("the pending text never gave way to the drawing")
		}
	}
}

type slowDiagram struct{ fakePictures }

func (s slowDiagram) Mermaid(ctx context.Context, _ string, _, _ int) (*ui.Picture, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

const flow = "flowchart LR\nA[\"تهران 07\"] --> B{\"Clear sky?\"}\nB -->|Yes| C[\"צילום 12\"]\nB -->|No| D[\"انتظار 5 min\"]\nD --> B"

func TestLiveDiagramWaitsForRaster(t *testing.T) {
	for _, graphics := range []bool{false, true} {
		v, ed := testView(t, "```mermaid\n"+flow+"\n```\n\nafter", 90, 28)
		defer v.Close()
		v.pics.deliver = func(tea.Msg) {}
		v.SetPictures(slowDiagram{fakePictures{graphics: graphics}})
		check := func() {
			t.Helper()
			lines := strings.Join(screen(v), "\n")
			if !strings.Contains(lines, "Mermaid · Edit source") || !strings.Contains(lines, "▒▒▒▒") || strings.Contains(lines, "Clear sky?") || strings.Contains(lines, "flowchart LR") {
				t.Fatalf("expected the loading footprint only: %q", lines)
			}
		}
		check()
		pressAt(v, 40, 3)
		if _, at := ed.CaretOffsets(); at != len("```mermaid\n") || !strings.Contains(strings.Join(screen(v), "\n"), "flowchart LR") {
			t.Fatal("click did not open the source")
		}
		if !v.EndEdit() {
			t.Fatal("could not exit the source")
		}
		check()
	}
}
