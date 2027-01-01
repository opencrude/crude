package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
)

func TestActionBarRoutesOnlyFocusedAndHitButtons(t *testing.T) {
	bar := NewActionBar("actions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{ID: "primary", Label: "Primary", Action: "primary", Enabled: false},
		ActionBarButton{ID: "cancel", Label: "Cancel", Action: "cancel", Enabled: true},
	)
	host := NewHost(theme.DefaultDark(), bar)
	host.Resize(40, 1)
	host.Layout()
	host.Focus(bar.ID())
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Action != nil || result.Cmd != nil {
		t.Fatalf("disabled focused button activated another button: %#v", result)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if result.Action == nil || result.Action.ID != "cancel" {
		t.Fatalf("focused cancel result=%#v", result)
	}

	result = host.Handle(tea.MouseClickMsg{X: 32, Y: 0, Button: tea.MouseLeft})
	if result.Action == nil || result.Action.ID != "cancel" {
		t.Fatalf("cancel click result=%#v", result)
	}
}

func TestDockedActionBarConstrainedHeightNeverPaintsBelowParent(t *testing.T) {
	bar := NewDockedActionBar("actions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{Label: "Submit", Action: "submit", Enabled: true})
	for height := 0; height <= 2; height++ {
		bar.Layout(LayoutContext{}, Rect{X: 2, Y: 2, W: 20, H: height})
		buf := surface.NewCellBuffer(24, 6)
		buf.Fill(cell.NewCell('#', cell.NoColor, cell.NoColor, 0))
		bar.Paint(buf, 0, 0, PaintContext{})
		for y := 2 + height; y < buf.Height(); y++ {
			for x := 0; x < buf.Width(); x++ {
				if buf.Get(x, y).Char != '#' {
					t.Fatalf("height %d painted below parent at %d,%d", height, x, y)
				}
			}
		}
	}
}

func TestActionBarSetSameLabelRetainsButtonBounds(t *testing.T) {
	bar := NewActionBar("actions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{Label: "Open Workspace", Action: "open", Enabled: true},
		ActionBarButton{Label: "Cancel", Action: "cancel", Enabled: true})
	bar.Layout(LayoutContext{}, Rect{X: 2, Y: 1, W: 42, H: 1})
	for frame := range 20 {
		if !bar.SetLabel("open", "Open Workspace") {
			t.Fatalf("frame %d did not find stable action", frame)
		}
		if bounds := bar.buttons[0].button.Bounds(); bounds.W == 0 || bounds.H == 0 {
			t.Fatalf("frame %d dropped button bounds: %+v", frame, bounds)
		}
	}
	if !bar.SetLabel("open", "Attach Files") || bar.buttons[0].button.Bounds().W == 0 {
		t.Fatal("changing a button label lost its hit bounds")
	}
}

func TestActionBarAlignStartPacksFromLeft(t *testing.T) {
	bar := NewActionBar("actions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{ID: "reset", Label: "Reset section", Action: "reset", Variant: VariantDanger, Enabled: true},
	)
	bar.SetAlignEnd(false)
	bar.Layout(LayoutContext{}, Rect{W: 40, H: 1})
	if bar.buttons[0].button.Bounds().X != 0 {
		t.Fatalf("start-aligned button x=%d want 0", bar.buttons[0].button.Bounds().X)
	}
}

func TestActionBarKeepsRelatedButtonsTogetherWhenWrapping(t *testing.T) {
	bar := NewActionBar("actions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{Label: "Setup", Action: "setup", Enabled: true},
		ActionBarButton{Label: "Servers", Action: "servers", Enabled: true, KeepWithNext: true},
		ActionBarButton{Label: "Limit", Action: "limit", Enabled: true},
	)
	bar.SetWrap(true)
	bar.SetAlignEnd(false)
	// A blank row keeps the fills of two rows apart. A short screen has no
	// room for it.
	for _, short := range []bool{false, true} {
		for _, width := range []int{24, 13} {
			ctx, step := LayoutContext{Short: short}, 2
			if short {
				step = 1
			}
			bar.Layout(ctx, Rect{W: width, H: bar.HeightAt(ctx, width, 40)})
			servers, _ := bar.ButtonBounds("servers")
			limit, _ := bar.ButtonBounds("limit")
			want := step
			if width == 13 {
				want = 2 * step
			}
			if servers.Empty() || servers.X != 0 || servers.Y != step || limit.Empty() || limit.Y != want {
				t.Fatalf("width %d, short %v: servers %+v, limit %+v", width, short, servers, limit)
			}
		}
	}
}

func TestActionBarReducesGapsBeforeTruncatingDecisions(t *testing.T) {
	bar := NewActionBar("decisions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{Label: "Accept left", Action: "left", Shortcut: "1", Enabled: true},
		ActionBarButton{Label: "Accept right", Action: "right", Shortcut: "2", Enabled: true},
		ActionBarButton{Label: "Accept both", Action: "both", Shortcut: "3", Enabled: true},
		ActionBarButton{Label: "Previous", Action: "previous", Shortcut: "p", Enabled: true},
		ActionBarButton{Label: "Next", Action: "next", Shortcut: "n", Enabled: true},
	)
	bar.SetAlignEnd(false)
	for _, width := range []int{72, 70, 66, 110} {
		bar.Layout(LayoutContext{}, Rect{W: width, H: 1})
		for _, button := range bar.buttons {
			bounds := button.button.Bounds()
			if bounds.W < len(button.title)+4 || bounds.X+bounds.W > width {
				t.Fatalf("width %d clipped %q to %+v", width, button.title, bounds)
			}
			result := bar.Handle(EventContext{LocalX: bounds.X + 1}, MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
			if result.Action == nil || result.Action.ID != button.action {
				t.Fatalf("width %d: click did not activate %s: %+v", width, button.action, result)
			}
		}
	}
}

func TestActionBarReconcileKeepsConstrainedCaptions(t *testing.T) {
	specs := []ActionBarButton{
		{Label: "Save", Action: "save", Shortcut: "Ctrl+S", Enabled: false},
		{Label: "Open in editor", Action: "open", Shortcut: "E", Enabled: true},
		{Label: "Complete merge", Action: "complete", Enabled: false},
		{Label: "Abort…", Action: "abort", Enabled: true},
		{Label: "Close", Action: "close", Enabled: true},
	}
	bar := NewActionBar("decisions", NewTokenSet(theme.DefaultDark()), specs...)
	bar.Layout(LayoutContext{}, Rect{W: 76, H: 1})
	specs[0].Enabled = true // Choosing a change enables Save without a relayout.
	bar.SetButtons(specs...)
	buffer := surface.NewCellBuffer(76, 1)
	bar.Paint(buffer, 0, 0, PaintContext{})
	var painted strings.Builder
	for x := range 76 {
		painted.WriteRune(buffer.Get(x, 0).Char)
	}
	for _, want := range []string{"Save", "Open in editor", "Complete merge", "Abort…", "Close"} {
		if !strings.Contains(painted.String(), want) {
			t.Fatalf("reconciled buttons lost %q: %s", want, painted.String())
		}
	}
}

func TestActionBarUpReturnsToForm(t *testing.T) {
	bar := NewActionBar("actions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{ID: "save", Label: "Save", Action: "save", Enabled: true},
		ActionBarButton{ID: "cancel", Label: "Cancel", Action: "cancel", Enabled: true},
	)
	bar.Layout(LayoutContext{}, Rect{W: 40, H: 1})
	res := bar.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyUp}))
	if res.Action == nil || res.Action.ID != "actionbar.exit.backward" {
		t.Fatalf("Up on action bar result=%#v", res)
	}
	res = bar.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyDown}))
	if res.Action == nil || res.Action.ID != "actionbar.exit.forward" {
		t.Fatalf("Down on action bar result=%#v", res)
	}
}

