package viewmodel

import (
	"encoding/json"
	"strings"
	"testing"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/internal/providersim"
	"crude/tui/screens/details"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"crude/types/control"
)

func TestDetailsControlInspectionAndActivation(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	root := t.TempDir()
	one, two := newRemoteJourneyShell(t, runtime, root), newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	inspect := func(shell remoteJourneyShell, want bool, form string) {
		t.Helper()
		r := requestShellForTest(t, runtime, shells, shell, "shell.inspect", struct{}{}, nil)
		var state struct {
			Open  *bool  `json:"details_open"`
			Form  string `json:"details_form"`
			Width int    `json:"details_width"`
		}
		if r.State != control.Applied || json.Unmarshal(r.Output, &state) != nil || state.Open == nil || *state.Open != want || state.Form != form || want && state.Width <= 0 || strings.Contains(string(r.Output), "private draft") {
			t.Fatalf("Details inspection: %s (%+v)", r.Output, r.Fault)
		}
	}
	app.composer.input.SetInput("private draft")
	inspect(one, false, "")
	for _, tc := range []struct {
		width int
		form  string
	}{{180, "dock"}, {90, "drawer"}, {40, "page"}} {
		paneJourneySize(app, tc.width, 36)
		if tc.form == "page" {
			hostOnBrowser(t, app)
			useFinger(t, app, true)
		}
		app.setActivity(activityAgents, true)
		runAppCommand(t, app, app.toggleDetails(false))
		app.View()
		inspect(one, true, tc.form)
		inspect(two, false, "")
		item := localControlNode(t, app, string(details.ListID)+"/item/folder")
		if !item.State.Enabled || item.Name != "Folder" || len(item.Value) > 0 {
			t.Fatalf("folder row: %+v", item)
		}
		r := journeySettingsControl(t, runtime, shells, one, string(details.ListID), ui.ControlOperation{Verb: "activate", ItemID: "folder"})
		app.View()
		if r.State != control.Applied || app.activity.view != activityFiles || app.focusTarget() != FocusTree || app.details.open != (tc.form == "dock") {
			t.Fatalf("%s: did not open Files on this shell: %+v (%+v)", tc.form, r, r.Fault)
		}
		if app.details.open {
			app.closeDetails()
			app.View()
		}
		inspect(one, false, "")
	}
}

func TestDetailsControlCannotRetargetChat(t *testing.T) {
	server := providersim.New(t, providersim.WithCredentialModels(providersim.Chat, "test", providersim.Model{ID: "test-model"}))
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	first := remoteJourneyCreate(t, one)
	remoteJourneyCreate(t, one)
	paneJourneySize(app, 180, 40)
	detailsShortcut(t, app)
	target := app.ws.(shellport.ShellControl).ControlIdentity()
	list := localControlNode(t, app, string(details.ListID))
	intent := shellControlIntent{ComponentID: list.ID, Operation: ui.ControlOperation{Verb: "activate", ItemID: "session"}}
	if _, _, err := app.describeShellControl(intent, target); err == nil {
		t.Fatal("plain text accepted as an action")
	}
	intent.Operation.ItemID = shellheader.AccessAction
	if d, _, err := app.describeShellControl(intent, target); err != nil || !d.HumanOnly {
		t.Fatalf("access must stay human-only: %+v %v", d, err)
	}
	intent.Operation.ItemID = shellheader.EffortAction
	d, node, err := app.describeShellControl(intent, target)
	if err != nil || d.Effect != control.Write || d.HumanOnly {
		t.Fatalf("could not describe effort selector: %+v %v", d, err)
	}
	intent.ExpectedAction = d.ID
	app.switchToAgentView(first)
	app.View()
	if app.activeAgentTabID() != first {
		t.Fatal("chat switch failed")
	}
	r := requestShellForTest(t, runtime, []remoteJourneyShell{one}, one, "shell.control", intent, func(e *coreprotocol.ControlEnvelope) {
		e.Descriptor = d
		e.Descriptor.ID = "shell.control"
		e.Request.Target.ResourceID = node.ID
		e.Request.Preconditions = control.Preconditions{Revision: &node.Revision, OpenEpoch: &node.OpenEpoch}
	})
	if r.State != control.Failed || r.Fault == nil || r.Fault.Code != control.Stale || app.agents.headerMenu != nil {
		t.Fatalf("retained activation moved to another chat: %+v", r)
	}
}
