package connectionpopover

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestConnectionPopoverNativeLayoutThemeAndReading(t *testing.T) {
	for _, th := range []*theme.Theme{theme.DefaultDark(), theme.DefaultLight()} {
		for _, size := range []ui.Size{{W: 58, H: 18}, {W: 30, H: 14}, {W: 22, H: 8}} {
			p := Projection{Connection: "Development", State: "Slow", StateRole: ui.ColorWarning, Detail: "Transport    QUIC\nRound trip   520 ms\n\n" + strings.Repeat("Readable complete evidence. ", 20) + "final observation"}
			s := New(th, p)
			widget := ui.NewWindowFrameWidget(th, "test/frame", ui.FramePopover, "Connection to core", s, nil, false, size.W, size.H)
			host := widget.Host()
			host.Resize(size.W, size.H)
			host.Layout()
			buf := surface.NewCellBuffer(size.W, size.H)
			host.Paint(buf)
			if buf.Get(3, 1).Char != 'C' {
				t.Fatal("details do not start directly below the title")
			}
			wantDetail := "Connection   Development\nState        Slow\n" + p.Detail
			for _, c := range s.Children() {
				b := c.(interface{ Bounds() ui.Rect }).Bounds()
				if b.X < 0 || b.Y < 0 || b.X+b.W > s.Bounds().W || b.Y+b.H > s.Bounds().H {
					t.Fatalf("child exceeds parent: %+v in %+v", b, s.Bounds())
				}
			}
			if b := s.detail.Bounds(); b.Y+b.H > s.actions.Bounds().Y {
				t.Fatal("reader overlaps pinned actions")
			}
			host.Focus(DetailID)
			host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
			// Use ordinary page navigation to reach the complete evidence even in
			// the constrained frame; never replace the body with truncated text.
			for range 20 {
				host.Handle(tea.KeyPressMsg{Code: tea.KeyPgDown})
			}
			host.Paint(buf)
			if s.detail.ScrollOffset() == 0 || s.detail.Value() != wantDetail {
				t.Fatal("long detail is not scrollable/complete")
			}
			var text strings.Builder
			for y := range size.H {
				for x := range size.W {
					c := buf.Get(x, y)
					if c.Width > 0 && c.Char != 0 {
						text.WriteRune(c.Char)
					}
				}
			}
			if !strings.Contains(text.String(), "observation") {
				t.Fatal("last evidence is not reachable in rendered output")
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
			if host.Focused() != ActionsID {
				t.Fatal("Tab did not reach actions")
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyUp})
			if host.Focused() != DetailID {
				t.Fatal("actions cannot return to the reader")
			}
			host.Handle(tea.KeyPressMsg{Code: 'x', Text: "x"})
			if s.detail.Value() != wantDetail {
				t.Fatal("reading changed the evidence")
			}
		}
	}
}

func TestConnectionPopoverActionsAndLiveRefresh(t *testing.T) {
	s := New(theme.DefaultDark(), Projection{Connection: "Local", State: "Connected", StateRole: ui.ColorSuccess, Detail: "Ready"})
	host := ui.NewHost(theme.DefaultDark(), s)
	host.Resize(50, 12)
	host.Layout()
	host.Focus(DetailID)
	if s.SetProjection(s.projection) {
		t.Fatal("unchanged projection invalidates reading")
	}
	s.SetProjection(Projection{Connection: "Local", State: "Unavailable", StateRole: ui.ColorError, Detail: "The core link was interrupted."})
	if s.detail.CursorFlat() != 0 {
		t.Fatal("refresh moved the reading cursor")
	}
	for _, action := range []string{"close", "connections", ActionReportBug} {
		res := s.HandleAction(ui.EventContext{}, ui.Action{ID: action})
		msg, ok := res.Cmd().(ActionMsg)
		if !ok || msg.Screen != s || msg.Action != action {
			t.Fatalf("wrong action: %+v", msg)
		}
	}
}

func paintedRows(host *ui.Host, w, h int) []string {
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	rows := make([]string, h)
	for y := range h {
		var row strings.Builder
		for x := range w {
			if c := buf.Get(x, y); c.Width > 0 && c.Char != 0 {
				row.WriteRune(c.Char)
			}
		}
		rows[y] = row.String()
	}
	return rows
}

