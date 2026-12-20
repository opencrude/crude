package app

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"crude/agent/cleanroom"
	"crude/agent/harness"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/types/setting"
)

// installCleanRooms makes this core the trampoline of its clean rooms: the
// harness starts clean room agents through it, and the workspace's clean
// room commands reach it.
func (a *App) installCleanRooms(dataDir string) *cleanroom.Host {
	pins := cleanroom.LoadPins()
	host := &cleanroom.Host{
		Dir:     filepath.Join(dataDir, "cleanrooms"),
		Runtime: &cleanroom.Microsandbox{Pins: pins, Dir: filepath.Join(dataDir, "microsandbox")},
		Pins:    pins,
		Connection: func(accountID string) (*provider.Provider, error) {
			return a.cleanRoomSessionConfig().ConnectionProvider(accountID)
		},
		GuestConfig: a.cleanRoomGuestConfig,
		AccountModels: func(ctx context.Context, accountID string) ([]provider.ModelInfo, error) {
			p, err := a.cleanRoomSessionConfig().ConnectionProvider(accountID)
			if err != nil {
				return nil, err
			}
			return p.ListModels(ctx)
		},
		Guest: &cleanroom.GuestPrograms{Dir: filepath.Join(dataDir, "cleanrooms", "guest")},
		Labels: func(accountID string) string {
			if label, ok := a.accounts.Label(accountID); ok && strings.TrimSpace(label) != "" {
				return label
			}
			return accountID
		},
	}
	harness.SetCleanRooms(host)
	cleanroom.SetDefault(host)
	return host
}

// cleanRoomSessionConfig is the current session configuration, bound to the
// core's account manager, so credentials come from the one owner of them.
func (a *App) cleanRoomSessionConfig() *session.Config {
	a.configMu.Lock()
	fc := a.fc
	a.configMu.Unlock()
	cfg := FileConfigToSession(fc)
	cfg.AccountManager = a.accounts
	return cfg
}

// cleanRoomGuestConfig builds Crude's configuration for a clean room. It is
// this profile's configuration with three changes. Only the granted accounts
// stay, and every setting that named another account goes back to its
// parent as when the account is removed. Each granted account has no
// credential and sends its requests to the model relay, which adds them on
// the host. Settings that name this computer go: tool servers with their
// secrets, the network proxy, the shell path and release updates.
func (a *App) cleanRoomGuestConfig(grant cleanroom.Grant) ([]byte, error) {
	if len(grant.Accounts) == 0 {
		return nil, fmt.Errorf("the clean room names no account")
	}
	a.configMu.Lock()
	host := a.fc
	a.configMu.Unlock()
	return guestConfig(host, grant)
}

func guestConfig(host FileConfig, grant cleanroom.Grant) ([]byte, error) {
	settings := FileConfigToAppSettings(host)
	main := grant.Accounts[0]
	if _, ok := settings.Accounts[main]; !ok {
		return nil, fmt.Errorf("the clean room's account was removed. Choose another account for the clean room")
	}
	accounts := map[string]provider.Account{}
	for _, id := range slices.Sorted(maps.Keys(settings.Accounts)) {
		account := settings.Accounts[id]
		base, granted := grant.Bases[id]
		if !granted {
			setting.ReleaseAccount(&settings, id)
			continue
		}
		if _, isRoom := provider.CleanRoomOf(account.Connection); isRoom || strings.EqualFold(account.Connection.APIStandard, provider.AgentProtocolID) {
			return nil, fmt.Errorf("a clean room runs Crude's own agents; the account %s is an agent program", account.Label)
		}
		accounts[id] = guestAccount(account, base)
	}
	settings.Accounts = accounts
	categories := settings.Agents.Categories
	if categories == nil {
		categories = map[string]setting.Category{}
	}
	main0 := categories[session.CategoryDefault]
	if main0.AccountID != main {
		main0 = setting.Category{AccountID: main}
	}
	categories[session.CategoryDefault] = main0
	settings.Agents.Categories = categories
	settings.Agents.Shell = ""
	settings.Capabilities = setting.App{}.Capabilities
	settings.Updates = setting.Updates{Mode: setting.UpdatesOff}

	guest := DefaultFileConfig()
	ApplyAppSettingsToFileConfig(&guest, settings)
	guest.Accounts = accounts
	guest.Network = nil
	guest.Capabilities = nil
	guest.TurnLogsEnabled = nil
	return json.MarshalIndent(guest, "", "  ")
}

// guestAccount is a granted account as Crude in the clean room sees it: the
// same connection, sent to the relay, with no credential. A ChatGPT account
// keeps a placeholder token that never refreshes, so the guest sends its
// requests in the ChatGPT form; the relay puts the real token in. Any other
// account sends no authentication.
func guestAccount(account provider.Account, base string) provider.Account {
	out := provider.CloneAccount(account)
	out.APIKey = ""
	out.OAuth = nil
	out.Connection.ProviderURL = base
	out.Connection.Headers = nil
	if out.Connection.AuthType == provider.AuthChatGPT {
		out.OAuth = &provider.OAuthCredentials{AccessToken: "crude-clean-room", ExpiresAt: 4102444800}
		return out
	}
	// The guest sends no authentication at all; the relay adds the
	// account's own headers.
	out.Connection.AuthType, out.Connection.AuthHeader = provider.AuthNone, ""
	return out
}
