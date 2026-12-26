package viewmodel

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/types/control"
)

// An agent can fill in a new account, but only the person can add it.
func TestConnectedAgentAccountRequestWaitsForThePerson(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	shells := []remoteJourneyShell{one}
	accounts := len(one.app.ws.AppDefaults().Accounts)

	result := requestShellForTest(t, runtime, shells, one, "settings.account", map[string]any{"action": "add", "connection": "custom", "name": "Team server", "url": "http://localhost:11434/v1"}, nil)
	if result.State != control.Applied || !strings.Contains(string(result.Output), "waiting_for_user") {
		t.Fatalf("request = %+v", result)
	}
	screen := ansi.Strip(one.app.View().RenderContent())
	for _, want := range []string{"Team server", "localhost:11434", "An agent filled in this form"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("editor does not show %q:\n%s", want, screen)
		}
	}
	page, err := one.app.rootHost.InspectControls(one.app.ws.(shellport.ShellControl).ControlIdentity(), control.PageRequest{Limit: 128})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, node := range page.Nodes {
		for _, action := range node.Actions {
			if action.ID != "settings.account.commit" {
				continue
			}
			found = true
			d, _, err := one.app.describeShellControl(shellControlIntent{ComponentID: node.ID, Operation: ui.ControlOperation{Verb: "activate"}}, one.app.ws.(shellport.ShellControl).ControlIdentity())
			if err == nil && !d.HumanOnly {
				t.Fatalf("generic control can add the account: %+v", d)
			}
		}
	}
	if !found {
		t.Skip("the Add account button is not exposed to control")
	}
	if len(one.app.ws.AppDefaults().Accounts) != accounts {
		t.Fatal("the request added an account")
	}

	result = requestShellForTest(t, runtime, shells, one, "settings.account", map[string]any{"action": "edit", "id": "nobody"}, nil)
	if result.State != control.Failed || result.Fault == nil {
		t.Fatalf("unknown account = %+v", result)
	}
}
