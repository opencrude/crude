package viewmodel

import (
	"testing"

	"crude/agent/sessiondb"
	"crude/tui/ui"
)

func TestMCPContextCannotAttachToDifferentAgentWithSameSessionAndDraft(test *testing.T) {
	app := newFullTestApp(test)
	agentID := addBackendTestOrchestrator(test, app)
	app.switchToAgentView(agentID)
	app.composer.input.SetValuePreserveReferences("same draft")
	message := capabilityContextMsg{generation: app.workspaces.switchGen.Load(), owner: app.ActiveSession, agentID: "another-agent", draft: "same draft", reference: sessiondb.Reference{ID: "external", Kind: sessiondb.KindMCPContext, Label: "[MCP context]"}}
	app.Update(message)
	if len(app.composer.input.RefRanges()) != 0 || app.composer.input.Value() != "same draft" {
		test.Fatal("foreign active-agent result attached to matching session/draft")
	}
	app.openCapabilityPicker()
	owner := app.capabilities.picker
	app.overlayHost.Close(ui.OverlayCapabilityPicker)
	app.applyCapabilityPickerResult(capabilityPickerResultMsg{owner: owner})
	if app.capabilities.picker != nil {
		test.Fatal("late result resurrected closed picker")
	}
}
