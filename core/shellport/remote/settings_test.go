package remote

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/core/coreprotocol"
	"crude/types/setting"
)

func TestSettingsRejectsOutdatedAccountRoutingBeforeWrite(t *testing.T) {
	w := &Workspace{}
	w.settings = &settingsReplica{w: w}
	view := coreprotocol.AccountView{ID: "work", ProviderID: "openrouter", Revision: "new"}
	view.Connection.OpenRouter = &provider.OpenRouterRouting{Default: provider.OpenRouterRule{Only: []string{"pinned"}}}
	w.settings.install(settingsSnapshot{fetch: coreprotocol.SettingsFetchResult{Accounts: map[string]coreprotocol.AccountView{"work": view}}})
	before := provider.Account{ID: "work", ProviderID: "openrouter"}
	after := provider.CloneAccount(before)
	after.Label = "Edited before the provider was pinned"
	if err := w.SaveAccountChange(setting.AccountChange{ID: before.ID, Before: &before, After: &after}); !errors.Is(err, setting.ErrAccountChanged) {
		t.Fatalf("outdated draft could clear a newer provider restriction: %v", err)
	}
}

func TestRemoteAccountDraftKeepsStoredSecretsAfterRefresh(t *testing.T) {
	w := &Workspace{}
	w.settings = &settingsReplica{w: w}
	w.settings.install(settingsSnapshot{fetch: coreprotocol.SettingsFetchResult{Accounts: map[string]coreprotocol.AccountView{"work": {ID: "work", Revision: "original", APIKeyPresent: true, HeaderNames: []string{"X-Tenant"}}}}})
	before := w.AllAccounts()["work"]
	if before.APIKey != StoredSecret {
		t.Fatal("redacted account lost its exact preimage")
	}
	w.settings.install(settingsSnapshot{fetch: coreprotocol.SettingsFetchResult{Accounts: map[string]coreprotocol.AccountView{"work": {ID: "work", Revision: "replacement"}}}})
	after := provider.CloneAccount(before)
	after.Label = "changed"
	value := draft(after, w.settingsBase().Accounts["work"], true)
	if value.Label != "changed" || !value.APIKey.Keep || !slices.Equal(value.Headers.KeepKeys, []string{"X-Tenant"}) || value.Headers.Value != nil {
		t.Fatal("independent refresh changed explicit label or replayed secret", value)
	}
	raw, err := json.Marshal(before)
	if err != nil || strings.Contains(string(raw), "original") {
		t.Fatal("client preimage observation became persisted credential data", err)
	}
}

func TestRemoteStoredCredentialsProduceExplicitKeep(t *testing.T) {
	view := coreprotocol.AccountView{ID: "work", Revision: "exact", APIKeyPresent: true, OAuthPresent: true, HeaderNames: []string{"X-Tenant"}, ExtraBodyPresent: true, Connection: provider.Template{ProviderURL: "https://example.test"}}
	w := &Workspace{}
	w.settings = &settingsReplica{w: w}
	w.settings.install(settingsSnapshot{fetch: coreprotocol.SettingsFetchResult{Accounts: map[string]coreprotocol.AccountView{"work": view}}})
	account := w.AllAccounts()["work"]
	value := draft(account, view, true)
	if !value.APIKey.Keep || !value.OAuth.Keep || !slices.Equal(value.Headers.KeepKeys, []string{"X-Tenant"}) || !value.ExtraBody.Keep || !value.Endpoint.Keep {
		t.Fatal("unmodified redacted credential would be cleared", value)
	}
	account.APIKey = "replacement"
	if next := draft(account, view, true); next.APIKey.Keep || next.APIKey.Value == nil || *next.APIKey.Value != "replacement" {
		t.Fatal("explicit replacement ignored")
	}
}

func TestRemoteSettingsExposeCoreTerminalShells(t *testing.T) {
	shells := []setting.TerminalShell{{ID: "zsh", Label: "Zsh", Path: "/bin/zsh", LoginArgs: []string{"-l"}}}
	agentShells := []setting.TerminalShell{{ID: "bash", Label: "Bash", Path: "/usr/bin/bash", Args: []string{"-i"}}}
	w := &Workspace{}
	w.settings = &settingsReplica{w: w}
	w.settings.install(settingsSnapshot{fetch: coreprotocol.SettingsFetchResult{TerminalShells: shells, AgentShells: agentShells}})
	for _, value := range []setting.App{w.AppDefaults(), w.LoadAppSettings()} {
		if len(value.TerminalShells) != 1 || value.TerminalShells[0].Path != "/bin/zsh" {
			t.Fatalf("settings form lost the core's shells: %+v", value.TerminalShells)
		}
		if len(value.AgentShells) != 1 || value.AgentShells[0].Path != "/usr/bin/bash" {
			t.Fatalf("agent shell choices were replaced by terminal choices: %+v", value.AgentShells)
		}
		raw, err := json.Marshal(value)
		if err != nil || strings.Contains(string(raw), "/bin/zsh") || strings.Contains(string(raw), "/usr/bin/bash") {
			t.Fatalf("shell observations entered persisted settings: %v", err)
		}
		value.TerminalShells[0].LoginArgs[0] = "changed"
		value.AgentShells[0].Args[0] = "changed"
	}
	if shells[0].LoginArgs[0] != "-l" || agentShells[0].Args[0] != "-i" {
		t.Fatal("exposed shell metadata aliases the connected snapshot")
	}
}
