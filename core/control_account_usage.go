package core

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode"

	"crude/agent/provider"
	"crude/core/coreprotocol"
	"crude/types/accounting"
	"crude/types/control"
	"crude/types/setting"
)

type accountReading struct {
	ID      string                `json:"account_id"`
	Name    string                `json:"name,omitempty"`
	Service string                `json:"service,omitempty"`
	Usage   *accounting.PlanUsage `json:"usage,omitempty"`
	Problem string                `json:"problem,omitempty"`
}

// Capture connections on the owner. The two workers share the same saved
// slots, freshness and cancellation as an interactive usage menu read.
func (a *actor) prepareAccountUsage(in control.Request) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var fields map[string]json.RawMessage
	if err := controlDecode(in.Input, &fields); err != nil || fields == nil || len(fields) > 1 {
		return controlFailure(in, control.Invalid, "Use account_ids or pass {} for all accounts.")
	}
	var ids []string
	if len(fields) != 0 {
		if err := json.Unmarshal(fields["account_ids"], &ids); err != nil || len(ids) == 0 || len(ids) > 64 {
			return controlFailure(in, control.Invalid, "Use 1 to 64 account IDs from accounts.list.")
		}
		seen := map[string]bool{}
		for _, id := range ids {
			if id == "" || len(id) > 256 || strings.TrimSpace(id) != id || seen[id] || strings.IndexFunc(id, unicode.IsControl) >= 0 {
				return controlFailure(in, control.Invalid, "Use each exact account ID once.")
			}
			seen[id] = true
		}
	}
	accounts := a.ws.AllAccounts()
	if ids == nil {
		ids = slices.Sorted(maps.Keys(accounts))
	}
	rows := make([]accountReading, len(ids))
	reads := make([]func(context.Context) (accounting.PlanUsage, error), len(ids))
	for i, id := range ids {
		row := &rows[i]
		row.ID = id
		account, ok := accounts[id]
		if !ok {
			row.Problem = "This account is not saved; check accounts.list."
			continue
		}
		row.Name = usageLabel(account, setting.AccountName(accounts, id), "Saved account")
		row.Service = usageLabel(account, provider.PlanServiceName(account.Connection), "Custom service")
		reads[i] = a.ws.PreparePlanUsage(id, accounting.PlanSummary)
	}
	return wrapControlOperation(in, func(ctx context.Context) coreprotocol.Response {
		var wg sync.WaitGroup
		for start := range min(2, len(rows)) {
			wg.Go(func() {
				for i := start; i < len(rows); i += 2 {
					if reads[i] == nil {
						continue
					}
					u, err := reads[i](ctx)
					if err != nil {
						rows[i].Problem = planProblem(err, "Check the saved account because usage is unavailable.")
						continue
					}
					// The Settings editor may already have loaded redeemable offers.
					// Never return their IDs, descriptions or redemption instructions.
					u.Resets.Offers = nil
					account := accounts[rows[i].ID]
					u.Plan = usageLabel(account, u.Plan, "")
					u.LimitReason = usageLabel(account, u.LimitReason, "")
					for j := range u.Limits {
						u.Limits[j].Name = usageLabel(account, u.Limits[j].Name, "Limit")
					}
					if u.Monthly != nil {
						u.Monthly.Unit = usageLabel(account, u.Monthly.Unit, "")
					}
					for j := range u.Meters {
						u.Meters[j].Unit = usageLabel(account, u.Meters[j].Unit, "")
						u.Meters[j].Name = usageLabel(account, u.Meters[j].Name, "Usage")
					}
					rows[i].Usage = &u
				}
			})
		}
		wg.Wait()
		return coreprotocol.Response{ID: in.ID, Value: struct {
			Accounts []accountReading `json:"accounts"`
		}{rows}}
	}, nil)
}

// Account labels can be email addresses. Only display names are useful here,
// never sign-in identifiers, headers, links or echoed credentials.
func usageLabel(account provider.Account, value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 160 || strings.ContainsAny(value, "@/\\") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fallback
	}
	contains := func(s string) bool { return s != "" && strings.Contains(value, s) }
	if contains(account.APIKey) {
		return fallback
	}
	if o := account.OAuth; o != nil && (contains(o.AccessToken) || contains(o.RefreshToken) || contains(o.IDToken) || contains(o.AccountID)) {
		return fallback
	}
	for _, v := range account.Connection.Headers {
		if contains(v) {
			return fallback
		}
	}
	return value
}
