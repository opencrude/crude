package operationissue

import (
	tea "charm.land/bubbletea/v2"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"fmt"
	"strings"
	"testing"
)

func issueBufferText(buf *surface.CellBuffer) string {
	var s strings.Builder
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			c := buf.Get(x, y)
			if c.Width > 0 {
				if c.Char == 0 {
					s.WriteByte(' ')
				} else {
					s.WriteRune(c.Char)
				}
			}
		}
		s.WriteByte('\n')
	}
	return s.String()
}

func TestDetailOnlyFailureNeverShowsAnEmptyDialog(t *testing.T) {
	for _, width := range []int{28, 72} {
		s := New(theme.DefaultDark(), statuscenter.OperationIssue{Title: "The agent cannot be deleted", Detail: "session_clear_failed: technical diagnostic"}, "", nil)
		host := ui.NewHost(theme.DefaultDark(), s)
		host.Resize(width, 6)
		host.Layout()
		host.Focus(ActionsID)
		paint := func() string {
			buf := surface.NewCellBuffer(width, 6)
			host.Paint(buf)
			return issueBufferText(buf)
		}
		if text := paint(); !strings.Contains(text, "Select Details") || strings.Contains(text, "session_clear_failed") {
			t.Fatalf("width %d: blank or unsafe body:\n%s", width, text)
		}
		host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
		host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
		if text := paint(); !strings.Contains(text, "session_clear_failed") || strings.Contains(text, "Select Details") {
			t.Fatalf("width %d: missing diagnostic:\n%s", width, text)
		}
		host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
		if text := paint(); !strings.Contains(text, "Select Details") || strings.Contains(text, "session_clear_failed") {
			t.Fatalf("width %d: collapsed into empty body:\n%s", width, text)
		}
	}
}

func TestRecoveryScreenPaintInteractionAndCompleteEvidence(t *testing.T) {
	for _, width := range []int{28, 72} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			issue := statuscenter.OperationIssue{Title: "Session unavailable", Summary: "Crude remains usable while this session needs repair.", Detail: strings.Repeat("Exact diagnostic line.\n", 24) + "Final retained evidence.", Guidance: "Choose a valid account, then retry explicitly.", Target: statuscenter.RepairAccounts}
			s := New(theme.DefaultDark(), issue, "Review accounts", nil)
			host := ui.NewHost(theme.DefaultDark(), s)
			host.Resize(width, 10)
			host.Layout()
			host.Focus(ActionsID)
			buf := surface.NewCellBuffer(width, 10)
			host.Paint(buf)
			text := issueBufferText(buf)
			if !strings.Contains(text, "Crude remains") || !strings.Contains(text, "Close") ||
				!strings.Contains(text, "Choose a valid") || !strings.Contains(text, "Details") ||
				strings.Contains(text, "Exact diagnostic") {
				t.Fatal(text)
			}
			result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
			if result.Cmd == nil || result.Cmd().(ActionMsg).Action != "close" {
				t.Fatal("Close is not the default action")
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
			result = host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
			if result.Cmd == nil || result.Cmd().(ActionMsg).Action != "repair" {
				t.Fatal("keyboard repair is not actionable")
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
			host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
			host.Layout()
			host.Focus(DetailID)
			host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
			buf.Clear()
			host.Paint(buf)
			if !strings.Contains(issueBufferText(buf), "Final retained") {
				t.Fatal("long diagnostic was truncated rather than scrollable")
			}
			if s.reader.TextArea().Value() != strings.Join([]string{issue.Summary, issue.Guidance, issue.Detail}, "\n\n") {
				t.Fatal("scroll changed original evidence")
			}
		})
	}
}
