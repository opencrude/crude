package markdownlive

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

func TestLiveFormatUndoAndSelection(t *testing.T) {
	for _, tc := range []struct{ id, src, want, visible string }{
		{"bold", "word", "**word**", "word"},
		{"italic", "word", "*word*", "word"},
		{"code", "word", "`word`", "word"},
		{"strike", "word", "~~word~~", "word"},
		{"heading", "## word", "### word", "word"},
		{"quote", "word", "> word", "▎ word"},
		{"link", "word", "[word](https://)", "https://"},
		{"bullet", "> word", "> - word", "• word"},
		{"number", "word", "1. word", "1. word"},
		{"task", "> - word", "> - [ ] word", "[ ] word"},
		{"block", "> - word", "> - ```\n>   word\n>   ```", "  word"},
		{"table", "word", "word\n\n| Column | Value |\n| --- | --- |\n|   |   |", "│ Column │ Value │"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			v, ed := testView(t, tc.src, 46, 16)
			ed.SelectOffsets(len(tc.src), len(tc.src)-4)
			v.FormatAction(ui.Action{ID: "markdown.format." + tc.id})
			if got := ed.Value(); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if rows := strings.Join(screen(v), "\n"); !strings.Contains(rows, tc.visible) {
				t.Fatalf("missing %q in %q", tc.visible, rows)
			}
			if tc.id == "link" || tc.id == "bold" {
				a, b := ed.CaretOffsets()
				if got := ed.Value()[min(a, b):max(a, b)]; got != tc.visible {
					t.Fatalf("selected %q", got)
				}
			}
			ed.Undo()
			if ed.Value() != tc.src {
				t.Fatalf("undo: %q", ed.Value())
			}
		})
	}
}

func TestLiveToggleBoldNested(t *testing.T) {
	v, ed := testView(t, "> - دیدار", 40, 12)
	ed.PlaceCaret(len("> - دی"), false)
	for _, want := range []string{"> - **دیدار**", "> - دیدار"} {
		v.HandleKey(tea.KeyPressMsg{Code: 'b', Mod: tea.ModAlt | tea.ModShift})
		if got := ed.Value(); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestLiveExpandNestedTable(t *testing.T) {
	const src = "> - | A | B |\n>   | :-- | --: |\n>   | foo\\|bar | سلام |\n>   | next | 2 |"
	v, ed := testView(t, src, 52, 15)
	ed.PlaceCaret(strings.Index(src, "foo"), false)
	for _, tc := range []struct{ id, want string }{
		{"column", "> - | A |   | B |\n>   | :-- | --- | --: |\n>   | foo\\|bar |   | سلام |\n>   | next |   | 2 |"},
		{"row", strings.Replace(src, "\n>   | next", "\n>   |   |   |\n>   | next", 1)},
	} {
		v.FormatAction(ui.Action{ID: formatPrefix + tc.id})
		if ed.Value() != tc.want {
			t.Fatalf("%s: %q", tc.id, ed.Value())
		}
		_, at := ed.CaretOffsets()
		if at != strings.Index(tc.want[strings.Index(tc.want, "foo"):], "|   |")+strings.Index(tc.want, "foo")+2 {
			t.Fatalf("wrong insertion point %d", at)
		}
		ed.Undo()
		if ed.Value() != src {
			t.Fatal("not a single edit")
		}
	}
}

func TestLiveTableAtFileStartHasActiveColumn(t *testing.T) {
	const src = "| A | B |\n| :-- | --: |"
	v, ed := testView(t, src, 46, 16)
	v.FormatAction(ui.Action{ID: formatPrefix + "column"})
	if ed.Value() != "| A |   | B |\n| :-- | --- | --: |" {
		t.Fatalf("insert at first column: %q", ed.Value())
	}
}

func TestFormattingFollowsSelectionAndProtectsCode(t *testing.T) {
	v, ed := testView(t, "__word__ here\n\n```\nplain\n```", 40, 12)
	bold := func() ui.Semantics {
		for _, b := range v.FormatButtons() {
			if b.Semantics().Label == "Bold" {
				return b.Semantics()
			}
		}
		t.Fatal("no Bold")
		return ui.Semantics{}
	}
	ed.PlaceCaret(4, false)
	if !bold().Selected {
		t.Fatal("bold not selected")
	}
	ed.PlaceCaret(10, false)
	if bold().Selected || bold().Disabled {
		t.Fatal("bold stale")
	}
	ed.PlaceCaret(21, false)
	if !bold().Disabled {
		t.Fatal("formatting is enabled in a code block")
	}
}
