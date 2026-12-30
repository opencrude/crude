package accounting

import "time"

// PlanRead distinguishes automatic checks, opening the usage menu and
// inspecting an account's reset offers in Settings.
type PlanRead string

const (
	// PlanBackground checks the selected account for the header.
	PlanBackground PlanRead = "background"
	// PlanSummary refreshes the visible accounts when the menu opens.
	PlanSummary PlanRead = "summary"
	// PlanDetails also loads available reset offers for Settings.
	PlanDetails PlanRead = "details"

	// PlanPollInterval limits background checks across shells.
	PlanPollInterval = 5 * time.Minute
	// PlanFreshFor coalesces menu reads of the same account.
	PlanFreshFor = 30 * time.Second
	// PlanReadFloor absorbs repeated refresh clicks and simultaneous resets.
	PlanReadFloor = 5 * time.Second
)

// PlanUsage is an account's allowance or spending as the provider
// reports it: how much of each usage window is used, when each window
// resets, the account's credits and the usage resets it can redeem. It is a
// read at one moment, not a live counter.
type PlanUsage struct {
	// Plan is the provider's plan name ("plus", "pro", ...), or "".
	Plan string `json:"plan,omitempty"`
	// Allowed reports whether ordinary included usage is allowed now.
	// AllowedKnown is false when the provider did not say.
	Allowed      bool `json:"allowed,omitempty"`
	AllowedKnown bool `json:"allowed_known,omitempty"`
	LimitReached bool `json:"limit_reached,omitempty"`
	// LimitReason distinguishes a plan limit from a workspace spending restriction.
	LimitReason  string     `json:"limit_reason,omitempty"`
	SpendReached bool       `json:"spend_reached,omitempty"`
	Monthly      *PlanSpend `json:"monthly,omitempty"`
	// Windows are the main limit's windows, shortest first.
	Windows []PlanWindow `json:"windows,omitempty"`
	// Limits are further named limits, for example for one model family.
	Limits  []PlanLimit  `json:"limits,omitempty"`
	Credits *PlanCredits `json:"credits,omitempty"`
	// Meters keep key, service and session figures separate. Notice explains
	// a partial reading without discarding the figures the service did send.
	Meters []PlanMeter `json:"meters,omitempty"`
	Notice string      `json:"notice,omitempty"`
	Resets PlanResets  `json:"resets"`
	ReadAt time.Time   `json:"read_at"`
}

// NextChange returns the first reported reset or expiry after this reading.
// Ignore dates already past in the reply: they must not trigger a read loop.
func (u PlanUsage) NextChange() time.Time {
	var next time.Time
	consider := func(at time.Time) {
		if at.After(u.ReadAt) && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	for _, w := range u.Windows {
		consider(w.ResetsAt)
	}
	for _, limit := range u.Limits {
		for _, w := range limit.Windows {
			consider(w.ResetsAt)
		}
	}
	if u.Monthly != nil {
		consider(u.Monthly.ResetsAt)
	}
	for _, meter := range u.Meters {
		consider(meter.ResetsAt)
	}
	for _, offer := range u.Resets.Offers {
		consider(offer.ExpiresAt)
	}
	return next
}

// PlanMeter is one reported pool or period. Decimal strings preserve currency
// precision. Empty amounts and a nil percentage mean unknown, not zero.
type PlanMeter struct {
	Name        string    `json:"name"`
	Unit        string    `json:"unit,omitempty"`
	Used        string    `json:"used,omitempty"`
	Limit       string    `json:"limit,omitempty"`
	Remaining   string    `json:"remaining,omitempty"`
	UsedPercent *float64  `json:"used_percent,omitempty"`
	Period      string    `json:"period,omitempty"`
	ResetsAt    time.Time `json:"resets_at,omitzero"`
	State       string    `json:"state,omitempty"`
}

// PlanSpend is the individual spending limit reported by a workspace.
// Amounts are decimal strings, not floating point currency estimates.
type PlanSpend struct {
	Unit             string    `json:"unit,omitempty"`
	Used             string    `json:"used"`
	Limit            string    `json:"limit"`
	Remaining        string    `json:"remaining,omitempty"`
	RemainingPercent int       `json:"remaining_percent"`
	ResetsAt         time.Time `json:"resets_at"`
}

// PlanWindow is one rolling usage window of a limit.
type PlanWindow struct {
	UsedPercent int `json:"used_percent"`
	// Minutes is the window length, or 0 when unknown.
	Minutes  int       `json:"minutes,omitempty"`
	ResetsAt time.Time `json:"resets_at"`
}

// PlanLimit is a named limit beside the main one.
type PlanLimit struct {
	Name         string       `json:"name"`
	Allowed      bool         `json:"allowed,omitempty"`
	LimitReached bool         `json:"limit_reached,omitempty"`
	Windows      []PlanWindow `json:"windows,omitempty"`
}

// PlanCredits is the account's purchased credit balance.
type PlanCredits struct {
	HasCredits bool   `json:"has_credits,omitempty"`
	Unlimited  bool   `json:"unlimited,omitempty"`
	Balance    string `json:"balance,omitempty"`
}

// PlanResets lists the usage resets the account can redeem. Known is false
// when the provider did not report them.
type PlanResets struct {
	Known     bool             `json:"known,omitempty"`
	Available int              `json:"available,omitempty"`
	Offers    []PlanResetOffer `json:"offers,omitempty"`
}

// PlanResetOffer is one redeemable usage reset.
type PlanResetOffer struct {
	ID          string    `json:"id"`
	Title       string    `json:"title,omitempty"`
	Description string    `json:"description,omitempty"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// PlanResetOutcome is the provider's answer to a redeem request.
type PlanResetOutcome string

const (
	// PlanResetDone reset at least one usage window.
	PlanResetDone PlanResetOutcome = "reset"
	// PlanResetNothing found no used window to reset; no reset was spent.
	PlanResetNothing PlanResetOutcome = "nothing_to_reset"
	// PlanResetNoCredit found no reset to redeem.
	PlanResetNoCredit PlanResetOutcome = "no_credit"
	// PlanResetAlreadyRedeemed means this request was already applied.
	PlanResetAlreadyRedeemed PlanResetOutcome = "already_redeemed"
)

// PlanResetResult is the outcome of one redeem request.
type PlanResetResult struct {
	Outcome      PlanResetOutcome `json:"outcome"`
	WindowsReset int              `json:"windows_reset,omitempty"`
}

// WhenText is the one written form of a plan or quota time, such as a reset
// or a read: "at 15:04" today, "on Mon 2 Jan 15:04" on another day of this
// year, and "on 2 Jan 2027 15:04" in another year, in the local zone.
func WhenText(at, now time.Time) string {
	at, now = at.Local(), now.Local()
	if ay, am, ad := at.Date(); ay == now.Year() && am == now.Month() && ad == now.Day() {
		return "at " + at.Format("15:04")
	}
	if at.Year() != now.Year() {
		return "on " + at.Format("2 Jan 2006 15:04")
	}
	return "on " + at.Format("Mon 2 Jan 15:04")
}
