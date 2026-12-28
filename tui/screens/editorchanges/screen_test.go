package editorchanges

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/text/textdiff"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func painted(host *ui.Host, w, h int) string {
	host.Resize(w, h)
	host.Layout()
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	var out strings.Builder
	for y := range h {
		for x := range w {
			out.WriteString(string(max(' ', buf.Get(x, y).Char)))
		}
		out.WriteByte('\n')
	}
	return out.String()
}

// The change shows with its own line numbers, says where the last line has no
// newline, and a long line can be read to its end.
func TestScreenShowsTheChangeInTheSharedDocument(t *testing.T) {
	th := theme.DefaultDark()
	screen := New(ui.NewTokenSet(th), "main.txt", textdiff.Hunk{
		OldStart: 1204, NewStart: 1206,
		OldLines: []string{"old\n", "gone"}, NewLines: []string{"new " + strings.Repeat("wide ", 30) + "THE-END\n"},
	})
	host := ui.NewHost(th, screen)
	text := painted(host, 80, 12)
	for _, want := range []string{"main.txt", "+1 −2", "1205", "1206", "1207", "old", "gone  no newline at the end", "Next change"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the change does not show %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "[ Open ]") || strings.Contains(text, "unchanged") {
		t.Fatalf("an excerpt offers actions that it does not have:\n%s", text)
	}
	host.Focus(DocumentID)
	for range 40 {
		host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	}
	if text := painted(host, 80, 12); !strings.Contains(text, "THE-END") {
		t.Fatalf("the end of the long line cannot be reached:\n%s", text)
	}
	result := screen.HandleAction(ui.EventContext{}, ui.Action{ID: "changes.next"})
	if !result.Handled || result.Cmd == nil {
		t.Fatal("next change action was not routed")
	}
}
