package viewmodel

import (
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"crude/agent/provider"
	"crude/core"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
)

// A connected shell edits extra headers whose values stay in the core: the
// form receives each stored name with the stored marker, an untouched row
// keeps its stored value, a new row adds a header, and a removed row removes
// it. The shell never receives a stored value.
func TestConnectedSettingsHeaderTableKeepsStoredValues(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const tenant = "private-tenant-value"
	var mu sync.Mutex
	var committed []map[string]string
	runtime, err := core.New(func(root string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, noopLogger{})
		connection := provider.DefaultTemplates()["openai"]
		connection.Headers = map[string]string{"X-Tenant": tenant}
		ws.SetAppDefaults(setting.App{Accounts: map[string]provider.Account{"one": {
			ID: "one", ProviderID: "openai", Label: "Gateway", APIKey: "private-key", Connection: connection,
		}}})
		baseline := ws.AppDefaults()
		ws.OnAppAccountCommit = func(change setting.AccountChange) (setting.App, error) {
			mu.Lock()
			committed = append(committed, maps.Clone(change.After.Connection.Headers))
			mu.Unlock()
			baseline.Accounts = map[string]provider.Account{"one": *change.After}
			return baseline, nil
		}
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(); err != nil {
			t.Error(err)
		}
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := shell.app

	save := func(table string) map[string]string {
		t.Helper()
		app.openApplicationAccounts()
		body := app.settingsSurface(app.overlayHost.Window(ui.OverlayWorkspaceSettings))
		model := body.Model()
		body.ShowAccounts()
		model.SelectAccountForTest("one")
		body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
		form := model.Categories()[model.SelectedCategory()].Form
		if got := form.Field("account-extra-headers").Value.String(); !strings.Contains(got, "X-Tenant: "+setting.StoredSecret) || strings.Contains(got, tenant) {
			t.Fatalf("the table does not show the stored header by name: %q", got)
		}
		model.SetValueForTest(model.SelectedCategory(), "account-extra-headers", table)
		request := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.commit"})
		if request.Cmd == nil {
			t.Fatalf("the account form did not save %q", table)
		}
		message := request.Cmd().(settingsui.AccountChangeMsg)
		if strings.Contains(strings.Join(slicesOfValues(message.Change.After.Connection.Headers), ","), tenant) {
			t.Fatal("the shell received a stored header value")
		}
		_, cmd := app.Update(message)
		runAppCommand(t, app, cmd)
		mu.Lock()
		defer mu.Unlock()
		if len(committed) == 0 {
			t.Fatal("the account change did not reach the core")
		}
		return committed[len(committed)-1]
	}

	// Keep the stored row and add one.
	got := save("X-Tenant: " + setting.StoredSecret + "\nX-Region: eu-west")
	if len(got) != 2 || got["X-Tenant"] != tenant || got["X-Region"] != "eu-west" {
		t.Fatalf("keeping a stored header while adding one = %v", got)
	}
	// Remove the stored row.
	got = save("X-Region: eu-west")
	if _, kept := got["X-Tenant"]; kept || got["X-Region"] != "eu-west" {
		t.Fatalf("removing a stored header = %v", got)
	}
}

func slicesOfValues(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, value)
	}
	return out
}
