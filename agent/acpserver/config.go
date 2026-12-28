package acpserver

import (
	"context"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/core/coreprotocol"
	"crude/types/setting"
)

// catalogAge is how long a model catalog stays fresh. A new account or a
// changed model list shows after this time, or at once when the session
// uses a model that the catalog does not have.
const catalogAge = 2 * time.Minute

// catalog is the list of models that the client can select.
type catalog struct {
	read    time.Time
	choices []choice
}

type choice struct {
	value string // accountID::model
	name  string
}

const modelSeparator = "::"

func joinModel(accountID, model string) string { return accountID + modelSeparator + model }

func splitModel(value string) (accountID, model string) {
	accountID, model, ok := strings.Cut(value, modelSeparator)
	if !ok {
		return "", value
	}
	return accountID, model
}

// models returns the model catalog of every saved account. Accounts are
// read in parallel, each with its own time limit, so one slow account does
// not block the session.
func (s *server) models(ctx context.Context, sp *space, current string) []choice {
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	if c := s.catalog; c != nil && time.Since(c.read) < catalogAge && (current == "" || hasChoice(c.choices, current)) {
		return c.choices
	}
	var fetched coreprotocol.SettingsFetchResult
	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := sp.call(readCtx, coreprotocol.SettingsFetch, &coreprotocol.Empty{}, &fetched); err != nil {
		if s.catalog != nil {
			return s.catalog.choices
		}
		return nil
	}
	ids := make([]string, 0, len(fetched.Accounts))
	for id := range fetched.Accounts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		return accountLabel(fetched.Accounts[ids[i]]) < accountLabel(fetched.Accounts[ids[j]])
	})
	lists := make([][]setting.ModelEntry, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Go(func() {
			var result coreprotocol.AccountModelsResult
			if sp.call(readCtx, coreprotocol.AccountModels, &coreprotocol.AccountModelsRequest{AccountID: id}, &result) == nil {
				lists[i] = result.Models
			}
		})
	}
	wg.Wait()
	var choices []choice
	for i, id := range ids {
		label := accountLabel(fetched.Accounts[id])
		for _, model := range lists[i] {
			name := nonEmpty(model.Name, model.ID)
			if len(ids) > 1 {
				name = label + ": " + name
			}
			choices = append(choices, choice{value: joinModel(id, model.ID), name: name})
		}
	}
	s.catalog = &catalog{read: time.Now(), choices: choices}
	return choices
}

func accountLabel(account coreprotocol.AccountView) string {
	return nonEmpty(account.Label, nonEmpty(account.ProviderID, account.ID))
}

func hasChoice(choices []choice, value string) bool {
	for _, c := range choices {
		if c.value == value {
			return true
		}
	}
	return false
}

// describe returns the session's config options and modes.
func (s *server) describe(ctx context.Context, l *live) ([]acp.SessionConfigOption, *acp.SessionModeState) {
	l.sp.mu.Lock()
	model, mode := l.currentModel(), l.currentMode()
	l.sp.mu.Unlock()
	return s.options(ctx, l.sp, model, mode), modeState(mode)
}

func (s *server) options(ctx context.Context, sp *space, model, mode string) []acp.SessionConfigOption {
	choices := s.models(ctx, sp, model)
	values := make([]acp.SessionConfigSelectOption, 0, len(choices)+1)
	for _, c := range choices {
		values = append(values, acp.SessionConfigSelectOption{Value: acp.SessionConfigValueId(c.value), Name: c.name})
	}
	if model != "" && !hasChoice(choices, model) {
		_, id := splitModel(model)
		values = append([]acp.SessionConfigSelectOption{{Value: acp.SessionConfigValueId(model), Name: id}}, values...)
	}
	modes := modeList()
	modeValues := make([]acp.SessionConfigSelectOption, 0, len(modes))
	for _, m := range modes {
		modeValues = append(modeValues, acp.SessionConfigSelectOption{Value: acp.SessionConfigValueId(m.Id), Name: m.Name, Description: m.Description})
	}
	var options []acp.SessionConfigOption
	if len(values) > 0 {
		options = append(options, acp.SessionConfigOption{Select: &acp.SessionConfigOptionSelect{
			Id: optionModel, Name: "Model", Category: new(acp.SessionConfigOptionCategoryModel),
			CurrentValue: acp.SessionConfigValueId(model),
			Options:      acp.SessionConfigSelectOptions{Ungrouped: new(acp.SessionConfigSelectOptionsUngrouped(values))},
		}})
	}
	options = append(options, acp.SessionConfigOption{Select: &acp.SessionConfigOptionSelect{
		Id: optionMode, Name: "Mode", Category: new(acp.SessionConfigOptionCategoryMode),
		CurrentValue: acp.SessionConfigValueId(mode),
		Options:      acp.SessionConfigSelectOptions{Ungrouped: new(acp.SessionConfigSelectOptionsUngrouped(modeValues))},
	}})
	return options
}

func modeList() []acp.SessionMode {
	return []acp.SessionMode{
		{Id: modeAsk, Name: "Ask", Description: new("Crude asks before risky steps.")},
		{Id: modePlan, Name: "Plan", Description: new("Crude makes a plan and changes no files.")},
		{Id: modeAuto, Name: "Auto", Description: new("Crude does every step without asking.")},
	}
}

func modeState(mode string) *acp.SessionModeState {
	return &acp.SessionModeState{AvailableModes: modeList(), CurrentModeId: acp.SessionModeId(mode)}
}

