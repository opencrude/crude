package notebookview

import (
	"context"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/text/nbformat"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/theme"
	"crude/tui/ui"
)

func BenchmarkMarkdownOutputResize(b *testing.B) {
	for _, count := range []int{4, 2000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			var body strings.Builder
			for i := range count {
				fmt.Fprintf(&body, "- ReportID%04d **release** with `%04d` and parser 検索\n", i, i)
			}
			out := &nbformat.Output{Type: nbformat.OutputDisplayData}
			out.Data.SetText(mimeMarkdown, body.String())
			s := &Screen{tokens: ui.NewTokenSet(theme.DefaultDark()), contentW: 127}
			old := s.renderOutput(out, nil, 20)
			widths := [...]int{110, 83, 41, 138, 121}
			i := 0
			b.ReportAllocs()
			for b.Loop() {
				s.contentW = widths[i%len(widths)]
				i++
				old = s.renderOutput(out, old, 20)
				if len(old.rows) < count || !strings.Contains(old.rows[len(old.rows)-1].line.PlainText(), "検索") {
					b.Fatalf("incomplete Markdown at width %d", s.contentW)
				}
			}
		})
	}
}

// attachmentNotebook is a notebook with one Markdown cell that shows an
// attached PNG image.
func attachmentNotebook(source, png string) string {
	return `{
 "nbformat": 4, "nbformat_minor": 5, "metadata": {},
 "cells": [{"cell_type": "markdown", "id": "m0", "metadata": {},
  "attachments": {"plot one.png": {"image/png": "` + png + `"}},
  "source": "` + source + `"}]
}
`
}

func TestMarkdownAttachmentIsDrawn(t *testing.T) {
	hs := newHarness(t, 80, 30)
	pictures := &fakePictures{}
	hs.s.SetPictures(pictures)
	png := base64.StdEncoding.EncodeToString([]byte("attached png"))
	hs.open(attachmentNotebook(`Before\n\n![plot](attachment:plot%20one.png)\n\nAfter`, png))
	hs.pump(func() bool { return hs.s.mediaGen > 0 })
	rows := hs.paint()
	if !containsRow(rows, "▀▀▀▀▀▀") || !containsRow(rows, "Before") || !containsRow(rows, "After") {
		t.Fatalf("the attachment is not drawn:\n%s", joinRows(rows))
	}
	pictures.mu.Lock()
	defer pictures.mu.Unlock()
	if len(pictures.seen) != 1 || pictures.seen[0] != "data:image/png;base64,"+png {
		t.Fatalf("pictures asked = %q", pictures.seen)
	}
}

func TestMissingAttachmentIsNotFetched(t *testing.T) {
	hs := newHarness(t, 80, 30)
	pictures := &fakePictures{}
	hs.s.SetPictures(pictures)
	hs.open(attachmentNotebook(`![other](attachment:other.png) ![web](https://example.com/a.png)`, "AAAA"))
	hs.drain(50 * time.Millisecond)
	found := false
	for y, line := range hs.paint() {
		if before, _, ok := strings.Cut(line, "web"); ok {
			found = true
			action := hs.s.click(rendering.VisibleWidth(before)+1, y).Action
			if action == nil || action.ID != ui.WebLinkActionID || action.Payload != "https://example.com/a.png" {
				t.Errorf("missing image lost its explicit destination: %+v", action)
			}
		}
	}
	if !found {
		t.Fatal("external image has no alternative text")
	}
	pictures.mu.Lock()
	defer pictures.mu.Unlock()
	if len(pictures.seen) != 0 {
		t.Fatalf("pictures asked = %q", pictures.seen)
	}
}

func TestNotebookFormulaPunctuationAndCode(t *testing.T) {
	hs := newHarness(t, 96, 34)
	hs.open(notebook(testCell{typ: "markdown", source: `Each hill has a center $(a_i,b_i)$ and height \(h_i\). $5 or $10 for $r_i$.

\[
\frac{1}{2}
\]

` + "`$x$` and `go run ./main.go`\n\n```python\nprint('$x$')\n```"},
		testCell{typ: "code", source: "show()", outputs: []map[string]any{
			{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{"text/markdown": `Pair: $(a_i,b_i)$`}},
		}}))
	rows := hs.paint()
	for _, want := range []string{"center (aᵢ, bᵢ) and height hᵢ.", "$5 or $10 for rᵢ", "Pair: (aᵢ, bᵢ)", "$x$ and go run ./main.go", "print('$x$')", "python"} {
		if !containsRow(rows, want) {
			t.Errorf("missing %q:\n%s", want, joinRows(rows))
		}
	}
	if containsRow(rows, `\,`) || containsRow(rows, `\frac`) {
		t.Fatal("formula passed through Markdown escaping")
	}
}

type formulaPictures struct {
	markdownlive.Pictures
	requests chan string
}

func (*formulaPictures) Graphics() ui.ImageGraphics {
	return ui.ImageGraphics{Protocol: tea.ImageKitty, CellWidth: 10, CellHeight: 20}
}

func (p *formulaPictures) Image(_ context.Context, dest string, _, _ int) (*ui.Picture, error) {
	p.requests <- "unexpected file: " + dest
	return nil, nil
}

func (p *formulaPictures) Math(_ context.Context, tex string, display bool, _, _ int) (*ui.Picture, int, error) {
	mode := "inline:"
	if display {
		mode = "display:"
	}
	p.requests <- mode + strings.TrimSpace(tex)
	pic, _ := (&kittyPictures{}).Picture(rendering.MarkdownImage{}, 4)
	return pic, 1, nil
}

