package ui

import (
	"slices"
	"testing"
)

// The words below the title of an empty page never end with a line of one word.
func TestEmptyStateLinesAreEven(t *testing.T) {
	for _, c := range []struct {
		hint  string
		width int
		want  []string
	}{
		{"Agents save facts about this workspace here.", 80, []string{"Agents save facts about this workspace here."}},
		{"A skill teaches agents a task. Choose Browse to find one, or make your own.", 80, []string{"A skill teaches agents a task.", "Choose Browse to find one, or make your own."}},
		{"The files that agents and people changed show here with the time", 60, []string{"The files that agents and people", "changed show here with the time"}},
	} {
		if got := (EmptyState{Hint: c.hint}).hint(c.width, false); !slices.Equal(got, c.want) {
			t.Errorf("%d columns: %q", c.width, got)
		}
	}
}
