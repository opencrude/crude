package settingspages

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/ui"
	"crude/types/accounting"
)

// A subscription account (ChatGPT sign-in) reports its plan usage: how much
// of each usage window is used, when each window resets, and the usage resets
// the account can redeem. The account editor shows it and redeems a reset.
// The core holds the sign-in, so only a saved account is read.

// ManageUsageMsg asks the shell to show the provider's usage link.
type ManageUsageMsg struct {
	Target    *Model
	AccountID string
}

// PlanUsageRequestMsg asks the shell to read a saved account's plan usage.
type PlanUsageRequestMsg struct {
	Target     *Model
	AccountID  string
	Generation uint64
}

// PlanUsageResultMsg delivers a plan usage read. Problem is a complete user
// sentence when the read failed.
type PlanUsageResultMsg struct {
	Target     *Model
	AccountID  string
	Generation uint64
	Usage      accounting.PlanUsage
	Problem    string
}

// PlanResetRequestMsg asks the shell to redeem one usage reset. RequestID is
// the provider's idempotency key: a repeated request spends no second reset.
type PlanResetRequestMsg struct {
	Target     *Model
	AccountID  string
	RequestID  string
	OfferID    string
	Generation uint64
}

// PlanResetResultMsg delivers the outcome of a redeem request.
type PlanResetResultMsg struct {
	Target     *Model
	AccountID  string
	Generation uint64
	Result     accounting.PlanResetResult
	Problem    string
}

// PlanResetPrompt is the decision the user confirms before a usage reset is
// spent: the account, the reset it spends and how many the account has.
type PlanResetPrompt struct {
	AccountID      string
	OfferID        string
	Title          string
	First          bool
	ReadGeneration uint64
	Available      int
	ExpiresAt      time.Time
}

// planUsageState is the open account editor's plan usage. It belongs to one
// account; opening or leaving an editor replaces it.
type planUsageState struct {
	accountID string
	readGen   uint64
	resetGen  uint64
	reading   bool
	resetting bool
	usage     *accounting.PlanUsage
	offerID   string
	problem   string
	// outcome is the last reset's result sentence; failed marks a problem.
	outcome string
	failed  bool
}

const (
	fieldPlanSummary = "plan-summary"
	fieldPlanCredits = "plan-credits"
	fieldPlanResets  = "plan-resets"
	fieldPlanOffer   = "plan-reset-choice"
	fieldPlanOutcome = "plan-reset-outcome"

	actionPlanRefresh      = "settings.plan.refresh"
	actionPlanManage       = "settings.plan.manage"
	actionPlanReset        = "settings.plan.reset"
	actionPlanResetConfirm = "settings.plan.confirm-reset"
)

// planUsageShown reports whether the open editor's account reports plan
// usage through its saved connection.
func (m *Model) planUsageShown() bool {
	if m.accountEditor == nil {
		return false
	}
	connection := m.accountEditor.draft.Connection
	return provider.PlanUsageSupported(connection)
}

// planUsageReadable reports whether the editor shows the saved account's
// connection and sign-in, which is what the core reads.
func (m *Model) planUsageReadable() bool {
	if !m.planUsageShown() || m.accountEditor.isNew {
		return false
	}
	draft := m.accountEditor.draft
	saved, ok := m.accounts[draft.ID]
	if !ok || saved.Connection.AuthType != draft.Connection.AuthType {
		return false
	}
	if saved.Connection.AuthType == provider.AuthChatGPT && saved.OAuth == nil {
		return false
	}
	if saved.Connection.AuthType != provider.AuthChatGPT && saved.Connection.APIStandard != provider.AgentProtocolID && (saved.APIKey == "" || saved.APIKey != draft.APIKey) {
		return false
	}
	return saved.Connection.ProviderURL == draft.Connection.ProviderURL &&
		saved.Connection.APIStandard == draft.Connection.APIStandard &&
		reflect.DeepEqual(saved.OAuth, draft.OAuth)
}