// The update button sits at the bottom left, on the row of the other
// buttons. Tab reaches it between the reader and the other buttons, Enter
// runs its step, and a step in progress shows its name but runs nothing.
func TestConnectionPopoverUpdateButton(t *testing.T) {
	th := theme.DefaultDark()
	p := Projection{Connection: "Local", State: "Connected", StateRole: ui.ColorSuccess, Detail: "Updates: v9.9.9 is installed. Restart Crude to use it.",
		UpdateLabel: "Restart to update", UpdateAction: "core.update.restart", UpdateEnabled: true}
	s := New(th, p)
	host := ui.NewHost(th, s)
	host.Resize(60, 12)
	host.Layout()
	rows := paintedRows(host, 60, 12)
	found := false
	for _, row := range rows {
		update, connections := strings.Index(row, "Restart to update"), strings.Index(row, "Connections")
		if update >= 0 && connections > update {
			found = true
		}
	}
	if !found {
		t.Fatalf("the update button is not left of Connections on one row:\n%s", strings.Join(rows, "\n"))
	}
	host.Focus(DetailID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	if host.Focused() != ActionsID || s.actions.FocusedAction() != "core.update.restart" {
		t.Fatalf("Tab from the reader went to %q, not the update button", host.Focused())
	}
	res := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if res.Cmd == nil {
		t.Fatal("Enter on the update button did nothing")
	}
	if msg, ok := res.Cmd().(ActionMsg); !ok || msg.Action != "core.update.restart" || msg.Screen != s {
		t.Fatalf("Enter sent %+v", msg)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	if host.Focused() != ActionsID || s.actions.FocusedAction() != "connections" {
		t.Fatalf("Tab from the update button went to %q", host.Focused())
	}

	s.SetProjection(Projection{Connection: "Local", State: "Connected", StateRole: ui.ColorSuccess, Detail: "Updates: Downloading v9.9.9…",
		UpdateLabel: "Downloading…", UpdateAction: "update.busy"})
	host.MarkLayout()
	host.Layout()
	if res := s.HandleAction(ui.EventContext{}, ui.Action{ID: "update.busy"}); res.Cmd != nil {
		t.Fatal("a step in progress ran an action")
	}
	if !strings.Contains(strings.Join(paintedRows(host, 60, 12), "\n"), "Downloading…") {
		t.Fatal("the step in progress is not shown on the button")
	}

	s.SetProjection(Projection{Connection: "Local", State: "Connected", StateRole: ui.ColorSuccess, Detail: "Ready"})
	host.MarkLayout()
	host.Layout()
	host.Focus(DetailID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	if host.Focused() != ActionsID {
		t.Fatalf("a hidden update button kept the focus: %q", host.Focused())
	}
	if rows := strings.Join(paintedRows(host, 60, 12), "\n"); strings.Contains(rows, "Downloading") {
		t.Fatalf("a hidden update button is still painted:\n%s", rows)
	}
}

// Every action remains inside the frame and reachable while constrained.
// Replacing the update state preserves focus and a theme change recolors it.
func TestUpdateActionsRemainUsableAcrossSizeAndThemeChanges(t *testing.T) {
	for _, th := range []*theme.Theme{theme.DefaultDark(), theme.DefaultLight()} {
		p := Projection{Connection: "Local", State: "Connected", StateRole: ui.ColorSuccess, Detail: "Update ready. Restart to use v9.9.9.",
			UpdateLabel: "Restart to update", UpdateAction: "core.update.restart", UpdateEnabled: true}
		s := New(th, p)
		host := ui.NewHost(th, s)
		for _, width := range []int{52, 30, 20, 52} {
			host.Resize(width, 10)
			host.Layout()
			for _, action := range []string{"core.update.restart", "connections", ActionReportBug} {
				r, ok := s.actions.ButtonBounds(action)
				if !ok || r.Empty() || r.X < 0 || r.X+r.W > width {
					t.Fatalf("width %d lost action %s: %+v", width, action, r)
				}
				result := host.Handle(tea.MouseClickMsg{X: r.X, Y: s.actions.Bounds().Y + r.Y, Button: tea.MouseLeft})
				if result.Cmd == nil || result.Cmd().(ActionMsg).Action != action {
					t.Fatalf("width %d cannot click %s", width, action)
				}
				host.Handle(tea.MouseReleaseMsg{X: r.X, Y: s.actions.Bounds().Y + r.Y, Button: tea.MouseLeft})
			}
		}
		host.Focus(DetailID)
		host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
		p.UpdateLabel, p.UpdateAction = "Install v9.9.9", "core.update.install"
		s.SetProjection(p)
		host.MarkLayout()
		host.Layout()
		if s.actions.FocusedAction() != p.UpdateAction {
			t.Fatal("replacing the update state moved focus to another action")
		}
		host.SetTheme(theme.DefaultLight())
		buf := surface.NewCellBuffer(52, 10)
		host.Paint(buf)
		r, _ := s.actions.ButtonBounds(p.UpdateAction)
		// An unfocused primary button uses the new accent on the popup fill.
		host.Focus(DetailID)
		host.Paint(buf)
		tokens := ui.NewTokenSet(theme.DefaultLight())
		c := buf.Get(r.X+2, s.actions.Bounds().Y+r.Y) // the first letter in the brackets
		if !c.FG.Equal(tokens.Color(ui.ColorAccent)) || !c.BG.Equal(tokens.Color(ui.ColorPopupBg)) {
			t.Fatal("the update button kept the previous theme")
		}
	}
}

// A release build has an update button that a development build does not have.
// Its card used to keep the width of a development build, so the buttons moved
// to a second row.
func TestButtonsStayOnOneRowWithEveryUpdateStep(t *testing.T) {
	for _, nerd := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		for _, update := range []string{"", "Check for updates", "Restart to update", "Install v0.10.12", "Show running work", "Downloading…"} {
			for _, runOn := range []string{"", "This browser"} {
				s := New(th, Projection{Connection: "Local", State: "Connected", Detail: "Transport    Local IPC", UpdateLabel: update, UpdateAction: "update", UpdateEnabled: true, RunOn: runOn})
				size := s.PreferredSize(158, 40)
				host := ui.NewHost(th, s)
				host.Resize(size.W-6, size.H-2)
				host.Layout()
				first, _ := s.actions.ButtonBounds("connections")
				for _, action := range []string{"update", ActionRunOn, ActionReportBug} {
					if r, ok := s.actions.ButtonBounds(action); ok && r.Y != first.Y {
						t.Errorf("nerd %v, %q, %q: %s is on row %d, Connections on row %d of a %d column card", nerd, update, runOn, action, r.Y, first.Y, size.W)
					}
				}
				if small := s.PreferredSize(40, 40); small.W != 40 {
					t.Errorf("the card is %d columns wide in 40", small.W)
				}
			}
		}
	}
}

func TestConnectionPopoverColorsOnlyTheLiveStateValue(t *testing.T) {
	for _, th := range []*theme.Theme{theme.DefaultDark(), theme.DefaultLight()} {
		p := Projection{Connection: "Développement", Detail: "Transport    QUIC"}
		s := New(th, p)
		host := ui.NewHost(th, s)
		host.Resize(50, 12)
		tokens := ui.NewTokenSet(th)
		for _, tc := range []struct {
			state string
			role  ui.SemanticColor
		}{
			{"Connected", ui.ColorSuccess}, {"Slow", ui.ColorWarning}, {"Connecting", ui.ColorAccent},
			{"Reconnecting", ui.ColorWarning}, {"Unavailable", ui.ColorError}, {"Connected", ui.ColorSuccess},
		} {
			p.State, p.StateRole = tc.state, tc.role
			s.SetProjection(p)
			host.MarkPaint()
			buf := surface.NewCellBuffer(50, 12)
			host.Paint(buf)
			for i, r := range tc.state {
				c := buf.Get(13+i, 1)
				if c.Char != r || !c.FG.Equal(tokens.Color(tc.role)) {
					t.Fatalf("%q is not painted with its live state color at column %d: %+v", tc.state, 13+i, c)
				}
			}
			if buf.Get(0, 0).FG.Equal(tokens.Color(tc.role)) || buf.Get(0, 1).FG.Equal(tokens.Color(tc.role)) || buf.Get(0, 2).FG.Equal(tokens.Color(tc.role)) {
				t.Fatalf("%q colored other details", tc.state)
			}
		}
	}
}

// The popover closes when the pointer leaves it, so its footer offers Report
// a bug instead of Close. A Nerd Font adds the bug mark to the same button.
func TestConnectionPopoverOffersReportABugInsteadOfClose(t *testing.T) {
	for _, nerd := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		s := New(th, Projection{Connection: "Local", State: "Connected", StateRole: ui.ColorSuccess, Detail: "Ready"})
		host := ui.NewHost(th, s)
		host.Resize(58, 12)
		host.Layout()
		rows := strings.Join(paintedRows(host, 58, 12), "\n")
		want := "Report a bug"
		if nerd {
			want = ui.BugIcon.Prefix(true, "Report a bug")
		}
		if !strings.Contains(rows, want) || strings.Contains(rows, "Close") {
			t.Fatalf("nerd=%v footer does not offer %q instead of Close:\n%s", nerd, want, rows)
		}
		if res := host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}); res.Cmd == nil || res.Cmd().(ActionMsg).Action != "close" {
			t.Fatal("Esc no longer closes the popover")
		}
	}
}
