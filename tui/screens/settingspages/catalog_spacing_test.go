package settingspages

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

func TestSettingsHelpStaysConciseAndReadable(t *testing.T) {
	model, body, _ := capabilityFixture(t, "mcp")
	forms := []*ui.FormModel{model.buildAgentForm(model.agents.Categories["default"], true), model.buildAutoReviewerForm(), model.buildLSPForm(setting.LSP{}), model.buildAcquisitionForm()}
	forms = append(forms, formModel(mcpConnectionFields(model.capabilities.Connections["docs"], false)...))
	forms = append(forms, formModel(builtinConnectionFields(captypes.DefaultConnections()[captypes.WebConnectionID], nil)...))
	if err := model.beginAccountEdit(true, "openai"); err != nil {
		t.Fatal(err)
	}
	forms = append(forms, model.buildAccountEditorForm())
	for _, server := range model.lspServers() {
		forms = append(forms, buildLSPServerForm(server))
	}
	for _, kind := range []string{"skill", "source"} {
		catalog := body.capCatalog
		catalog.switchKind(captypes.Kind(kind))
		operations := []string{"add"}
		if kind == "skill" {
			operations = []string{"create-skill", "add-local"}
		}
		for _, operation := range operations {
			catalog.beginEdit(operation)
			forms = append(forms, model.capabilityDraft)
			catalog.leaveEditor()
		}
	}
	for _, form := range forms {
		for _, field := range form.Fields() {
			if field.Description != "" && rendering.VisibleWidth(field.Description) > 80 {
				t.Errorf("%s help overflows the ordinary Settings pane (%d columns): %s", field.ID, rendering.VisibleWidth(field.Description), field.Description)
			}
		}
	}
}

// Every collection keeps its actions on the last row of the page, above one
// quiet row, at the bottom left, in a tab or a pane window.
func TestEverySettingsCatalogActionsSitOnTheLastPageRow(t *testing.T) {
	for _, size := range []ui.Size{{W: 124, H: 28}, {W: 88, H: 24}, {W: 70, H: 18}} {
		for _, category := range []int{catAccounts, catAgents, catSkills, catMCP, catLanguageServers, catSources} {
			t.Run(fmt.Sprintf("%dx%d/%d", size.W, size.H, category), func(t *testing.T) {
				th := theme.DefaultDark()
				model := New(th, accountSettingsFixture(), nil)
				model.SelectCategory(category)
				body := NewSurface(th, model)
				frame := ui.NewWindowFrame("test/settings-frame", ui.FrameWindow, ui.NewTokenSet(th))
				frame.SetContent(body)
				host := ui.NewHost(th, frame)
				body.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
				host.Resize(size.W, size.H)
				host.Layout()
				buf := surface.NewCellBuffer(size.W, size.H)
				host.Paint(buf)
				// The frame's bottom border, then the page's quiet row, then the
				// collection actions. A collection has no field-help row.
				y := size.H - 1 - bottomPad - 1
				row := settingsRow(buf, y, size.W)
				if !strings.Contains(row, "[ ") || !body.statusRect.Empty() {
					t.Fatalf("catalog actions are not on the last page row:\n%s", bufferPlain(buf))
				}
				// Exercise an enabled painted action, not layout alone.
				// Language Tools can wrap its setup action above workspace controls.
				if category == catLanguageServers && !strings.Contains(row, "[ Set up servers with Errand ]") {
					for y > 0 && !strings.Contains(row, "[ Set up servers with Errand ]") {
						y--
						row = settingsRow(buf, y, size.W)
					}
					if !strings.Contains(row, "[ Set up servers with Errand ]") {
						t.Fatal("Language Tools did not retain its setup action on wrap")
					}
				}
				index := strings.Index(row, "[ ")
				if category == catSources { // Reset inherited is disabled in app scope.
					index = strings.LastIndex(row, "[ ")
				}
				x := utf8.RuneCountInString(row[:index]) + 2
				result := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				if !result.Handled {
					t.Fatal("painted catalog action has no matching hit target")
				}
				if category == catLanguageServers {
					if result.Cmd == nil {
						t.Fatal("the setup action did not open its review")
					}
					if request, ok := result.Cmd().(OpenProjectToolsMsg); !ok || !request.Selection.Explicit {
						t.Fatal("the setup action did not request an explicit project review")
					}
				}
			})
		}
	}
}

func TestCapabilityDetailToOtherCatalogDropsHelpRowsOnFirstLayout(t *testing.T) {
	for _, category := range []int{catMCP, catSources} {
		model, body, host := capabilityFixture(t, "skill")
		body.capCatalog.openItem("vendor:guide", pageOverview)
		paintCapabilityStore(host, 130, 36)
		model.SelectCategory(category)
		buffer := paintCapabilityStore(host, 130, 36)
		if !body.statusRect.Empty() || !strings.Contains(settingsRow(buffer, 36-bottomPad-1, 130), "[ Refresh ]") {
			t.Fatalf("detail -> catalog %d keeps stale form-help reservations:\n%s", category, bufferPlain(buffer))
		}
	}
}