// resetPlanUsage drops the plan usage of a closed or replaced editor; a late
// result for it becomes inert.
func (m *Model) resetPlanUsage() {
	m.planUsage = planUsageState{}
	if m.accountEditor != nil {
		m.planUsage.accountID = m.accountEditor.draft.ID
	}
}

// readPlanUsage starts a read of the open editor's plan usage.
func (m *Model) readPlanUsage() tea.Cmd {
	if !m.planUsageReadable() || m.planUsage.reading || m.planUsage.resetting {
		return nil
	}
	id := m.accountEditor.draft.ID
	if m.planUsage.accountID != id {
		m.planUsage = planUsageState{accountID: id}
	}
	m.planUsage.reading, m.planUsage.problem = true, ""
	m.planUsage.readGen = nextAccountRequest.Add(1)
	msg := PlanUsageRequestMsg{Target: m, AccountID: id, Generation: m.planUsage.readGen}
	m.refreshPlanRows()
	return func() tea.Msg { return msg }
}

// AcceptsPlanUsage checks the same saved account and request generation
// before either the editor or the header uses a reading.
func (m *Model) AcceptsPlanUsage(msg PlanUsageResultMsg) bool {
	return msg.Target == m && msg.Generation != 0 && msg.Generation == m.planUsage.readGen &&
		msg.AccountID == m.planUsage.accountID && m.planUsage.reading
}

func (m *Model) applyPlanUsage(msg PlanUsageResultMsg) tea.Cmd {
	if !m.AcceptsPlanUsage(msg) {
		return nil
	}
	state := &m.planUsage
	state.reading = false
	if msg.Problem != "" {
		state.problem = msg.Problem
	} else {
		usage := msg.Usage
		usage.Resets.Offers = slices.Clone(usage.Resets.Offers)
		slices.SortStableFunc(usage.Resets.Offers, func(a, b accounting.PlanResetOffer) int {
			switch {
			case a.ExpiresAt.IsZero() && !b.ExpiresAt.IsZero():
				return 1
			case b.ExpiresAt.IsZero() && !a.ExpiresAt.IsZero():
				return -1
			default:
				return a.ExpiresAt.Compare(b.ExpiresAt)
			}
		})
		usage.Resets.Offers = usage.Resets.Offers[:min(max(0, usage.Resets.Available), len(usage.Resets.Offers))]
		state.offerID = ""
		if len(usage.Resets.Offers) > 0 {
			state.offerID = usage.Resets.Offers[0].ID
		}
		state.usage, state.problem = &usage, ""
	}
	m.refreshPlanRows()
	return nil
}

// planResetPrompt binds the confirmation to one offer from this exact read.
func (m *Model) planResetPrompt() (PlanResetPrompt, bool) {
	state := m.planUsage
	if !m.planUsageReadable() || state.reading || state.resetting || state.problem != "" || m.authWaitingID != "" || state.usage == nil || state.accountID != m.accountEditor.draft.ID {
		return PlanResetPrompt{}, false
	}
	resets := state.usage.Resets
	if !resets.Known || resets.Available <= 0 {
		return PlanResetPrompt{}, false
	}
	prompt := PlanResetPrompt{AccountID: state.accountID, Available: resets.Available, ReadGeneration: state.readGen}
	for i, offer := range resets.Offers {
		if offer.ID == state.offerID {
			prompt.OfferID, prompt.ExpiresAt, prompt.First = offer.ID, offer.ExpiresAt, i == 0
			prompt.Title = mapDefault(offer.Title, "Full reset")
			return prompt, offer.ExpiresAt.IsZero() || offer.ExpiresAt.After(time.Now())
		}
	}
	return prompt, len(resets.Offers) == 0 && state.offerID == ""
}

