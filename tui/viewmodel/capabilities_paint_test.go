package viewmodel

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/surface"

	captypes "crude/types/capability"
)

func TestCapabilityDeepLinkReflowsRetainedSettingsBeforeFirstPaint(test *testing.T) {
	app := newFullTestApp(test)
	app.width, app.height = 160, 40
	app.capabilities.snapshot = captypes.Snapshot{Generation: 1, Settings: captypes.Settings{Skills: map[string]captypes.SkillConfig{"local:fixture": {ID: "local:fixture", Name: "Evidence fixture", Mode: "manual"}}}, Entries: []captypes.Entry{{ID: "local:fixture", Name: "Evidence fixture", Kind: captypes.KindSkill, State: "available", Installed: true}}}
	app.openCapabilityManager(captypes.KindSkill, "", "")
	window := app.activeSettingsPage()
	frame := settingsHostForTest(app, window)
	width, height, tab := app.width, app.height, app.Win.ActiveTab().ID
	paint := func() string {
		frame = settingsHostForTest(app, app.activeSettingsPage())
		frame.Resize(width, height)
		frame.Layout()
		buffer := surface.NewCellBuffer(width, height)
		frame.Paint(buffer)
		var text strings.Builder
		for row := range height {
			for column := range width {
				text.WriteRune(buffer.Get(column, row).Char)
			}
			text.WriteByte('\n')
		}
		return text.String()
	}
	first := paint()
	if !strings.Contains(first, "Installed") || !strings.Contains(first, "Evidence fixture") || strings.Contains(first, "Search agents and roles") {
		test.Fatalf("Skills deep-link painted another retained catalog:\n%s", first)
	}
	app.openCapabilityManager(captypes.KindMCP, "", "")
	if second := paint(); !strings.Contains(second, "Search servers") || strings.Contains(second, "Evidence fixture") ||
		app.Win.ActiveTab().ID == tab || app.Win.TabByID(tab) == nil {
		test.Fatal("MCP deep-link did not open a separate tab and retain Skills")
	}
}

func TestCapabilityReadCancellationPrecedesWorkspaceTeardown(test *testing.T) {
	app := newFullTestApp(test)
	command := app.capabilitySnapshotCmd()
	app.cancelCapabilityOperations()
	message, ok := command().(capabilitySnapshotMsg)
	if !ok || !errors.Is(message.err, context.Canceled) {
		test.Fatalf("read survived its cancellation boundary: %+v", message)
	}
}

func TestCapabilityResultReachesOwningModelWhileCatalogControlHasFocus(test *testing.T) {
	app := newFullTestApp(test)
	app.width, app.height = 160, 40
	command := app.openCapabilityManager(captypes.KindSkill, "", "")
	window := app.activeSettingsPage()
	var request settingsui.CapabilityRequestMsg
	batch, ok := command().(tea.BatchMsg)
	if !ok {
		test.Fatal("manager commands were not returned")
	}
	for _, operation := range batch {
		if message, ok := operation().(settingsui.CapabilityRequestMsg); ok {
			request = message
		}
	}
	if request.Target == nil {
		test.Fatal("manager emitted no request")
	}
	message := settingsui.CapabilityResultMsg{Target: request.Target, Sequence: request.Sequence, Action: request.Action, Snapshot: captypes.Snapshot{Generation: 1}}
	app.applyCapabilityResult(message)
	frame := settingsHostForTest(app, window)
	frame.MarkLayout()
	frame.Layout()
	buffer := surface.NewCellBuffer(124, 28)
	frame.Paint(buffer)
	var painted strings.Builder
	for row := 0; row < buffer.Height(); row++ {
		for column := 0; column < buffer.Width(); column++ {
			painted.WriteRune(buffer.Get(column, row).Char)
		}
	}
	if strings.Contains(painted.String(), "Cancel operation") {
		test.Fatal("finished request remained pending because a focused text control consumed the async result")
	}
}
