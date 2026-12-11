package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitylist"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
)

// Motion reaches settings via the popup hover handler. The WM must repaint its
// cached window without giving the hovered field keyboard focus.
func TestSettingsWindowHoverRendersWithoutChangingKeyboardTarget(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	body, _ := app.openSettingsPage(settingsui.PageAgents, "")
	window := body
	frame := settingsHostForTest(app, window)
	host := frame
	body.ShowMainAgent() // focuses Account, the first interactive field
	host.MarkLayout()
	host.Layout()
	if got := host.Focused(); got != body.ControlID(settingsui.AgentSettingsFormID) {
		t.Fatalf("form focus=%q", got)
	}
	formRect, ok := host.ScreenRect(body.ControlID(settingsui.AgentSettingsFormID))
	if !ok {
		t.Fatal("settings form not mounted")
	}
	before := settingsPaintForTest(app, body)
	rowY := -1
	for y, line := range strings.Split(bufferPlain(before), "\n") {
		if strings.Contains(line, "Thinking ") {
			rowY = y
			break
		}
	}
	if rowY < formRect.Y || rowY >= formRect.Y+formRect.H {
		t.Fatalf("Thinking row not visible in settings form: y=%d form=%+v", rowY, formRect)
	}
	// Hover lights the row's control (the Thinking segments), never its label.
	row := strings.Split(bufferPlain(before), "\n")[rowY]
	localX := len([]rune(row[:strings.Index(row, " None ")])) + 1 // an unselected segment
	if localX < formRect.X {
		t.Fatalf("Thinking segments not painted in the form: x=%d", localX)
	}
	label := before.Get(formRect.X+2, rowY).BG
	baseline := before.Get(localX, rowY).BG
	px, py := 0, 0
	selected := body.Model().SelectedCategory()
	_, _ = app.Update(tea.MouseMotionMsg{X: px + localX, Y: py + rowY, Button: tea.MouseNone})
	if host.Focused() != body.ControlID(settingsui.AgentSettingsFormID) || body.Model().SelectedCategory() != selected {
		t.Fatal("hover changed keyboard focus or category")
	}
	painted := settingsPaintForTest(app, body)
	tokens := ui.NewTokenSet(app.Theme)
	if got, want := painted.Get(localX, rowY).BG, tokens.Color(ui.ColorHover); !got.Equal(want) || got.Equal(baseline) {
		t.Fatalf("cached settings hover bg=%v, before=%v, want %v", got, baseline, want)
	}
	if got, want := painted.Get(localX, rowY).FG, tokens.Color(ui.ColorFg); !got.Equal(want) {
		t.Fatalf("hovered field fg=%v want unfocused %v", got, want)
	}
	if got := painted.Get(formRect.X+2, rowY).BG; !got.Equal(label) {
		t.Fatalf("hover filled the label column: %v, was %v", got, label)
	}

	// Moving over the category rail should not navigate without a click.
	rail, ok := host.ScreenRect(activitylist.ListID)
	if !ok {
		t.Fatal("settings category rail not mounted")
	}
	_, _ = app.Update(tea.MouseMotionMsg{X: px + rail.X + 2, Y: py + rail.Y + 1, Button: tea.MouseNone})
	if body.Model().SelectedCategory() != selected || host.Focused() != body.ControlID(settingsui.AgentSettingsFormID) {
		t.Fatal("rail motion selected a category or stole focus")
	}
	if got := settingsPaintForTest(app, body).Get(localX, rowY).BG; !got.Equal(baseline) {
		t.Fatalf("hover remained after leaving form: bg=%v want %v", got, baseline)
	}
}