// redeemPlanReset spends the confirmed reset when it is still the one the
// editor offers. Each confirmation gets one new request ID.
func (m *Model) redeemPlanReset(confirmed PlanResetPrompt) tea.Cmd {
	current, ok := m.planResetPrompt()
	if !ok || current != confirmed {
		return nil
	}
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		m.planUsage.outcome, m.planUsage.failed = "Could not prepare the reset request. Try again.", true
		m.refreshPlanRows()
		return nil
	}
	state := &m.planUsage
	state.resetting, state.outcome, state.failed = true, "", false
	state.resetGen = nextAccountRequest.Add(1)
	msg := PlanResetRequestMsg{Target: m, AccountID: confirmed.AccountID, RequestID: "crude-" + hex.EncodeToString(key[:]), OfferID: confirmed.OfferID, Generation: state.resetGen}
	m.refreshPlanRows()
	return func() tea.Msg { return msg }
}

func (m *Model) applyPlanReset(msg PlanResetResultMsg) tea.Cmd {
	state := &m.planUsage
	if msg.Target != m || msg.Generation == 0 || msg.Generation != state.resetGen || msg.AccountID != state.accountID {
		return nil
	}
	state.resetting = false
	state.outcome, state.failed = msg.outcomeValue(), msg.Problem != ""
	// The reset changes the usage and the reset count either way; an
	// uncertain outcome is resolved only by reading them again.
	if cmd := m.readPlanUsage(); cmd != nil {
		return cmd
	}
	m.refreshPlanRows()
	return nil
}

// outcomeValue is the short Last reset value; Sentence is the full notice.
func (msg PlanResetResultMsg) outcomeValue() string {
	if msg.Problem != "" {
		return msg.Problem
	}
	switch msg.Result.Outcome {
	case accounting.PlanResetDone:
		switch msg.Result.WindowsReset {
		case 0:
			return "Used. The limits are free again."
		case 1:
			return "Used. 1 limit is free again."
		default:
			return fmt.Sprintf("Used. %d limits are free again.", msg.Result.WindowsReset)
		}
	case accounting.PlanResetNothing:
		return "Not used. No limit was used."
	case accounting.PlanResetNoCredit:
		return "Not used. No reset is available."
	case accounting.PlanResetAlreadyRedeemed:
		return "Already used."
	}
	return "Check plan usage for the result."
}

// Sentence states the outcome of the redeem request for the user.
func (msg PlanResetResultMsg) Sentence() string {
	if msg.Problem != "" {
		return msg.Problem
	}
	switch msg.Result.Outcome {
	case accounting.PlanResetDone:
		switch msg.Result.WindowsReset {
		case 0:
			return "The usage reset is used. The limits are free again."
		case 1:
			return "The usage reset is used. 1 limit is free again."
		default:
			return fmt.Sprintf("The usage reset is used. %d limits are free again.", msg.Result.WindowsReset)
		}
	case accounting.PlanResetNothing:
		return "No limit was used, so no usage reset was spent."
	case accounting.PlanResetNoCredit:
		return "The account has no usage reset to use."
	case accounting.PlanResetAlreadyRedeemed:
		return "This usage reset was already used."
	}
	return "Check plan usage to see the result."
}

// refreshPlanRows rebuilds the editor so the plan rows show the current
// state. The typed draft is stored first, so no edit is lost, and the form
// keeps its focused field by ID.
func (m *Model) refreshPlanRows() {
	if m.accountEditor == nil || len(m.categories) <= catAccounts || m.categories[catAccounts].Form == nil {
		return
	}
	m.storeAccountEditorForm()
	m.rebuildAccountsForm()
}