func TestHiddenActionBarDoesNotPaintOrActivateRetainedButtons(t *testing.T) {
	bar := NewActionBar("actions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{Label: "Source: All", Action: "source", Enabled: true})
	bar.Layout(LayoutContext{}, Rect{X: 4, Y: 3, W: 30, H: 1})
	bar.Layout(LayoutContext{}, Rect{})
	buffer := surface.NewCellBuffer(40, 8)
	bar.Paint(buffer, 0, 0, PaintContext{})
	for y := 0; y < buffer.Height(); y++ {
		for x := 0; x < buffer.Width(); x++ {
			if char := buffer.Get(x, y).Char; char != 0 && char != ' ' {
				t.Fatalf("hidden button painted %q at %d,%d", char, x, y)
			}
		}
	}
	if result := bar.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter})); result.Handled || result.Action != nil {
		t.Fatal("hidden bar activated a retained button")
	}
	if bounds, _ := bar.ButtonBounds("source"); !bounds.Empty() {
		t.Fatal("hidden button retained hit geometry")
	}
}

func TestDockedActionBarPacksFromLeftWithRule(t *testing.T) {
	bar := NewDockedActionBar("actions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{ID: "save", Label: "Save", Action: "save", Variant: VariantPrimary, Enabled: true},
	)
	if bar.PreferredHeight() != 2 {
		t.Fatalf("docked action bar height=%d, want 2", bar.PreferredHeight())
	}
	bar.Layout(LayoutContext{}, Rect{W: 40, H: 2})
	if bar.buttons[0].button.Bounds().X != 0 || bar.buttons[0].button.Bounds().Y != 1 {
		t.Fatalf("docked button bounds=%v, want x=0 y=1", bar.buttons[0].button.Bounds())
	}
}

