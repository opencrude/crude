package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/types/setting"
)

// InvocationLifecycleOperation holds one captured selection, never workspace
// defaults. Only Run uses its private configuration and backend.
type InvocationLifecycleOperation struct {
	preloadAllowed func() bool
	op             *SessionLifecycleOperation
	selection      InvocationSelection
	private        func(context.Context, SessionLifecycleResult) error
	// ready is set when the workspace already has the exact live session the
	// caller asked for. Run returns it without touching retained state.
	ready  *SessionLifecycleResult
	once   sync.Once
	result SessionLifecycleResult
}

// InvocationSelection is write-only lifecycle input, not a settings read model.
type InvocationSelection struct {
	AccountID    string `json:"account_id,omitempty"`
	Model        string `json:"model,omitempty"`
	ProviderID   string `json:"provider_id,omitempty"`
	APIKey       string `json:"api_key,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	// MainAgent roots a new session in a built-in role (for example "errand")
	// or a named profile, exactly as the session settings page would.
	MainAgent string `json:"main_agent,omitempty"`
}

func (s InvocationSelection) Empty() bool {
	return s.AccountID == "" && s.Model == "" && s.ProviderID == "" && s.APIKey == "" && s.Instructions == "" && s.MainAgent == ""
}

// SelectsOnlyMainAgent reports that the selection carries exactly the named
// root role and no connection or instruction override.
func (s InvocationSelection) SelectsOnlyMainAgent(role string) bool {
	return s.AccountID == "" && s.Model == "" && s.ProviderID == "" && s.APIKey == "" &&
		s.Instructions == "" && s.MainAgent != "" && s.MainAgent == role
}

// connectionEmpty reports that the selection names no account, model or
// instructions, so the role's own connection settings stay in force.
func (s InvocationSelection) connectionEmpty() bool {
	return s.AccountID == "" && s.Model == "" && s.ProviderID == "" && s.APIKey == "" && s.Instructions == ""
}

// invocationBase validates the requested route but keeps the inherited
// workspace defaults separate from the new root's explicit connection.
func invocationBase(base *session.Config, s InvocationSelection) (*session.Config, setting.Category, error) {
	var pin setting.Category
	if base == nil {
		return nil, pin, errSessionSettings
	}
	if len(s.Instructions) > 64*1024 || len(s.APIKey) > 64*1024 || len(s.AccountID) > 256 || len(s.Model) > 1024 || len(s.ProviderID) > 256 || len(s.MainAgent) > 256 {
		return nil, pin, errors.New("invocation selection exceeds its input bounds")
	}
	copy := *base
	copy.AccountManager = nil
	raw, err := json.Marshal(copy)
	if err != nil {
		return nil, pin, errors.New("cannot capture session configuration")
	}
	var cfg session.Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, pin, errors.New("cannot capture session configuration")
	}
	cfg.AccountManager = base.AccountManager
	if s.Empty() {
		return &cfg, pin, nil
	}
	if s.MainAgent != "" {
		cfg.SelectedAgent = s.MainAgent
		if err := cfg.ValidateSelectedAgent(); err != nil {
			return nil, pin, err
		}
		if s.connectionEmpty() {
			return &cfg, pin, nil
		}
	}
	main := cfg.ActiveDefaultCategory()
	if s.APIKey != "" && s.AccountID == "" {
		return nil, pin, errors.New("--key requires an explicit --account")
	}
	id := s.AccountID
	if id == "" {
		id = main.AccountID
	}
	accounts := cfg.Accounts
	if cfg.AccountManager != nil {
		accounts = cfg.AccountManager.Snapshot()
	}
	a, ok := accounts[id]
	if !ok || a.ID != id {
		if s.AccountID == "" || s.APIKey == "" {
			return nil, pin, fmt.Errorf("%w: selected invocation account is unavailable; select an account in Accounts", session.ErrAccountRequired)
		}
		preset, known := provider.DefaultTemplates()[s.ProviderID]
		if !known {
			return nil, pin, errors.New("a new invocation account requires --provider naming a known preset")
		}
		a = provider.Account{ID: id, Label: id, ProviderID: s.ProviderID, Connection: provider.CloneTemplate(preset)}
	}
	if s.ProviderID != "" && a.ProviderID != s.ProviderID {
		return nil, pin, errors.New("selected account does not match --provider")
	}
	if err := a.Connection.Validate(); err != nil {
		return nil, pin, errors.New("selected invocation account connection is invalid; repair it in Accounts")
	}
	if s.APIKey != "" {
		// Isolate overridden credentials from refresh/persistence and later global
		// account updates. Neither the key nor a key-derived ID is published.
		ephemeralID, err := provider.NewAccountID()
		if err != nil {
			return nil, pin, errors.New("cannot allocate ephemeral account identity")
		}
		a.ID, a.APIKey, a.OAuth = "invocation-"+ephemeralID, s.APIKey, nil
		cfg.Accounts = provider.CloneAccounts(accounts)
		if cfg.Accounts == nil {
			cfg.Accounts = make(map[string]provider.Account)
		}
		cfg.Accounts[a.ID] = a
		cfg.AccountManager = provider.NewAccountManager(cfg.Accounts, nil).Via(base.AccountManager.Route())
	}
	if a.Connection.AuthType != provider.AuthNone && a.APIKey == "" && (a.OAuth == nil || a.OAuth.AccessToken == "" && a.OAuth.RefreshToken == "") {
		return nil, pin, errors.New("selected invocation account has no credentials; configure Accounts or pass --key with --account")
	}
	if s.AccountID != "" {
		pin.AccountID = a.ID
	}
	pin.Model = s.Model
	if s.Instructions == "" {
		return &cfg, pin, nil
	}
	// Instruction additions do not copy a role's connection into Main Agent.
	name := cfg.Agents.ActiveProfile
	if name == "" {
		name = "default"
		cfg.Agents.ActiveProfile = name
	}
	prof := cfg.Agents.Profiles[name]
	if prof.Categories == nil {
		prof.Categories = make(map[string]session.CategoryConfig)
	}
	main = prof.Categories[session.CategoryDefault]
	if main.Instructions != "" {
		main.Instructions += "\n\n"
	}
	main.Instructions += s.Instructions
	prof.Categories[session.CategoryDefault] = main
	if cfg.Agents.Profiles == nil {
		cfg.Agents.Profiles = make(map[string]session.ProfileConfig)
	}
	cfg.Agents.Profiles[name] = prof
	return &cfg, pin, nil
}

// invocationConfig resolves a standalone route for import and validation.
func invocationConfig(base *session.Config, s InvocationSelection) (*session.Config, error) {
	cfg, pin, err := invocationBase(base, s)
	if err != nil {
		return nil, err
	}
	return cfg.WithRootConnection(pin), nil
}

func (w *Workspace) PrepareInvocationSession(id string, selection InvocationSelection) (*InvocationLifecycleOperation, error) {
	return w.prepareInvocationSession(id, selection, false)
}

// PrepareSelectedSession captures a new shell request on the workspace owner.
// A private root must finish enrollment before the owner can publish it.
func (w *Workspace) PrepareSelectedSession(selection InvocationSelection, incognito bool) (*InvocationLifecycleOperation, error) {
	if incognito && selection.MainAgent == session.CategoryErrand {
		return nil, errors.New("start a new empty session to use Incognito")
	}
	op, err := w.prepareInvocationSession("", selection, true)
	if err != nil {
		return nil, err
	}
	if incognito {
		op.private, err = w.PrepareNewIncognito()
		if err != nil {
			return nil, err
		}
	}
	return op, nil
}

func (w *Workspace) prepareInvocationSession(id string, selection InvocationSelection, requireKnown bool) (*InvocationLifecycleOperation, error) {
	if !selection.Empty() && w.SessionsByID[id] != nil {
		return nil, errors.New("invocation selectors cannot change an already-live session; open without selectors or create a new session")
	}
	if w.sender == nil {
		return nil, errors.New("session event transport is unavailable")
	}
	preparedSelection := selection
	if id != "" && selection.AccountID == "" {
		// The retained account, not the workspace default, owns provider
		// validation on cold resume. Validate it after loading the snapshot.
		preparedSelection.ProviderID = ""
	}
	cfg, pin, err := invocationBase(w.sessionCfg, preparedSelection)
	if err != nil {
		return nil, err
	}
	if id == "" && selection.AccountID != "" && selection.Model == "" && selection.APIKey == "" {
		var known bool
		pin.Model, known = w.accountModel(cfg.ActiveDefaultCategory(), selection.AccountID)
		if requireKnown && !known {
			return nil, session.ErrModelRequired
		}
	} else if id != "" {
		cfg = cfg.WithRootConnection(pin)
	}
	op, err := w.prepareSessionLifecycle(id, cfg, w.homeDir, true)
	if err != nil {
		return nil, err
	}
	if id == "" {
		op.initialRoot = pin
	}
	return &InvocationLifecycleOperation{op: op, selection: selection}, nil
}

// accountModel is the model of a new session on an account: an agent program
// keeps its own model, and another account takes the model that a person used
// with it last. It is empty when the model of the main agent stays, and not
// known when that model belongs to another service.
func (w *Workspace) accountModel(main session.CategoryConfig, accountID string) (model string, known bool) {
	if main.AccountID == accountID {
		return "", true
	}
	accounts := w.sessionCfg.Accounts
	if manager := w.sessionCfg.AccountManager; manager != nil {
		accounts = manager.Snapshot()
	}
	if accounts[accountID].Connection.APIStandard == provider.AgentProtocolID {
		return session.AgentDefaultModel, true
	}
	used := int64(0)
	for _, meta := range w.ListSessions() {
		if meta.AccountID == accountID && meta.Model != "" && meta.LastUsedAt >= used {
			model, used = meta.Model, meta.LastUsedAt
		}
	}
	return model, model != "" || main.Model != "" && accounts[accountID].ProviderID == accounts[main.AccountID].ProviderID
}

// PrepareInvocationImport makes a new session from a session that an agent
// program keeps in its own history, then opens it. The selection names the
// agent's account; the new session continues the agent session.
func (w *Workspace) PrepareInvocationImport(selection InvocationSelection, agentSession string) (*InvocationLifecycleOperation, error) {
	if selection.AccountID == "" || selection.APIKey != "" || selection.MainAgent != "" {
		return nil, errors.New("an import names only the agent program account and its model")
	}
	if strings.TrimSpace(agentSession) == "" || len(agentSession) > 1024 {
		return nil, errors.New("an import names one agent session")
	}
	if w.sender == nil {
		return nil, errors.New("session event transport is unavailable")
	}
	if selection.Model == "" {
		// The main category may name a model of another account; the agent
		// keeps its own model instead.
		selection.Model = session.AgentDefaultModel
	}
	cfg, err := invocationConfig(w.sessionCfg, selection)
	if err != nil {
		return nil, err
	}
	op, err := w.prepareSessionLifecycle("", cfg, w.homeDir, true)
	if err != nil {
		return nil, err
	}
	op.fork = func(ctx context.Context) error {
		id, err := session.ImportAgentSession(ctx, op.cfg, op.home, filepath.Join(op.directory, "sessions"), op.root, agentSession)
		if err != nil {
			return err
		}
		op.sessionID = id
		return nil
	}
	return &InvocationLifecycleOperation{op: op}, nil
}

// PrepareInvocationFork forks an open session; the fork keeps the source's
// own connection settings, so it takes no invocation selectors.
func (w *Workspace) PrepareInvocationFork(sourceID string) (*InvocationLifecycleOperation, error) {
	op, err := w.PrepareForkSession(sourceID)
	if err != nil {
		return nil, err
	}
	return &InvocationLifecycleOperation{op: op}, nil
}

func (op *InvocationLifecycleOperation) Run(ctx context.Context) SessionLifecycleResult {
	op.once.Do(func() {
		if op.preloadAllowed != nil && !op.preloadAllowed() {
			op.result.Err = context.Canceled
			return
		}
		if op.ready != nil {
			op.result = *op.ready
			return
		}
		op.result = op.run(ctx)
		if op.private != nil && op.result.Err == nil {
			op.result.Err = op.private(ctx, op.result)
		}
		if op.op.fork == nil && !op.op.rememberErrand {
			op.op.recordOpen(ctx, &op.result)
		}
	})
	return op.result
}

func (op *InvocationLifecycleOperation) run(ctx context.Context) SessionLifecycleResult {
	if op.op.sessionID == "" || op.selection.Empty() {
		return op.op.Run(ctx)
	}
	// Resume first reads retained settings. Apply this explicit selection before
	// creating the orchestrator, never to an already-live backend.
	op.op.start = false
	result := op.op.Run(ctx)
	if result.Err != nil {
		return result
	}
	backend := result.owner.backend
	snapshot := backend.SettingsSnapshots()
	settings := snapshot.Effective
	settings.SessionOverrides = snapshot.Overrides
	main := op.op.cfg.ActiveDefaultCategory()
	cat := settings.SessionOverrides[session.CategoryDefault]
	// Preserve the resumed root's exact model/account when only instructions or
	// provider validation were requested; workspace defaults are not resume truth.
	if op.selection.AccountID != "" || op.selection.APIKey != "" {
		cat.AccountID = main.AccountID
	}
	if op.selection.Model != "" {
		cat.Model = main.Model
	}
	account := cat.AccountID
	if account == "" {
		account = settings.AccountID
	}
	validation := InvocationSelection{AccountID: account, ProviderID: op.selection.ProviderID}
	if _, err := invocationConfig(op.op.cfg, validation); err != nil {
		backend.Close()
		result.Err = fmt.Errorf("invocation resume failed: %w", err)
		return result
	}
	cat.Inherit = ""
	if settings.SessionOverrides == nil {
		settings.SessionOverrides = make(map[string]setting.Category)
	}
	settings.SessionMainAgent = ""
	settings.SessionOverrides[session.CategoryDefault] = cat
	_, result.Err = backend.SaveSettingsSnapshot(settings)
	if result.Err == nil {
		result.gate = &lifecycleEventGate{sender: op.op.sender}
		orch, err := backend.NewOrchestrator(result.gate)
		result.Err = err
		if err == nil {
			result.agentID = orch.ID
		}
	}
	if result.Err != nil {
		backend.Close()
		result.Err = fmt.Errorf("invocation resume failed: %w", result.Err)
		return result
	}
	if err := ctx.Err(); err != nil {
		backend.Close()
		result.Err = err
		return result
	}
	result.owner.installSettings(backend.SettingsSnapshots())
	reader := &Workspace{Logger: op.op.logger}
	result.views = reader.prepareSessionHydration(ctx, result.owner, result.agentID)
	children := backend.CompletedSubAgentSnapshots()
	children = append(children, backend.PendingSubAgentSnapshots()...)
	result.children = prepareSubAgentViews(ctx, children, backend.CollaborationStore(), op.op.logger)
	return result
}