// planUsageFields presents the saved account's allowance and reset choices.
func (m *Model) planUsageFields(now time.Time) []*ui.FieldState {
	if !m.planUsageShown() {
		return nil
	}
	// A subscription has a plan. Another service has a balance, or limits of
	// its own, under its name.
	subscription := m.accountEditor.draft.Connection.AuthType == provider.AuthChatGPT
	title, label, reading := "Usage and balance", "Service", "Reading usage and balance…"
	if subscription {
		title, label, reading = "Plan usage", "Plan", "Reading plan usage…"
	}
	fields := []*ui.FieldState{ui.SeparatorFieldState("plan-usage", title)}
	state := m.planUsage
	row := func(id, label, value, description string) *ui.FieldState {
		field := ui.ReadOnlyFieldState(id, label, value, description)
		// Every row stays visible while the account is read again, with
		// the shared activity dot in front of its value.
		field.Loading = state.reading && state.accountID == m.accountEditor.draft.ID
		fields = append(fields, field)
		return field
	}
	manage := ui.ActionFieldState("plan-manage", "Manage in ChatGPT", actionPlanManage, "Check usage, credits and billing in ChatGPT.")
	if !m.planUsageReadable() {
		row(fieldPlanSummary, label, "Save the account to see its usage.", "Crude reads the usage with the saved account.")
		return fields
	}
	if state.accountID != m.accountEditor.draft.ID {
		state = planUsageState{}
	}
	usage := state.usage
	switch {
	case usage == nil && state.problem != "":
		row(fieldPlanSummary, label, "Not read", "Refresh usage reads it again.").Errors = []string{state.problem}
		return fields
	case usage == nil && state.reading && subscription:
		// The first read shows the rows that every plan reports.
		row(fieldPlanSummary, label, reading, "The account reports its usage limits and usage resets.")
		row("plan-window-0", "Usage limits", "Reading…", "A limit frees itself when its window resets. A usage reset frees it now.")
		row(fieldPlanCredits, "Credits", "Reading…", "Check extra usage and billing in ChatGPT.")
		row(fieldPlanResets, "Usage resets", "Reading…", "Each reset restores the limits that it covers. You can use it only once.")
		return append(fields, manage)
	case usage == nil:
		row(fieldPlanSummary, label, reading, "The service reports what is left.")
		return fields
	}
	summary := planName(usage.Plan)
	if !subscription && usage.Plan == "" {
		summary = provider.PlanServiceName(m.accountEditor.draft.Connection)
	}
	if usage.LimitReached || usage.AllowedKnown && !usage.Allowed {
		summary += " · limit reached"
	}
	if !usage.ReadAt.IsZero() {
		summary += " · read " + accounting.WhenText(usage.ReadAt, now)
	}
	plan := row(fieldPlanSummary, label, summary, "Refresh usage reads it again.")
	if state.problem != "" {
		plan.Errors = []string{state.problem}
	}
	if usage.Notice != "" {
		plan.Description, plan.DescriptionImportant = usage.Notice, true
	}
	if reason := planLimitReason(usage); reason != "" {
		plan.Description, plan.DescriptionImportant = reason, true
	}
	// Like Codex, the bar and percentage both describe the allowance left.
	used := func(field *ui.FieldState, window accounting.PlanWindow) {
		field.Progress = &ui.FieldProgress{Done: int64(100 - window.UsedPercent), Total: 100}
		field.Description = fmt.Sprintf("%d%% used. %s", window.UsedPercent, field.Value.String())
	}
	for index, window := range usage.Windows {
		used(row(fmt.Sprintf("plan-window-%d", index), PlanWindowName(window.Minutes)+" limit", PlanWindowValue(window, now),
			"A limit frees itself when its window resets. A usage reset frees it now."), window)
	}
	for index, limit := range usage.Limits {
		if len(limit.Windows) == 0 {
			status := "No usage reported"
			if limit.LimitReached {
				status = "Limit reached"
			} else if !limit.Allowed {
				status = "Unavailable"
			}
			row(fmt.Sprintf("plan-limit-%d", index), limit.Name, status, "This limit applies separately from your plan.")
		}
		for windowIndex, window := range limit.Windows {
			value := PlanWindowValue(window, now)
			if len(limit.Windows) > 1 || window.Minutes > 0 {
				value = PlanWindowName(window.Minutes) + ": " + value
			}
			used(row(fmt.Sprintf("plan-limit-%d-%d", index, windowIndex), limit.Name, value, "A separate limit, for example for one model family."), window)
		}
	}
	for index, meter := range usage.Meters {
		label := meter.Name
		if meter.Period != "" {
			label += " · " + meter.Period
		}
		value := PlanMeterValue(meter)
		if !meter.ResetsAt.IsZero() {
			value += " · resets " + accounting.WhenText(meter.ResetsAt, now)
		}
		field := row(fmt.Sprintf("plan-meter-%d", index), label, value, "The service reports this amount.")
		if meter.UsedPercent != nil {
			field.Progress = &ui.FieldProgress{Done: int64(100 - min(100, max(0, *meter.UsedPercent))), Total: 100}
		}
	}
	if credits := usage.Credits; credits != nil {
		value := "Unlimited"
		if !credits.Unlimited {
			value = credits.Balance
			if !credits.HasCredits {
				value = "None available"
			} else if value == "" {
				value = "Available"
			}
		}
		row(fieldPlanCredits, "Credits", value, "Check extra usage and billing in ChatGPT.")
	}
	if spend := usage.Monthly; spend != nil {
		unit := mapDefault(spend.Unit, "credits")
		amount := fmt.Sprintf("%s of %s %s used", spend.Used, spend.Limit, unit)
		limit := row("plan-monthly", "Monthly limit", amount, "Your workspace sets this spending limit.")
		if spend.RemainingPercent >= 0 {
			limit.Progress = &ui.FieldProgress{Done: int64(spend.RemainingPercent), Total: 100}
		}
		var details []string
		if spend.Remaining != "" {
			details = append(details, spend.Remaining+" "+unit+" left.")
		}
		if !spend.ResetsAt.IsZero() {
			details = append(details, "Resets "+accounting.WhenText(spend.ResetsAt, now)+".")
		}
		if len(details) > 0 {
			limit.Description, limit.DescriptionImportant = strings.Join(details, " "), true
		}
	}
	if usage.Resets.Known {
		row(fieldPlanResets, "Usage resets", planResetsValue(usage.Resets, state.resetting, now),
			"Each reset restores the limits that it covers. You can use it only once.")
		if len(usage.Resets.Offers) > 0 {
			var options []ui.FormOption
			for i, offer := range usage.Resets.Offers {
				expiry := "Does not expire"
				if !offer.ExpiresAt.IsZero() {
					expiry = "Expires " + accounting.WhenText(offer.ExpiresAt, now)
				}
				options = append(options, ui.FormOption{ID: offer.ID, Label: fmt.Sprintf("%d. %s", i+1, mapDefault(offer.Title, "Full reset")), Detail: expiry})
			}
			choice := ui.SelectFieldState(fieldPlanOffer, "Reset to use", state.offerID, options, "Choose a reset. The next step asks you to confirm.")
			choice.Disabled = state.reading || state.resetting || state.problem != ""
			describeOffer(choice, usage.Resets.Offers)
			fields = append(fields, choice)
		}
	}
	if subscription {
		fields = append(fields, manage)
	}
	// The outcome follows the count, so a focused row above it keeps its place.
	if state.outcome != "" {
		outcome := row(fieldPlanOutcome, "Last reset", state.outcome, "The result of the last usage reset in this editor.")
		if state.failed {
			outcome.Errors = []string{state.outcome}
		}
	}
	return fields
}

