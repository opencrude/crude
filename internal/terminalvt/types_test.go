package terminalvt

import (
	"slices"
	"testing"
)

func TestProjectionLinesAreTheVisibleText(t *testing.T) {
	cell := func(text string, width uint8) Cell { return Cell{Text: text, Width: width} }
	p := Projection{Cells: [][]Cell{
		{cell("a", 1), cell("界", 2), cell("", 0), cell("", 1), cell("b", 1), cell(" ", 1), cell("", 1)},
		{cell(" ", 1), cell(" ", 1)},
		{},
	}}
	if got, want := p.Lines(), []string{"a界 b", "", ""}; !slices.Equal(got, want) {
		t.Fatalf("Lines() = %q, want %q", got, want)
	}
}
