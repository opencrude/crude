package settingspages

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"reflect"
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
	AccountID string
	OfferID   string
	Available int
	ExpiresAt time.Time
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
	problem   string
	// outcome is the last reset's result sentence; failed marks a problem.
	outcome string
	failed  bool
}

const (
	fieldPlanSummary = "plan-summary"
	fieldPlanCredits = "plan-credits"
	fieldPlanResets  = "plan-resets"
	fieldPlanOutcome = "plan-reset-outcome"

	actionPlanRefresh      = "settings.plan.refresh"
	actionPlanReset        = "settings.plan.reset"
	actionPlanResetConfirm = "settings.plan.confirm-reset"
)

// planUsageShown reports whether the open editor's account reports plan
// usage at all: a ChatGPT sign-in on a protocol with plan endpoints.
func (m *Model) planUsageShown() bool {
	if m.accountEditor == nil {
		return false
	}
	connection := m.accountEditor.draft.Connection
	return connection.AuthType == provider.AuthChatGPT && provider.PlanUsageSupported(connection)
}

// planUsageReadable reports whether the editor shows the saved account's
// connection and sign-in, which is what the core reads.
func (m *Model) planUsageReadable() bool {
	if !m.planUsageShown() || m.accountEditor.isNew {
		return false
	}
	draft := m.accountEditor.draft
	saved, ok := m.accounts[draft.ID]
	if !ok || saved.OAuth == nil || saved.Connection.AuthType != provider.AuthChatGPT {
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

func (m *Model) applyPlanUsage(msg PlanUsageResultMsg) tea.Cmd {
	state := &m.planUsage
	if msg.Target != m || msg.Generation == 0 || msg.Generation != state.readGen || msg.AccountID != state.accountID {
		return nil
	}
	state.reading = false
	if msg.Problem != "" {
		state.problem = msg.Problem
	} else {
		usage := msg.Usage
		state.usage, state.problem = &usage, ""
	}
	m.refreshPlanRows()
	return nil
}

// planResetPrompt names the reset a confirmation would spend: the one that
// expires first, so no reset is lost to its expiry.
func (m *Model) planResetPrompt() (PlanResetPrompt, bool) {
	state := m.planUsage
	if !m.planUsageReadable() || state.reading || state.resetting || state.usage == nil || state.accountID != m.accountEditor.draft.ID {
		return PlanResetPrompt{}, false
	}
	resets := state.usage.Resets
	if !resets.Known || resets.Available <= 0 {
		return PlanResetPrompt{}, false
	}
	prompt := PlanResetPrompt{AccountID: state.accountID, Available: resets.Available}
	for _, offer := range resets.Offers {
		if prompt.OfferID == "" || !offer.ExpiresAt.IsZero() && (prompt.ExpiresAt.IsZero() || offer.ExpiresAt.Before(prompt.ExpiresAt)) {
			prompt.OfferID, prompt.ExpiresAt = offer.ID, offer.ExpiresAt
		}
	}
	return prompt, true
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

// planUsageFields are the read-only plan rows of a ChatGPT account.
func (m *Model) planUsageFields(now time.Time) []*ui.FieldState {
	if !m.planUsageShown() {
		return nil
	}
	fields := []*ui.FieldState{ui.SeparatorFieldState("plan-usage", "Plan usage")}
	row := func(id, label, value, description string) *ui.FieldState {
		field := ui.TextFieldState(id, label, value, description)
		field.ReadOnly = true
		fields = append(fields, field)
		return field
	}
	state := m.planUsage
	if !m.planUsageReadable() {
		row(fieldPlanSummary, "Plan", "Save the account to see its plan usage.", "Plan usage is read with the saved sign-in.")
		return fields
	}
	if state.accountID != m.accountEditor.draft.ID {
		state = planUsageState{}
	}
	usage := state.usage
	switch {
	case usage == nil && state.problem != "":
		row(fieldPlanSummary, "Plan", "Not read", "Refresh usage reads it again.").Errors = []string{state.problem}
		return fields
	case usage == nil:
		row(fieldPlanSummary, "Plan", "Reading plan usage…", "The account reports its usage limits and usage resets.")
		return fields
	}
	summary := planName(usage.Plan)
	if usage.LimitReached || usage.AllowedKnown && !usage.Allowed {
		summary += " · limit reached"
	}
	switch {
	case state.reading:
		summary += " · reading…"
	case !usage.ReadAt.IsZero():
		summary += " · read " + accounting.WhenText(usage.ReadAt, now)
	}
	plan := row(fieldPlanSummary, "Plan", summary, "Refresh usage reads the plan usage again.")
	if state.problem != "" {
		plan.Errors = []string{state.problem}
	}
	// Each window shows the shared progress bar beside its text.
	used := func(field *ui.FieldState, window accounting.PlanWindow) {
		field.Progress = &ui.FieldProgress{Done: int64(window.UsedPercent), Total: 100}
	}
	for index, window := range usage.Windows {
		used(row(fmt.Sprintf("plan-window-%d", index), planWindowName(window.Minutes)+" limit", planWindowValue(window, now),
			"A limit frees itself when its window resets. A usage reset frees it now."), window)
	}
	for index, limit := range usage.Limits {
		for windowIndex, window := range limit.Windows {
			value := planWindowValue(window, now)
			if len(limit.Windows) > 1 || window.Minutes > 0 {
				value = planWindowName(window.Minutes) + ": " + value
			}
			used(row(fmt.Sprintf("plan-limit-%d-%d", index, windowIndex), limit.Name, value, "A separate limit, for example for one model family."), window)
		}
	}
	if credits := usage.Credits; credits != nil && (credits.Unlimited || credits.HasCredits) {
		value := "Unlimited"
		if !credits.Unlimited {
			value = credits.Balance
			if value == "" {
				value = "Available"
			}
		}
		row(fieldPlanCredits, "Credits", value, "Purchased credits continue the work after a limit is reached.")
	}
	if usage.Resets.Known {
		row(fieldPlanResets, "Usage resets", planResetsValue(usage.Resets, state.resetting, now),
			"Use usage reset frees the used limits now. Each reset can be used once.")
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

func planName(plan string) string {
	plan = strings.TrimSpace(plan)
	if plan == "" {
		return "Subscription"
	}
	runes := []rune(strings.ReplaceAll(plan, "_", " "))
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

// planWindowName names a usage window by its length: "5-hour", "Weekly".
func planWindowName(minutes int) string {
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

func planWindowValue(window accounting.PlanWindow, now time.Time) string {
	value := fmt.Sprintf("%d%% used", window.UsedPercent)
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

// authBarButtons are the ChatGPT account actions; an account that reports
// plan usage adds its usage actions.
func authBarButtons(plan bool) []ui.ActionBarButton {
	buttons := []ui.ActionBarButton{
		{Label: "Sign in", Action: "settings.chatgpt.signin", Variant: ui.VariantPrimary, Enabled: true},
		{Label: "Disconnect", Action: "settings.chatgpt.signout", Enabled: false},
	}
	if plan {
		buttons = append(buttons,
			ui.ActionBarButton{Label: "Refresh usage", Action: actionPlanRefresh, Enabled: false},
			ui.ActionBarButton{Label: "Use usage reset", Action: actionPlanReset, Enabled: false})
	}
	return buttons
}

func (s *WorkspaceSettingsSurface) authBarShown() bool {
	return s.accountsOpen() && s.model.accountEditor != nil && s.model.accountEditor.draft.Connection.AuthType == provider.AuthChatGPT
}

func (s *WorkspaceSettingsSurface) syncPlanButtons(busy bool) {
	shown := s.model.planUsageShown()
	if shown != s.planButtons {
		s.accountAuthBar.SetButtons(authBarButtons(shown)...)
		s.planButtons = shown
	}
	if !shown {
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
