package harness

import (
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/types/accounting"
)

func TestProgramPlanUsesLiveQuotaAndSessionOnly(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offers []string
		left   string
		reads  int
	}{{"quota", []string{"quota"}, "5", 1}, {"push", []string{"quota", "quota-push"}, "2", 0}, {"session", nil, "", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			run := offering(t, tc.offers...)
			base := run.agent.Provider.BaseURL
			account := provider.Account{ID: "program", ProviderID: provider.CustomAgentTemplateID, Connection: provider.Template{Name: "Fake agent", APIStandard: provider.AgentProtocolID, AuthType: provider.AuthNone, ProviderURL: base}}
			manager := provider.NewAccountManager(map[string]provider.Account{account.ID: account}, nil)
			bind := func() *provider.Provider {
				p := &provider.Provider{ID: account.ProviderID}
				if err := account.Connection.Apply(p); err != nil {
					t.Fatal(err)
				}
				if err := manager.Bind(p, account.ID); err != nil {
					t.Fatal(err)
				}
				return p
			}
			run.agent.Provider = bind()
			if _, err := bind().PlanUsage(t.Context(), accounting.PlanSummary); err == nil {
				t.Fatal("a disconnected program returned usage")
			}
			run.turn(turnContext(t), nil, "please report usage", "")
			for _, kind := range []accounting.PlanRead{accounting.PlanSummary, accounting.PlanDetails, accounting.PlanBackground} {
				u, err := bind().PlanUsage(t.Context(), kind)
				if err != nil || u.ReadAt.IsZero() {
					t.Fatal(err)
				}
				if tc.left != "" {
					if len(u.Meters) != 4 || u.Meters[0].Remaining != tc.left || u.Meters[0].UsedPercent == nil || *u.Meters[0].UsedPercent != 42.5 || u.Meters[0].ResetsAt.IsZero() {
						t.Fatal("quota did not arrive")
					}
					u.Meters = u.Meters[1:]
				} else if !strings.Contains(u.Notice, "session") {
					t.Fatal("session figures look like account totals")
				}
				if len(u.Meters) != 3 || u.Meters[0].Used != "42" || u.Meters[0].Limit != "2000" || u.Meters[1].Unit != "EUR" || u.Meters[1].Used != "0.25" || u.Meters[2].Used != "123" {
					t.Fatal("wrong session figures")
				}
			}
			if len(logValues(t, run.logPath, "quota")) != tc.reads || len(promptsOf(t, run)) != 1 {
				t.Fatal("usage started a prompt or repeated a quota read")
			}
		})
	}
}