func (p *formulaPictures) Typst(_ context.Context, source, _ string, _ bool, _, _ int) (*ui.Picture, int, error) {
	p.requests <- "typst:" + source
	pic, _ := (&kittyPictures{}).Picture(rendering.MarkdownImage{}, 4)
	return pic, 1, nil
}

func TestNotebookNativeMathAndAttachments(t *testing.T) {
	hs := newHarness(t, 90, 50)
	p := &formulaPictures{requests: make(chan string, 16)}
	hs.s.SetImageGraphics(tea.ImageKitty, 10, 20)
	hs.s.SetMarkdownPictures(p, "", false)
	hs.open(notebook(testCell{typ: "markdown", source: `Center $(a_i,b_i)$.

\[x^2\]

![local](secret.png)

` + "```typst\n$ x + y $\n```"}, testCell{typ: "code", source: "show()", outputs: []map[string]any{
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{"text/latex": `$\sqrt{2}$`}},
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{"text/typst": `$ z $`}},
	}}))
	if !hs.s.NeedsFrame() {
		t.Fatal("no loading animation while formulas are pending")
	}
	// Inline math keeps its text while it renders. The last animated block
	// can finish first, so observe the actual placements as well.
	hs.pump(func() bool { return !hs.s.NeedsFrame() && len(hs.s.AppendImagePlacements(nil)) == 5 })
	want := map[string]bool{"inline:(a_i,b_i)": true, "display:x^2": true, "typst:$ x + y $": true, `display:\sqrt{2}`: true, "typst:$ z $": true}
	for len(p.requests) > 0 {
		req := <-p.requests
		if !want[req] {
			t.Errorf("unexpected request %q", req)
		}
		delete(want, req)
	}
	if len(want) > 0 || len(hs.s.AppendImagePlacements(nil)) != 5 {
		t.Fatalf("missing formulas: %v, native placements: %d", want, len(hs.s.placed))
	}
	gen := hs.s.markdownGen
	hs.s.SetMarkdownPictures(nil, "", false)
	hs.layout()
	if len(hs.s.placed) != 0 || !containsRow(hs.paint(), "Center (aᵢ, bᵢ)") {
		t.Fatalf("stale graphics after switching to text:\n%s", joinRows(hs.paint()))
	}
	hs.s.Apply(markdownReadyMsg{id: hs.s.ID(), gen: gen})
	if hs.s.NeedsLayout() {
		t.Fatal("stale picture completion invalidated the new layout")
	}
}

func TestNotebookLinksUsePaintedColumns(t *testing.T) {
	hs := newHarness(t, 84, 16)
	hs.open(notebook(testCell{typ: "markdown", source: "קראו כאן [main.go](main.go:12) עכשיו.\n\nRTL/LTR and Kitty/Sixel"}))
	for row, text := range hs.paint() {
		if before, _, ok := strings.Cut(text, "main.go"); ok {
			x := rendering.VisibleWidth(before)
			act := hs.s.click(x+2, row).Action
			want := filepath.ToSlash(filepath.Join(filepath.Dir(hs.path), "main.go:12"))
			if act == nil || act.ID != ui.FileLinkActionID || act.Payload != want {
				t.Fatalf("click at %d,%d = %+v want %q; row %q", x+2, row, act, want, text)
			}
			return
		}
	}
	t.Fatal("no file label")
}

func TestMarkdownCellMath(t *testing.T) {
	hs := newHarness(t, 80, 30)
	hs.open(notebook(testCell{typ: "markdown",
		source: "The area is $\\pi r^2$ and it costs $5 or $6.\n\n$$\n\\frac{a+b}{2}\n$$\n\nKeep $\\nosuch$."}))
	rows := hs.paint()
	for _, want := range []string{"The area is πr² and it costs $5 or $6.", "a + b", "─────", "Keep $\\nosuch$."} {
		if !containsRow(rows, want) {
			t.Fatalf("no %q:\n%s", want, joinRows(rows))
		}
	}
	// The display formula is centered in the cell.
	for _, row := range rows {
		if strings.Contains(row, "─────") && strings.Index(row, "─") < 20 {
			t.Fatalf("display math is not centered: %q", row)
		}
	}
	// Editing shows the source.
	hs.key("enter")
	if !containsRow(hs.paint(), "$\\pi r^2$") {
		t.Fatalf("the editor does not show the source:\n%s", joinRows(hs.paint()))
	}
}

func TestLaTeXOutputIsConverted(t *testing.T) {
	hs := newHarness(t, 80, 30)
	hs.open(notebook(testCell{typ: "code", source: "sympy", count: 1, outputs: []map[string]any{
		{"output_type": "execute_result", "execution_count": 1, "metadata": map[string]any{}, "data": map[string]any{
			"text/latex": "$\\displaystyle \\sqrt{x^{2} + 1}$", "text/plain": "sqrt(x**2 + 1)"}}}},
		testCell{typ: "code", source: "bad", count: 2, outputs: []map[string]any{
			{"output_type": "execute_result", "execution_count": 2, "metadata": map[string]any{}, "data": map[string]any{
				"text/latex": "$\\weird{x}$"}}}},
	))
	rows := hs.paint()
	if !containsRow(rows, "√(x² + 1)") || containsRow(rows, "sqrt(x**2") {
		t.Fatalf("the LaTeX is not converted:\n%s", joinRows(rows))
	}
	if !containsRow(rows, "$\\weird{x}$") || !containsRow(rows, "Crude cannot show this LaTeX output.") {
		t.Fatalf("unreadable LaTeX does not keep its source:\n%s", joinRows(rows))
	}
}