func describeOffer(field *ui.FieldState, offers []accounting.PlanResetOffer) {
	for i, offer := range offers {
		if field.Value.String() == offer.ID {
			field.Description = strings.TrimSpace(field.Options[i].Detail + ". " + offer.Description)
			field.DescriptionImportant = true
			return
		}
	}
}

func planLimitReason(usage *accounting.PlanUsage) string {
	switch usage.LimitReason {
	case "workspace_owner_credits_depleted":
		return "Your workspace has no credits left. Check billing in ChatGPT."
	case "workspace_member_credits_depleted":
		return "Your workspace has no credits left. Contact the workspace owner."
	case "workspace_owner_usage_limit_reached":
		return "Your workspace reached its usage limit. Check billing in ChatGPT."
	case "workspace_member_usage_limit_reached":
		return "Your workspace reached its usage limit. Contact the workspace owner."
	}
	if usage.SpendReached {
		return "You reached the spending limit for this workspace."
	}
	return ""
}

func planName(plan string) string {
	plan = strings.TrimSpace(plan)
	// Codex plan identifiers do not always match the customer-facing tier.
	switch strings.ToLower(plan) {
	case "prolite":
		return "Pro 100"
	case "pro":
		return "Pro 200"
	case "promax":
		return "Pro 500"
	case "team", "self_serve_business_usage_based":
		return "Business"
	case "self_serve_business_prolite":
		return "Business Premium"
	case "enterprise_cbp_automation":
		return "Enterprise (Automation)"
	case "business", "enterprise_cbp_usage_based", "ent26", "hc_consumption", "finserv", "law":
		return "Enterprise"
	case "sci":
		return "Academic Researchers"
	case "sci_plus":
		return "Academic Researchers Plus"
	case "edu_plus":
		return "Edu Plus"
	case "edu_pro":
		return "Edu Pro"
	case "k12":
		return "K–12"
	}
	if plan == "" {
		return "Subscription"
	}
	runes := []rune(strings.ReplaceAll(plan, "_", " "))
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

// PlanWindowName names a usage window by its length: "5-hour", "Weekly".
func PlanWindowName(minutes int) string {
	const day, week = 24 * 60, 7 * 24 * 60
	switch {
	case minutes <= 0:
		return "Usage"
	case minutes == week:
		return "Weekly"
	case minutes == day:
		return "Daily"
	case minutes%week == 0:
		return fmt.Sprintf("%d-week", minutes/week)
	case minutes%day == 0:
		return fmt.Sprintf("%d-day", minutes/day)
	case minutes%60 == 0:
		return fmt.Sprintf("%d-hour", minutes/60)
	}
	return fmt.Sprintf("%d-minute", minutes)
}

// PlanWindowValue states what is left of a window and when it is full again.
func PlanWindowValue(window accounting.PlanWindow, now time.Time) string {
	value := fmt.Sprintf("%d%% left", 100-window.UsedPercent)
	switch {
	case window.ResetsAt.IsZero():
	case !window.ResetsAt.After(now):
		value += " · resets now"
	default:
		value += " · resets " + accounting.WhenText(window.ResetsAt, now)
	}
	return value
}

func planResetsValue(resets accounting.PlanResets, resetting bool, now time.Time) string {
	if resetting {
		return "Using a usage reset…"
	}
	if resets.Available <= 0 {
		return "None available"
	}
	value := fmt.Sprintf("%d available", resets.Available)
	var first time.Time
	for _, offer := range resets.Offers {
		if !offer.ExpiresAt.IsZero() && (first.IsZero() || offer.ExpiresAt.Before(first)) {
			first = offer.ExpiresAt
		}
	}
	if !first.IsZero() {
		value += " · next expires " + accounting.WhenText(first, now)
	}
	return value
}

func (s *WorkspaceSettingsSurface) authBarShown() bool {
	edit := s.model.accountEditor
	return s.accountsOpen() && edit != nil && !edit.connecting && edit.draft.Connection.AuthType == provider.AuthChatGPT
}

func (s *WorkspaceSettingsSurface) syncPlanButtons(busy bool) {
	a := s.model.accountEditor.draft
	waiting := s.model.authWaitingID == a.ID
	signedIn := a.OAuth != nil && (a.OAuth.AccessToken != "" || a.OAuth.RefreshToken != "")
	buttons := []ui.ActionBarButton{{Label: "Sign in with ChatGPT", Action: "settings.chatgpt.signin", Variant: ui.VariantPrimary, Enabled: !busy}}
	if waiting {
		buttons = []ui.ActionBarButton{{Label: "Stop sign-in", Action: "settings.chatgpt.stop", Enabled: true}}
	} else if signedIn {
		buttons = []ui.ActionBarButton{{Label: "Reconnect", Action: "settings.chatgpt.signin", Enabled: !busy}, {Label: "Disconnect", Action: "settings.chatgpt.signout", Enabled: !busy}}
		if s.model.planUsageReadable() {
			buttons = append(buttons, ui.ActionBarButton{Label: "Refresh usage", Action: actionPlanRefresh}, ui.ActionBarButton{Label: "Use usage reset", Action: actionPlanReset})
		}
	}
	s.accountAuthBar.SetButtons(buttons...)
	if waiting || !s.model.planUsageReadable() {
		return
	}
	state := s.model.planUsage
	s.accountAuthBar.SetEnabled(actionPlanRefresh, !busy && s.model.planUsageReadable() && !state.reading && !state.resetting)
	_, canReset := s.model.planResetPrompt()
	s.accountAuthBar.SetEnabled(actionPlanReset, !busy && canReset)
}

func (s *WorkspaceSettingsSurface) handlePlanAction(action ui.Action) ui.EventResult {
	if s.model.accountBusy || !s.authBarShown() {
		return ui.EventResult{Handled: true}
	}
	var cmd tea.Cmd
	switch action.ID {
	case actionPlanManage:
		if s.model.planUsageReadable() {
			msg := ManageUsageMsg{Target: s.model, AccountID: s.model.accountEditor.draft.ID}
			cmd = func() tea.Msg { return msg }
		}
	case actionPlanRefresh:
		cmd = s.model.readPlanUsage()
	case actionPlanReset:
		prompt, ok := s.model.planResetPrompt()
		if !ok {
			return ui.EventResult{Handled: true}
		}
		msg := PromptMsg{Target: s.model, Kind: PromptPlanReset, ID: prompt.AccountID, Label: s.model.accountEditor.draft.Label, RelatedCount: prompt.Available, PlanReset: &prompt}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
	case actionPlanResetConfirm:
		confirmed, ok := action.Payload.(PlanResetPrompt)
		if !ok {
			return ui.EventResult{Handled: true}
		}
		cmd = s.model.redeemPlanReset(confirmed)
	}
	s.refreshForm()
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Cmd: cmd}
}

