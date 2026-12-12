package notebookview

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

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
	pictures.mu.Lock()
	defer pictures.mu.Unlock()
	if len(pictures.seen) != 0 {
		t.Fatalf("pictures asked = %q", pictures.seen)
	}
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