// currentModel returns the session's model as a config value. It runs
// under space.mu.
func (l *live) currentModel() string {
	owner := l.sp.view.SessionsByID[l.id]
	if owner == nil || owner.Settings == nil || owner.Settings.Effective.Model == "" {
		return ""
	}
	return joinModel(owner.Settings.Effective.AccountID, owner.Settings.Effective.Model)
}

// setMode turns plan mode and auto mode on or off so that the session is in
// the given mode.
func (l *live) setMode(ctx context.Context, mode string) error {
	var plan, auto bool
	switch mode {
	case modeAsk:
	case modePlan:
		plan = true
	case modeAuto:
		auto = true
	default:
		return acp.NewInvalidParams(map[string]string{"error": "Crude has no mode with this ID."})
	}
	l.sp.mu.Lock()
	planNow, autoNow := l.sp.view.PlanModeForAgent(l.agentID), l.sp.view.YoloForAgent(l.agentID)
	l.sp.mu.Unlock()
	// Turn a mode off before the other mode goes on.
	if planNow && !plan {
		if err := l.toggle(ctx, coreprotocol.AgentPlanMode, &coreprotocol.AgentPlanModeRequest{AgentID: l.agentID}); err != nil {
			return err
		}
	}
	if autoNow && !auto {
		if err := l.toggle(ctx, coreprotocol.AgentYolo, &coreprotocol.AgentYoloRequest{AgentID: l.agentID}); err != nil {
			return err
		}
	}
	if plan && !planNow {
		if err := l.toggle(ctx, coreprotocol.AgentPlanMode, &coreprotocol.AgentPlanModeRequest{AgentID: l.agentID, Enabled: true}); err != nil {
			return err
		}
	}
	if auto && !autoNow {
		if err := l.toggle(ctx, coreprotocol.AgentYolo, &coreprotocol.AgentYoloRequest{AgentID: l.agentID, Enabled: true}); err != nil {
			return err
		}
	}
	return l.sp.wait(ctx, func() bool { return l.currentMode() == mode })
}

func (l *live) toggle(ctx context.Context, method string, in coreprotocol.Value) error {
	var result coreprotocol.BoolResult
	if err := l.sp.call(ctx, method, in, &result); err != nil {
		return err
	}
	if result.Error != nil {
		return acp.NewInternalError(map[string]string{"error": result.Error.Error()})
	}
	return nil
}

// setModel saves a session model override for the main agent, as the
// session settings page does.
func (l *live) setModel(ctx context.Context, value string) error {
	accountID, model := splitModel(value)
	if model == "" {
		return acp.NewInvalidParams(map[string]string{"error": "Select a model."})
	}
	var current coreprotocol.SessionSettingsResult
	if err := l.sp.call(ctx, coreprotocol.SessionSettingsRead, &coreprotocol.SessionSettingsRequest{SessionID: l.id}, &current); err != nil {
		return err
	}
	settings := current.Effective.Value
	before := setting.SessionPreferencesOf(settings)
	before.Overrides = current.Overrides
	overrides := make(map[string]setting.Category, len(current.Overrides)+1)
	maps.Copy(overrides, current.Overrides)
	key := "default"
	if main := nonEmpty(current.Effective.MainAgent, settings.SessionMainAgent); main != "" {
		key = "root/" + main
	}
	category := overrides[key]
	category.AccountID, category.Model = accountID, model
	if accountID != "" {
		category.Provider = ""
		if account, ok := l.account(ctx, accountID); ok {
			category.Provider = account.ProviderID
		}
	}
	overrides[key] = category
	settings.SessionOverrides = overrides
	edits := setting.Edits(before, setting.SessionPreferencesOf(settings))
	revision := current.Revision
	if len(edits) != 0 {
		var saved coreprotocol.SessionSettingsResult
		if err := l.sp.call(ctx, coreprotocol.SessionSettingsSave, &coreprotocol.SessionSettingsMutationRequest{SessionID: l.id, Edits: edits}, &saved); err != nil {
			return err
		}
		revision = saved.Revision
	}
	// The RPC can finish before the workspace publishes the new account.
	// A model name alone cannot distinguish accounts that share a catalog.
	return l.sp.wait(ctx, func() bool {
		return l.sp.view.SessionSettingsRevision(l.id) >= revision
	})
}

func (l *live) account(ctx context.Context, id string) (coreprotocol.AccountView, bool) {
	var fetched coreprotocol.SettingsFetchResult
	if err := l.sp.call(ctx, coreprotocol.SettingsFetch, &coreprotocol.Empty{}, &fetched); err != nil {
		return coreprotocol.AccountView{}, false
	}
	account, ok := fetched.Accounts[id]
	return account, ok
}

// cancel stops the main agent's turn.
func (l *live) cancel(ctx context.Context) {
	l.sp.mu.Lock()
	if l.turn != nil {
		l.turn.cancelled = true
	}
	for _, cancel := range l.asks {
		cancel()
	}
	var generation uint64
	if node := l.sp.view.AgentMgr.Node(l.agentID); node != nil && node.State != nil {
		generation = node.State.TurnIdentity.Generation
	}
	l.sp.mu.Unlock()
	var result coreprotocol.DecisionResult
	_ = l.sp.call(ctx, coreprotocol.CancelAgent, &coreprotocol.AgentRequest{AgentID: l.agentID, Generation: generation}, &result)
}
