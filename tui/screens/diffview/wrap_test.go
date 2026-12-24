package diffview

import (
	"slices"
	"strings"
	"testing"
)

// The rows of a wrapped line start after a space, never inside a word that
// fits, and together show every column once.
func TestWrapColumns(t *testing.T) {
	for _, test := range []struct {
		name, text string
		width      int
		want       []int32
	}{
		{"fits", "short", 10, []int32{0}},
		{"words", "one two three four", 9, []int32{0, 8, 14}},
		{"long word", "abcdefghijkl", 5, []int32{0, 5, 10}},
		{"indented word", "\tabcdefgh", 6, []int32{0, 6}},
		{"tab", "ab\tcd ef gh", 7, []int32{0, 7}},
		{"wide", "漢字漢字", 5, []int32{0, 4}},
	} {
		t.Run(test.name, func(t *testing.T) {
			source, err := PrepareSourceLinesContext(t.Context(), []string{test.text})
			if err != nil {
				t.Fatal(err)
			}
			if got := source.WrapColumns(nil, 1, test.width); !slices.Equal(got, test.want) {
				t.Fatalf("rows start at %v, want %v", got, test.want)
			}
		})
	}
	// Minified code wraps by its width alone.
	source, _ := PrepareSourceLinesContext(t.Context(), []string{strings.Repeat("a b ", 2000)})
	if got := source.WrapColumns(nil, 1, 40); len(got) != 200 || got[199] != 199*40 {
		t.Fatalf("%d rows", len(got))
	}
}