// A hint rides the button row itself, at the end opposite the decisions, and
// disappears rather than crowding or clipping a button when the row is narrow.
func TestActionBarPaintsHintOppositeTheButtons(t *testing.T) {
	bar := NewDockedActionBar("actions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{Label: "Next", Action: "next", Enabled: true},
		ActionBarButton{Label: "Cancel", Action: "cancel", Enabled: true},
	)
	bar.SetHint("Tab: actions")
	bar.Layout(LayoutContext{}, Rect{W: 60, H: 2})
	buf := surface.NewCellBuffer(60, 2)
	bar.Paint(buf, 0, 0, PaintContext{})
	var row strings.Builder
	for x := range 60 {
		row.WriteRune(buf.Get(x, 1).Char)
	}
	if !strings.HasSuffix(strings.TrimRight(row.String(), " "), "Tab: actions") {
		t.Fatalf("hint is not at the end of the button row: %q", row.String())
	}
	if !strings.HasPrefix(row.String(), "[ Next ]") {
		t.Fatalf("buttons did not keep the other end: %q", row.String())
	}

	// Too narrow for both: the decisions win and the hint yields entirely
	// instead of clipping into a fragment or pushing a button off the row.
	bounds, _ := bar.ButtonBounds("next")
	for width := bounds.W; width < bounds.W+28; width++ {
		bar.Layout(LayoutContext{}, Rect{W: width, H: 2})
		buf = surface.NewCellBuffer(60, 2)
		bar.Paint(buf, 0, 0, PaintContext{})
		text := ""
		for x := range 60 {
			text += string(buf.Get(x, 1).Char)
		}
		end, _ := bar.ButtonBounds("cancel")
		if end.X+end.W > width {
			t.Fatalf("width %d: hint pushed a button outside the row", width)
		}
		fits := width-end.X-end.W >= bar.gap+bar.hintWidth
		if fits != strings.Contains(text, "Tab: actions") {
			t.Fatalf("width %d: hint painted=%v with %d columns free: %q", width, !fits, width-end.X-end.W, text)
		}
	}
}

func TestActionBarConstrainedWidthKeepsEveryDecisionInsideRow(t *testing.T) {
	bar := NewDockedActionBar("actions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{Label: "Allow", Action: "allow", Shortcut: "y", Enabled: true},
		ActionBarButton{Label: "Always allow", Action: "always", Shortcut: "a", Enabled: true},
		ActionBarButton{Label: "Deny", Action: "deny", Shortcut: "n", Enabled: true},
	)
	host := NewHost(theme.DefaultDark(), bar)
	for width := 1; width <= 60; width++ {
		host.Resize(width, 2)
		host.Layout()
		buffer := surface.NewCellBuffer(width+10, 2)
		host.Paint(buffer)
		for _, action := range []string{"allow", "always", "deny"} {
			bounds, _ := bar.ButtonBounds(action)
			if bounds.X < 0 || bounds.X+bounds.W > width {
				t.Errorf("width %d: %s escaped the action row: %+v", width, action, bounds)
			}
			if !bounds.Empty() {
				result := host.Handle(tea.MouseClickMsg{X: bounds.X, Y: bounds.Y, Button: tea.MouseLeft})
				if result.Action == nil || result.Action.ID != action {
					t.Errorf("width %d: painted %s cannot be clicked: %+v", width, action, result)
				}
				host.Handle(tea.MouseReleaseMsg{X: bounds.X, Y: bounds.Y, Button: tea.MouseLeft})
			}
		}
		for x := width; x < buffer.Width(); x++ {
			if char := buffer.Get(x, 1).Char; char != 0 && char != ' ' {
				t.Errorf("width %d: button painted outside parent at %d", width, x)
			}
		}
		if width == 37 {
			var row strings.Builder
			for x := 0; x < width; x++ {
				row.WriteRune(buffer.Get(x, 1).Char)
			}
			for _, label := range []string{"Allow", "Always allow", "Deny"} {
				if !strings.Contains(row.String(), label) {
					t.Errorf("constrained row lost %s: %q", label, row.String())
				}
			}
		}
	}
	host.Resize(60, 2)
	host.Layout()
	if bar.buttons[1].button.label != "Always allow (a)" {
		t.Fatal("widening did not restore the shortcut label")
	}
	host.Focus(bar.ID())
	if result := host.Handle(tea.KeyPressMsg{Code: 'n', Text: "n"}); result.Action == nil || result.Action.ID != "deny" {
		t.Fatal("compact presentation discarded the denial shortcut")
	}
}