// PlanAmount writes a reported amount as a person does: "$12.50" for money and
// "1200 requests" for a count. Money has cents, and four digits below one.
// It rounds the exact decimal text, and a smaller amount keeps all its digits.
func PlanAmount(value, unit string) string {
	symbol := map[string]string{"USD": "$", "EUR": "€", "GBP": "£", "CNY": "¥"}[unit]
	amount, sign := value, ""
	if rest, ok := strings.CutPrefix(value, "-"); ok {
		amount, sign = rest, "−"
	}
	exact, ok := new(big.Rat).SetString(amount)
	if symbol == "" || !ok || len(amount) > 64 || strings.Trim(amount, "0123456789.") != "" {
		return strings.TrimSpace(value + " " + unit)
	}
	text := exact.FloatString(2)
	if exact.Sign() > 0 && exact.Cmp(big.NewRat(1, 1)) < 0 {
		text = exact.FloatString(4)
		if exact.Cmp(big.NewRat(1, 10000)) < 0 {
			text = amount
		}
		text = strings.TrimSuffix(strings.TrimSuffix(text, "0"), "0")
	}
	return sign + symbol + text
}

// PlanMeterValue formats reported values without assuming that a balance
// means an allowance or that the unit is always money.
func PlanMeterValue(m accounting.PlanMeter) string {
	var parts []string
	amount := func(value string) string { return PlanAmount(value, m.Unit) }
	if m.Remaining != "" {
		parts = append(parts, amount(m.Remaining)+" left")
	}
	if m.Used != "" || m.Limit != "" {
		switch {
		case m.Used != "" && m.Limit != "":
			parts = append(parts, amount(m.Used)+" of "+amount(m.Limit)+" used")
		case m.Used != "":
			parts = append(parts, amount(m.Used)+" used")
		default:
			parts = append(parts, amount(m.Limit)+" limit")
		}
	}
	if m.UsedPercent != nil {
		parts = append(parts, fmt.Sprintf("%g%% left", max(0, 100-*m.UsedPercent)))
	}
	if m.State != "" {
		parts = append(parts, m.State)
	}
	return strings.Join(parts, " · ")
}
