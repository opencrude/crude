package commitnote

import (
	"strings"
	"testing"
	"time"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

func TestUnwrapJoinsOnlyLinesThatWereBrokenAtAWidth(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"hard wrapped": {
			"This paragraph was broken by an editor at a fixed width of\nsixty columns, and the second line goes on with the same\nsentence.\n\nA second one.",
			"This paragraph was broken by an editor at a fixed width of sixty columns, and the second line goes on with the same sentence.\n\nA second one.",
		},
		"list": {
			"- The first point is long enough to be broken at some width,\n- the second one stays a point of its own.\n1. A number too.",
			"- The first point is long enough to be broken at some width,\n- the second one stays a point of its own.\n1. A number too.",
		},
		"short lines":  {"One.\nTwo.", "One.\nTwo."},
		"early end":    {"Short.\nThis next line is much longer than the first line of the text.", "Short.\nThis next line is much longer than the first line of the text."},
		"indented":     {"The output of the command that failed on the server was this:\n    go: no such file\n    exit 1", "The output of the command that failed on the server was this:\n    go: no such file\n    exit 1"},
		"empty":        {"", ""},
		"only a blank": {"\n", "\n"},
	} {
		if got := unwrap(tc.body); got != tc.want {
			t.Errorf("%s:\n%q\nwant\n%q", name, got, tc.want)
		}
	}
}

// The facts stay over the message, and the owner that shows the subject itself
// gets a note without it.
func TestNoteNamesTheCommit(t *testing.T) {
	tokens := ui.NewTokenSet(theme.DefaultDark())
	note := New("note", tokens)
	note.Show(Commit{
		Summary: gitrepo.CommitSummary{Hash: "abc1234", ShortHash: "abc1234", Subject: "Fix it", Author: "Ada", When: time.Date(2026, 1, 2, 3, 4, 0, 0, time.Local)},
		Message: "Fix it\n\nThe body.", Email: "ada@example.test", Committer: "Bo", Committed: time.Date(2026, 1, 3, 3, 4, 0, 0, time.Local),
	})
	note.SetRefs([]string{"main", "origin/main"})
	paint := func() string {
		note.Layout(ui.LayoutContext{}, ui.Rect{W: 80, H: 12})
		buf := surface.NewCellBuffer(80, 12)
		note.Paint(buf, 0, 0)
		var text strings.Builder
		for y := range 12 {
			for x := range 80 {
				if char := buf.Get(x, y).Char; char != 0 {
					text.WriteRune(char)
				}
			}
			text.WriteByte('\n')
		}
		return text.String()
	}
	text := paint()
	for _, want := range []string{"Fix it", "abc1234", "Ada <ada@example.test>", "Jan 2, 2026 03:04", "Committed by Bo", "On main, origin/main"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if got := note.Reader().TextArea().Value(); got != "The body." {
		t.Errorf("message = %q", got)
	}
	rows := note.Rows(80)
	note.SetSubject(false)
	if text = paint(); strings.Contains(text, "Fix it") || strings.Contains(text, "abc1234") || note.Rows(80) != rows-1 {
		t.Errorf("the subject shows twice:\n%s", text)
	}
}
