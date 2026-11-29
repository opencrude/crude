package sessionsettings

import (
	"slices"
	"testing"

	"crude/agent/provider"
	"crude/tui/theme"
	"crude/types/setting"
)

// Session settings offer the same speeds as Settings: only what the role's
// account can send, with the inherited speed named.
func TestSessionSpeedChoicesFollowTheAccount(t *testing.T) {
	for _, tc := range []struct {
		standard, inherited string
		want                []string
	}{
		{"openai-responses", "", []string{"Inherit", "Standard", "Fast", "Ultrafast", "Flex"}},
		{"openai", "flex", []string{"Inherit (Flex)", "Standard", "Fast", "Flex"}},
		{"anthropic", "fast", []string{"Inherit (Fast)", "Standard", "Fast"}},
	} {
		t.Run(tc.standard, func(t *testing.T) {
			base := setting.Settings{Agents: setting.Agents{Categories: map[string]setting.Category{
				"default": {AccountID: "work", Model: "main", ServiceTier: tc.inherited},
			}}}
			screen := New(theme.DefaultDark(), base, base, nil)
			screen.ConfigureAccounts(map[string]provider.Account{"work": {ID: "work", ProviderID: "openai", Label: "Work", APIKey: "secret",
				Connection: provider.Template{ProviderURL: "https://work.example.invalid/v1", APIStandard: tc.standard, AuthType: provider.AuthProtocol}}})
			screen.openRole("default")
			var got []string
			for _, option := range screen.formModel.Field(fieldServiceTier).Options {
				got = append(got, option.Label)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("speeds = %v, want %v", got, tc.want)
			}
		})
	}
}
