package settingspages

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
	captypes "crude/types/capability"
)

func TestMCPToolsRefreshInPlaceAndKeepTheSearch(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindMCP)
	catalog := root.capCatalog
	capabilityAction(catalog, "inspect")
	openCapabilityTab(catalog, pageTools)
	host.Focus(catalog.filter.ID())
	for _, char := range "lookup" {
		host.Handle(tea.KeyPressMsg{Code: char, Text: string(char)})
	}

	snapshot := model.capabilitySnapshot
	snapshot.Generation++
	snapshot.Settings = captypes.Clone(snapshot.Settings)
	connection := snapshot.Settings.Connections["docs"]
	connection.Grants["lookup"] = captypes.ToolGrant{Disabled: true, Effect: captypes.EffectRead, Scope: "workspace/docs", Fingerprint: "lookup-schema-v2"}
	snapshot.Settings.Connections["docs"] = connection
	snapshot.Connections[0].Tools[0].Fingerprint = "lookup-schema-v2"
	snapshot.Connections[0].Tools[0].Effect = captypes.EffectRead
	snapshot.Connections[0].Tools[0].Description = "Look up a newer record"
	model.SetCapabilitySnapshot(snapshot)

	painted := paintCapabilitySync(t, host, 160, 40)
	if catalog.filter.Value() != "lookup" || host.Focused() != catalog.filter.ID() || len(catalog.items.Rows()) != 1 {
		t.Fatalf("a refresh changed the search %q or its focus %q", catalog.filter.Value(), host.Focused())
	}
	x, y := 0, 0
	for row, line := range strings.Split(painted, "\n") {
		if index := strings.Index(line, "] lookup"); index >= 0 {
			x, y = index, row
		}
	}
	line := strings.Split(painted, "\n")[y]
	if x == 0 || !strings.Contains(line, "Off") || !strings.Contains(line, "Read") || !strings.Contains(painted, "Look up a newer record") {
		t.Fatalf("the list does not show the new state of the tool:\n%s", painted)
	}
	capabilityAction(catalog, "inspect-item")
	if catalog.tool.Fingerprint != "lookup-schema-v2" {
		t.Fatal("the tool opened with its old definition")
	}
}

func TestMCPPromptDraftAndFocusSurviveConstrainedLiveSnapshot(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindMCP)
	catalog := root.capCatalog
	capabilityAction(catalog, "inspect")
	openCapabilityTab(catalog, pagePrompts)
	capabilityAction(catalog, "inspect-item")
	paintCapabilitySync(t, host, 80, 24)
	form := catalog.forms[catalog.viewKey()]
	if host.Focused() != catalog.form.ID() {
		t.Fatal("an open prompt does not start at its first value")
	}
	for _, char := range "keep this harmless draft" {
		host.Handle(tea.KeyPressMsg{Code: char, Text: string(char)})
	}
	control := catalog.form.Field("argument/topic")

	snapshot := model.capabilitySnapshot
	snapshot.Generation++
	snapshot.Connections[0].Prompts = append(snapshot.Connections[0].Prompts, captypes.Prompt{
		ConnectionID: "docs",
		Name:         "summarize",
		Description:  "Summarize a topic",
	})
	model.SetCapabilitySnapshot(snapshot)

	painted := paintCapabilitySync(t, host, 80, 24)
	if catalog.forms[catalog.viewKey()] != form || catalog.form.Field("argument/topic") != control {
		t.Fatal("live MCP refresh rebuilt the retained prompt draft owner")
	}
	if got := form.Field("argument/topic").Value.String(); got != "keep this harmless draft" {
		t.Fatalf("live MCP refresh changed prompt draft to %q", got)
	}
	if host.Focused() != catalog.form.ID() {
		t.Fatalf("live MCP refresh stole constrained form focus: got %q", host.Focused())
	}
	if !strings.Contains(painted, "keep this harmless draft") {
		t.Fatalf("constrained retained draft was not painted:\n%s", painted)
	}
}

func TestMCPRemovedToolCannotKeepAnOpenChoice(t *testing.T) {
	model, root, host := capabilityFixture(t, captypes.KindMCP)
	catalog := root.capCatalog
	capabilityAction(catalog, "inspect")
	openCapabilityTab(catalog, pageTools)
	capabilityAction(catalog, "inspect-item")
	model.capabilityDraft.SetValue("grant-enabled", ui.BoolValue(false))
	model.capabilitySnapshot.Generation++
	model.capabilitySnapshot.Connections[0].Tools = nil
	model.SetCapabilitySnapshot(model.capabilitySnapshot)
	paintCapabilitySync(t, host, 160, 40)
	if result := capabilityAction(catalog, "save"); result.Cmd != nil {
		t.Fatal("a choice for a removed tool was saved")
	}
	if painted := paintCapabilitySync(t, host, 160, 40); !strings.Contains(painted, "This tool changed. Go back and open it again.") {
		t.Fatalf("the page does not say why it cannot save:\n%s", painted)
	}
}

func paintCapabilitySync(t *testing.T, host *ui.Host, width, height int) string {
	t.Helper()
	host.Resize(width, height)
	host.MarkLayout()
	host.Layout()
	buffer := surface.NewCellBuffer(width, height)
	host.Paint(buffer)
	return bufferPlain(buffer)
}
