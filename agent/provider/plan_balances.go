package provider

import (
	"encoding/json"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"crude/types/accounting"
)

// Some services send decimals as strings. Never pass arbitrary strings,
// unbounded exponents, NaN or the raw reply through to a view.
var billingUnit = regexp.MustCompile(`^[A-Za-z]{1,24}$`)
var planNumber = regexp.MustCompile(`^-?[0-9]{1,24}(\.[0-9]{1,24})?([eE][+-]?[0-9]{1,2})?$`)

type amount string

func (v *amount) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*v = ""
		return nil
	}
	var n json.Number
	if json.Unmarshal(b, &n) != nil || !planNumber.MatchString(n.String()) {
		return errPlanRead
	}
	*v = amount(n)
	return nil
}

// Subtract exact decimals, including overdrawn balances. Keep enough digits
// for the input scale, not a billing estimate rounded to cents.
func difference(a, b amount) string {
	x, _ := new(big.Rat).SetString(string(a))
	y, _ := new(big.Rat).SetString(string(b))
	scale := func(v amount) int {
		n, e, _ := strings.Cut(strings.ToLower(string(v)), "e")
		exp, _ := strconv.Atoi(e)
		_, frac, _ := strings.Cut(n, ".")
		return max(0, len(frac)-exp)
	}
	return x.Sub(x, y).FloatString(max(scale(a), scale(b)))
}

func money(name, unit string, used, limit, left amount) accounting.PlanMeter {
	m := accounting.PlanMeter{Name: name, Unit: unit, Used: string(used), Limit: string(limit), Remaining: string(left)}
	if limit != "" && left != "" {
		cap, _ := strconv.ParseFloat(string(limit), 64)
		remaining, _ := strconv.ParseFloat(string(left), 64)
		if cap > 0 {
			m.UsedPercent = new(math.Round(10000*max(0, cap-remaining)/cap) / 100)
		}
	}
	return m
}

func decodeBalances(u *accounting.PlanUsage, body []byte) error {
	var d struct {
		Available *bool `json:"is_available"`
		Infos     []struct {
			Currency string `json:"currency"`
			Balance  amount `json:"total_balance"`
		} `json:"balance_infos"`
	}
	if json.Unmarshal(body, &d) != nil || len(d.Infos) > 2 {
		return errPlanRead
	}
	if d.Available != nil {
		u.AllowedKnown, u.Allowed = true, *d.Available
	}
	for _, v := range d.Infos {
		if v.Balance == "" || v.Currency != "USD" && v.Currency != "CNY" {
			return errPlanRead
		}
		u.Meters = append(u.Meters, money("Balance", v.Currency, "", "", v.Balance))
	}
	return nil
}

