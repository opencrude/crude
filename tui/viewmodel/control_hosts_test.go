package viewmodel

import (
	"crude/tui/screens/activitylist"
	"encoding/json"
	"strings"
	"testing"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/ui"
	"crude/types/control"

	"github.com/charmbracelet/x/ansi"
)

func TestConnectedControlFloatingInventoryLifetimeAndModalIsolation(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	m := one.app
	target := m.ws.(shellport.ShellControl).ControlIdentity()
	m.openApplicationSettings()
	floatSettingsForTest(m)
	m.View()
	page, err := m.inspectShellControls(target, control.PageRequest{Limit: 128})
	if err != nil || len(page.Nodes) == 0 {
		t.Fatalf("settings not inspectable: %+v %v", page, err)
	}
	var first control.Node
	for _, node := range page.Nodes {
		if !strings.HasPrefix(node.ID, "floating/") {
			t.Fatalf("underlying root leaked through settings: %s", node.ID)
		}
		if strings.Contains(string(node.Value), "api-key") {
			t.Fatal("credential leaked")
		}
		if first.ID == "" {
			first = node
		}
	}
	if _, _, err := m.resolveControlHost("shell", target); err == nil {
		t.Fatal("underlying root remained addressable")
	}
	closeSettingsForTest(m)
	m.openApplicationSettings()
	floatSettingsForTest(m)
	m.View()
	if _, _, err := m.resolveControlHost(first.ID, target); err == nil {
		t.Fatal("closed/reopened floating host retained identity")
	}
}

func TestConnectedSettingsControlEditSaveAndClose(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	root := t.TempDir()
	one, two := newRemoteJourneyShell(t, runtime, root), newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	two.app.composer.input.SetInput("peer private draft")
	requestShellForTest(t, runtime, shells, one, "settings.open", map[string]any{"scope": "workspace"}, nil)
	invoke := func(suffix string, op ui.ControlOperation) control.Result {
		t.Helper()
		one.app.View()
		target := one.app.ws.(shellport.ShellControl).ControlIdentity()
		var id string
		cursor := ""
		for {
			page, err := one.app.inspectShellControls(target, control.PageRequest{Limit: 128, Cursor: cursor})
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range page.Nodes {
				if controlID := settingsControlIDForTest(one.app, suffix); n.ID == controlID || strings.HasSuffix(n.ID, "::"+controlID) {
					id = n.ID
				}
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
		if id == "" {
			t.Fatal("missing", suffix)
		}
		intent := shellControlIntent{ComponentID: id, Operation: op}
		d, node, err := one.app.describeShellControl(intent, target)
		if err != nil {
			t.Fatal(suffix, err)
		}
		intent.ExpectedAction = d.ID
		return requestShellForTest(t, runtime, shells, one, "shell.control", intent, func(e *coreprotocol.ControlEnvelope) {
			e.Descriptor = d
			e.Descriptor.ID = "shell.control"
			e.Request.Target.ResourceID = id
			e.Request.Preconditions = control.Preconditions{Revision: &node.Revision, OpenEpoch: &node.OpenEpoch}
		})
	}
	if r := invoke(string(activitylist.FilterID), ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"Editor"`)}); r.State != control.Applied {
		t.Fatal("search", r)
	}
	if r := invoke(string(activitylist.FilterID), ui.ControlOperation{Verb: "activate"}); r.State != control.Applied {
		t.Fatal("navigate", r)
	}
	if !strings.Contains(ansi.Strip(one.app.View().RenderContent()), "Word wrap") {
		t.Fatal("native editor page not painted")
	}
	if r := invoke("workspace-settings/form/word-wrap", ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"off"`)}); r.State != control.Applied {
		t.Fatal("toggle", r)
	}
	if r := invoke("workspace-settings/form/syntax-theme", ui.ControlOperation{Verb: "select", ItemID: "dracula"}); r.State != control.Applied {
		t.Fatal("choice", r)
	}
	if r := invoke(string(activitylist.FilterID), ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"Local History"`)}); r.State != control.Applied {
		t.Fatal("search history", r)
	}
	if r := invoke(string(activitylist.FilterID), ui.ControlOperation{Verb: "activate"}); r.State != control.Applied {
		t.Fatal("navigate history", r)
	}
	if r := invoke("workspace-settings/form/history-ignores", ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"build/**\ncache/**"`)}); r.State != control.Applied {
		t.Fatal("textarea", r)
	}
	if !strings.Contains(ansi.Strip(one.app.View().RenderContent()), "build/**") {
		t.Fatal("textarea edit not painted")
	}
	remoteJourneyUntil(t, shells, func() bool {
		settings := one.app.ws.LoadAppSettings()
		return settings.Editor.SyntaxTheme == "dracula" && strings.Join(settings.LocalHistory.ExtraIgnorePatterns, "|") == "build/**|cache/**" && len(one.app.settings.saves) == 0
	})
	settings := one.app.ws.LoadAppSettings()
	if settings.Editor.WordWrap || settings.Editor.SyntaxTheme != "dracula" {
		t.Fatalf("core did not persist: %+v", settings.Editor)
	}
	if strings.Join(settings.LocalHistory.ExtraIgnorePatterns, "|") != "build/**|cache/**" {
		t.Fatal("textarea not persisted", settings.LocalHistory)
	}
	if two.app.composer.input.Value() != "peer private draft" || two.app.activeSettingsPage() != nil {
		t.Fatal("peer state changed")
	}
	closed := one.app.Win.ActiveTab().ID
	if r := requestShellForTest(t, runtime, shells, one, "tab.close", map[string]any{"tab_id": closed}, nil); r.State != control.Applied {
		t.Fatal("close", r)
	}
	if one.app.Win.TabByID(closed) != nil || one.app.findSettingsPage("editor") == nil {
		t.Fatal("close receipt did not close the exact page")
	}
}

func TestConnectedControlCrossHostCursorRejectsSourceChange(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	m := one.app
	target := m.ws.(shellport.ShellControl).ControlIdentity()
	m.openApplicationSettings()
	floatSettingsForTest(m)
	m.View()
	page, err := m.inspectShellControls(target, control.PageRequest{Limit: 1})
	if err != nil || page.NextCursor == "" {
		t.Fatalf("missing bounded continuation: %+v %v", page, err)
	}
	closeSettingsForTest(m)
	if _, err := m.inspectShellControls(target, control.PageRequest{Limit: 1, Cursor: page.NextCursor}); err == nil {
		t.Fatal("cursor crossed modal lifetime")
	}
}