func TestActionBarRuleFullBleedSpansParentRow(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	paint := func(bar *ActionBar) *surface.CellBuffer {
		bar.Layout(LayoutContext{}, Rect{W: 40, H: 2})
		buf := surface.NewCellBuffer(100, 2)
		bar.Paint(buf, 0, 0, PaintContext{})
		return buf
	}
	bleeded := NewDockedActionBar("actions", tokens,
		ActionBarButton{ID: "save", Label: "Save", Action: "save", Enabled: true},
	)
	bleeded.SetRuleBleed(0, 100)
	buf := paint(bleeded)
	if got := buf.Get(99, 0).Char; got != '─' {
		t.Fatalf("full-bleed rule stopped before the parent row end: cell=%q", got)
	}
	if got := bleedWithBufEdge(buf); got != 100 {
		t.Fatalf("full-bleed rule width=%d, want 100", got)
	}

	// An offset bleed starts offsetX columns LEFT of the bar origin: the
	// rule runs from the parent's left edge to width-offsetX columns right
	// of the bar, i.e. edge to edge across the deck row.
	bleeded.SetRuleBleed(3, 100)
	buf = paint(bleeded)
	if got := buf.Get(0, 0).Char; got != '─' {
		t.Fatalf("offset bleed must start left of the bar origin: cell=%q", got)
	}
	if got := buf.Get(97, 0).Char; got == '─' {
		t.Fatal("offset bleed painted past the parent row end")
	}

	bounded := NewActionBar("actions", tokens,
		ActionBarButton{ID: "save", Label: "Save", Action: "save", Enabled: true},
	)
	bounded.SetShowRule(true)
	bounded.SetRuleBleed(0, 100)
	buf = paint(bounded)
	if got := buf.Get(41, 0).Char; got == '─' {
		t.Fatal("bounded rule expanded despite full-bleed being disabled")
	}
}

func bleedWithBufEdge(buf *surface.CellBuffer) int {
	width := 0
	for x := 0; x < buf.Width(); x++ {
		if buf.Get(x, 0).Char == '─' {
			width = x + 1
		}
	}
	return width
}

func TestActionBarLeadingGroupSharesBoundsAndFocus(t *testing.T) {
	bar := NewActionBar("actions", NewTokenSet(theme.DefaultDark()),
		ActionBarButton{Label: "Restart to update", Action: "update", Enabled: true},
		ActionBarButton{Label: "Connections", Action: "connections", Enabled: true},
		ActionBarButton{Label: "Close", Action: "close", Enabled: true})
	bar.SetLeadingCount(1)
	bar.SetShowRule(true)
	host := NewHost(theme.DefaultDark(), bar)
	for width := 12; width <= 90; width++ {
		host.Resize(width, 2)
		host.Layout()
		end := 0
		for _, action := range []string{"update", "connections", "close"} {
			r, ok := bar.ButtonBounds(action)
			if !ok || r.Empty() || r.X < end || r.X+r.W > width {
				t.Fatalf("width %d: %s overlaps or escapes: %+v", width, action, r)
			}
			end = r.X + r.W
			res := host.Handle(tea.MouseClickMsg{X: r.X, Y: r.Y, Button: tea.MouseLeft})
			if res.Action == nil || res.Action.ID != action {
				t.Fatalf("width %d cannot click %s", width, action)
			}
			host.Handle(tea.MouseReleaseMsg{X: r.X, Y: r.Y, Button: tea.MouseLeft})
		}
		first, _ := bar.ButtonBounds("update")
		if first.X != 0 || end != width {
			t.Fatalf("width %d: buttons do not use both ends: %+v end=%d", width, first, end)
		}
	}
}