func decodeAvailable(u *accounting.PlanUsage, body []byte, unit string) error {
	var d struct {
		Status *bool `json:"status"`
		Code   int   `json:"code"`
		Data   struct {
			Balance amount `json:"available_balance"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &d) != nil || d.Status != nil && !*d.Status || d.Code != 0 || d.Data.Balance == "" {
		return errPlanRead
	}
	u.Meters = []accounting.PlanMeter{money("Balance", unit, "", "", d.Data.Balance)}
	return nil
}

func decodeCredits(u *accounting.PlanUsage, body []byte, unit string) error {
	var d struct {
		Data struct {
			Credits    amount `json:"total_credits"`
			Usage      amount `json:"total_usage"`
			Grants     amount `json:"grant_credits"`
			GrantUsage amount `json:"grant_usage"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &d) != nil || d.Data.Credits == "" || d.Data.Usage == "" {
		return errPlanRead
	}
	v := d.Data
	u.Meters = []accounting.PlanMeter{money("Account", unit, v.Usage, "", amount(difference(v.Credits, v.Usage)))}
	if v.Grants != "" && v.GrantUsage != "" {
		u.Meters = append(u.Meters, money("Grants", unit, v.GrantUsage, v.Grants, amount(difference(v.Grants, v.GrantUsage))))
	}
	return nil
}

func decodeKeyUsage(u *accounting.PlanUsage, body []byte, unit string) error {
	var d struct {
		Data struct {
			Usage     amount `json:"usage"`
			Limit     amount `json:"limit"`
			Remaining amount `json:"limit_remaining"`
			Reset     string `json:"limit_reset"`
			Free      bool   `json:"is_free_tier"`
			Requests  *struct {
				Used      amount `json:"used"`
				Limit     amount `json:"limit"`
				Remaining amount `json:"remaining"`
			} `json:"free_model_daily_requests"`
			Budgets []struct {
				Scope     string    `json:"scope"`
				Used      amount    `json:"spend_usd"`
				Limit     amount    `json:"limit_usd"`
				Remaining amount    `json:"remaining_usd"`
				Period    string    `json:"reset_interval"`
				Reset     time.Time `json:"resets_at"`
			} `json:"budgets"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &d) != nil || d.Data.Usage == "" || len(d.Data.Budgets) > 32 {
		return errPlanRead
	}
	k := d.Data
	if k.Free {
		u.Plan = "Free"
	}
	period := func(s string) string {
		switch s {
		case "daily", "weekly", "monthly":
			return s
		}
		return ""
	}
	// Lifetime usage need not equal spending in the current reset window.
	u.Meters = []accounting.PlanMeter{money("Key total", unit, k.Usage, "", "")}
	hasLimit := false
	for _, b := range k.Budgets {
		if b.Used == "" || b.Limit == "" || b.Remaining == "" {
			return errPlanRead
		}
		name := map[string]string{"member": "Member", "workspace": "Workspace", "api_key": "Key budget", "key_limit": "Key limit", "workspace_default_member": "Default member", "workspace_default_key": "Default key"}[b.Scope]
		if name == "" {
			name = "Budget"
		}
		hasLimit = hasLimit || b.Scope == "key_limit"
		m := money(name, unit, b.Used, b.Limit, b.Remaining)
		m.Period, m.ResetsAt = period(b.Period), b.Reset
		u.Meters = append(u.Meters, m)
	}
	if !hasLimit && (k.Limit != "" || k.Remaining != "") {
		m := money("Key limit", unit, "", k.Limit, k.Remaining)
		m.Period = period(k.Reset)
		if k.Limit != "" && k.Remaining != "" {
			m.Used = difference(k.Limit, k.Remaining)
		}
		u.Meters = append(u.Meters, m)
	}
	if free := k.Requests; free != nil {
		if free.Used == "" || free.Limit == "" || free.Remaining == "" {
			return errPlanRead
		}
		m := money("Free models", "requests", free.Used, free.Limit, free.Remaining)
		m.Period = "daily"
		u.Meters = append(u.Meters, m)
	}
	return nil
}

func decodeAllowance(u *accounting.PlanUsage, body []byte, unit string) error {
	type window struct {
		Remaining *float64  `json:"remaining_percent"`
		Reset     time.Time `json:"resets_at"`
	}
	var d struct {
		Included struct {
			Balance   amount `json:"balance_usd"`
			Allowance amount `json:"allowance_usd"`
			Period    struct {
				Until time.Time `json:"until"`
			} `json:"period"`
			Session *window `json:"session"`
			Weekly  *window `json:"weekly"`
		} `json:"included"`
		Purchased struct {
			Balance amount `json:"balance_usd"`
		} `json:"purchased"`
	}
	if json.Unmarshal(body, &d) != nil {
		return errPlanRead
	}
	v := d.Included
	if v.Balance != "" {
		m := money("Included", unit, "", v.Allowance, v.Balance)
		m.Period, m.ResetsAt = "monthly", v.Period.Until
		if v.Allowance != "" {
			m.Used = difference(v.Allowance, v.Balance)
		}
		u.Meters = append(u.Meters, m)
	}
	for i, w := range []*window{v.Session, v.Weekly} {
		if w == nil {
			continue
		}
		if w.Remaining == nil || *w.Remaining < 0 || *w.Remaining > 100 {
			return errPlanRead
		}
		u.Meters = append(u.Meters, accounting.PlanMeter{Name: []string{"Session", "Weekly"}[i], UsedPercent: new(100 - *w.Remaining), ResetsAt: w.Reset})
	}
	if d.Purchased.Balance != "" {
		u.Meters = append(u.Meters, money("Purchased", unit, "", "", d.Purchased.Balance))
	}
	return nil
}

func decodeTotals(u *accounting.PlanUsage, body []byte, unit string) error {
	var d struct {
		Range  string `json:"range"`
		Totals struct {
			Usage amount `json:"usage_usd"`
		} `json:"totals"`
	}
	if json.Unmarshal(body, &d) != nil || d.Range != "24h" || d.Totals.Usage == "" {
		return errPlanRead
	}
	u.Meters = []accounting.PlanMeter{{Name: "Usage", Period: "24h", Unit: unit, Used: string(d.Totals.Usage)}}
	return nil
}

func decodePlanPercent(u *accounting.PlanUsage, body []byte) error {
	var d struct {
		Status struct {
			Code int `json:"status_code"`
		} `json:"base_resp"`
		Pools []struct {
			Used         string `json:"current_interval_used_percent"`
			End          int64  `json:"end_time"`
			Status       int    `json:"current_interval_status"`
			Weekly       string `json:"current_weekly_used_percent"`
			WeeklyEnd    int64  `json:"weekly_end_time"`
			WeeklyStatus int    `json:"current_weekly_status"`
		} `json:"model_remains"`
	}
	if json.Unmarshal(body, &d) != nil {
		return errPlanRead
	}
	if d.Status.Code == 1003 || d.Status.Code == 1016 {
		return PlanUsageError("Check Plan Usage in the console because this key cannot read the plan.")
	}
	if d.Status.Code != 0 || len(d.Pools) != 1 {
		return errPlanRead
	}
	pool := d.Pools[0]
	for i, text := range []string{pool.Used, pool.Weekly} {
		status := []int{pool.Status, pool.WeeklyStatus}[i]
		if status == 3 || text == "" {
			continue
		}
		digits, ok := strings.CutSuffix(text, "%")
		if !ok || !planNumber.MatchString(digits) {
			return errPlanRead
		}
		pct, err := strconv.ParseFloat(digits, 64)
		if err != nil || pct < 0 || pct > 100 {
			return errPlanRead
		}
		m := accounting.PlanMeter{Name: []string{"5 hours", "Weekly"}[i], UsedPercent: &pct}
		if status == 2 {
			m.State = "exhausted"
		}
		if end := []int64{pool.End, pool.WeeklyEnd}[i]; end > 0 {
			m.ResetsAt = time.UnixMilli(end).UTC()
			if m.ResetsAt.Year() > 9999 {
				return errPlanRead
			}
		}
		u.Meters = append(u.Meters, m)
	}
	return nil
}
