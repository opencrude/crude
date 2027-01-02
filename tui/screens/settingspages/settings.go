package settingspages

import (
	"cmp"
	"context"
	"crude/text/textsearch"
	"encoding/json"
	"fmt"
	"image/color"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/core/coreprotocol"
	"crude/internal/termstream"
	"crude/text/textencoding"
	"crude/tui/rendering"
	"crude/tui/screens/panelchrome"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/capability"
	"crude/types/conversation"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/types/usertext"
)

// SaveMsg is returned as a tea.Msg on save.
type SaveMsg struct {
	Target *Model
	Scope  setting.Scope
	Edits  []setting.Edit
}

// CancelMsg is returned as a tea.Msg on cancel.
type CancelMsg struct{ Target *Model }

// PromptKind identifies a settings decision handled by the floating overlay
// host. The settings window and its editor remain mounted underneath.
type PromptKind uint8

const (
	PromptRemoveAccount PromptKind = iota + 1
	// PromptRemoveAgent removes one named profile, not a running agent.
	PromptRemoveAgent
	PromptDiscardEditor
	PromptDiscardSettings
	PromptRemoveCapability
	PromptRevokeRemoteDevice
	PromptRemoveCodeTools
	PromptRemoveSearchMethod
	// PromptPlanReset confirms spending one usage reset of a plan.
	PromptPlanReset
)

type PromptMsg struct {
	Target       *Model
	Kind         PromptKind
	ID           string
	Label        string
	RelatedCount int
	// AccountUses are the settings changes that removing the account makes,
	// one sentence each (types.AccountUses).
	AccountUses []string
	// IDs names every account or agent of a group removal. ID is empty then.
	IDs []string
	// PlanReset is the usage reset a PromptPlanReset spends.
	PlanReset *PlanResetPrompt
	// Requested marks a removal that an agent asked for.
	Requested        bool
	beforeAccount    *provider.Account
	beforeAccounts   map[string]provider.Account
	beforeAgent      []byte
	beforeAgents     map[string][]byte
	scope            setting.Scope
	nextOpen         *capabilityNavigation
	accountEditor    *accountEdit
	accountDraft     *provider.Account
	routingRevision  uint64
	agentEditor      *ui.FormModel
	agentDraft       []byte
	serverEditor     *ui.FormModel
	serverDraft      []byte
	capabilityEditor *capabilityCatalog
	capabilityForm   *ui.FormModel
	capabilityDraft  []byte
	CapabilityAction *capability.Action
	// CapabilityActions remove several items one after another, with the
	// words of their confirmation. Each preimage voids a late decision.
	CapabilityActions                []capability.Action
	Title, Question, Detail, Confirm string
	capabilityPreimages              map[string][]byte
	remoteReview                     *ui.BatchReview[coreprotocol.RemoteDevice]
	DeviceIndex                      int // one-based position in a removal review
	remoteGeneration                 uint64
	CodeToolPreview                  *insight.CodeToolRemovalPreview
	codeToolGeneration               uint64
}

// Compare the saved form of one profile. A newly added profile can have
// empty tool lists that become nil when the settings layer clones it.
func (m *Model) agentProfileBytes(id string) []byte {
	profile, ok := m.agents.AgentProfiles[id]
	if !ok {
		return nil
	}
	data, _ := json.Marshal(profile)
	return data
}

type AccountChangeMsg struct {
	Target *Model
	Change setting.AccountChange
}

type AccountChangeResultMsg struct {
	Target              *Model
	Change              setting.AccountChange
	Settings            setting.App
	Err                 error
	RefreshError        error // the account commit succeeded; only its follow-up read failed
	WorkspaceGeneration uint64
}

// ThemePreviewMsg applies a theme preset immediately while Settings stays open.
type ThemePreviewMsg struct {
	Target *Model
	Preset string
	Change uint64
}

// Current rejects a delayed preview after another choice or a settled save.
// PrepareSave advances the sequence while the same edit is being written.
func (msg ThemePreviewMsg) Current() bool {
	m := msg.Target
	return m != nil && msg.Preset != "" && m.SaveError() == "" &&
		(msg.Change == m.ChangeSequence() || m.Saving()) && m.value(catAppearance, "preset") == msg.Preset
}

// FramePreviewMsg applies edited shell frame paddings immediately while
// Settings stays open, so the inset preview follows each keystroke. Nil
// fields are left unchanged.
type FramePreviewMsg struct {
	Target                   *Model
	Top, Right, Bottom, Left *int
}

// FetchModelsMsg asks the workspace layer to load models for a provider.
type FetchModelsMsg struct {
	Target     *Model
	ProviderID string
	AccountID  string
	Generation uint64
	BaseURL    string
	APIKey     string
	StandardID string
	Account    provider.Account // detached draft; never persisted by model discovery
}

// ModelsMsg and ModelsErrorMsg deliver an asynchronous model-list result.
type ModelsMsg struct {
	Target     *Model
	ProviderID string
	AccountID  string
	Generation uint64
	Models     []setting.ModelEntry
}

type ModelsErrorMsg struct {
	Target     *Model
	ProviderID string
	AccountID  string
	Generation uint64
	Error      string
}

// ResetSectionMsg makes one settings page inherit again: in Workspace scope
// it removes the page's workspace choices, in Application scope its explicit
// application choices. Edits are the exact removals; Category is the page.
type ResetSectionMsg struct {
	Target   *Model
	Scope    setting.Scope
	Category int
	Edits    []setting.Edit
}

// ChatGPTSignInResultMsg delivers the outcome of a "Sign in with ChatGPT" run.
// On success Creds holds the tokens to persist; on failure Err is set (and may
// wrap a ChatGPTSignInError whose Fatal flag means the stored session is dead).
type ChatGPTSignInResultMsg struct {
	Target     *Model
	AccountID  string
	Generation uint64
	Creds      *provider.OAuthCredentials
	Err        error
}

// ChatGPTSignOutMsg clears the stored ChatGPT tokens.
type ChatGPTSignOutMsg struct {
	Target     *Model
	AccountID  string
	Generation uint64
}

// Category is a presentation-neutral settings section backed by the shared
// form model. It deliberately has no legacy tui/form state.
type Category struct {
	Name        string
	Group       string
	Description string
	Form        *ui.FormModel
}

// Model is the workspace settings screen state.
type Model struct {
	categorySearch map[int]string
	// terminalShells are detected on the core's machine; Auto resolves to the first.
	terminalShells  []setting.TerminalShell
	agentShells     []setting.TerminalShell
	th              *theme.Theme
	categories      []Category
	selected        int
	presets         []setting.ProviderPreset
	accounts        map[string]provider.Account
	accountID       string // account being browsed, never an active connection
	saving          bool
	resetting       bool // a page reset is writing; the page waits for it
	resetLocked     []*ui.FieldState
	saveAgain       bool // an edit arrived while a save ran
	sent            *sentSave
	saveError       string // the page notice: a failed save or a value to correct
	saveFailed      string // the last failed save, kept until a save succeeds
	refusedChange   uint64 // ChangeSequence of the save that failed
	saveProgress    string // what a running save waits for, from the core
	changeSequence  uint64
	authGeneration  map[string]uint64
	authErrors      map[string]string
	authWaitingID   string
	fetchGeneration map[string]uint64
	voiceModels     map[string]voiceModelList // by voice job and account
	accountEditor   *accountEdit
	planUsage       planUsageState
	redeemSignIn    func(context.Context, provider.ChatGPTCode) (*provider.OAuthCredentials, error) // SetSignIn
	runOn           termstream.RunOn
	chooseRunOn     func(choice string) // tells the browser that views the shell (SetRunOn)
	accountBusy     bool
	accountError    string
	// accountRemovals are the confirmed accounts of a group removal that
	// the core has not removed yet. They go one at a time.
	accountRemovals []string
	accountsRemoved int

	preferencesBase []byte
	models          map[string][]setting.ModelEntry
	accountQuery    string
	scope           setting.Scope
	appDefaults     setting.App
	storedOverrides setting.WorkspaceOverrides
	collectedBase   setting.App
	layerBase       setting.App
	resetPaths      [][]string
	// voiceShown is the voice settings the Voice page was built from: the
	// rows of an account the person then left are dropped on collect.
	voiceShown   setting.Voice
	proxy        proxyDraft
	remoteAccess remoteAccessState
	codeTools    codeToolsSettingsState
	// lspHealth is the shell's latest language-server runtime snapshot. The
	// workspace LSP manager owns the state; Settings only projects it.
	lspHealth []statuscenter.LSPServerHealth
	// agents holds the working AgentsSettings so the main agent form's
	// Multi-Agent toggle reads and writes the real workspace flag.
	agents      *setting.Agents
	memoryAgent setting.Category
	// memoryRecall holds the recall choices of the Memory Agent page.
	memoryRecall setting.Memory
	// draftParent is the parent kind of the agent open on the Agents page.
	draftParent              string
	autoReviewer             setting.AutoPermission
	capabilities             capability.Settings
	capabilitySnapshot       capability.Snapshot
	capabilityDiscovery      map[capability.Kind][]capability.Entry
	capabilityDiscoveryQuery map[capability.Kind]capability.Action
	capabilitySequence       uint64
	capabilityRequests       map[uint64]capability.Action
	capabilityPending        *capability.Action
	capabilityResult         *CapabilityResultMsg
	capabilityRevision       uint64
	capabilityDraft          *ui.FormModel
	// lspLanguages is the working server inventory edited by the Language
	// Servers page; lspLanguagesBase is the saved baseline for dirty state.
	lspPriorities    map[string]int
	lspRoot          string
	lspLanguages     map[string]setting.LSPLanguage
	lspLanguagesBase map[string]setting.LSPLanguage
	// onChange tells the page that a value changed, so it can schedule the
	// automatic save. typed values wait for TypingPause.
	onChange func(typed bool)
}

type accountEdit struct {
	clone      bool
	disconnect bool
	// signInOnly marks a save of the sign-in alone. The editor stays open for
	// the other changes.
	signInOnly bool
	// requested marks an editor that opened because an agent asked.
	requested bool
	// connecting is the first wizard step of a new account: the user picks
	// how to connect before seeing any field.
	connecting       bool
	choose           *ui.FormModel
	check            accountCheck
	routing          *openRouterEditor
	cancelSignIn     context.CancelFunc
	suggestedLabel   string
	forgetCompaction bool
	original         *provider.Account
	draft            provider.Account
	seedID           string
	isNew            bool
	// drivenKey is a new access key of an MCP client account. The person
	// sees it in the MCP address until the account is saved; Crude then
	// keeps it hidden like any other key.
	drivenKey string
}

// accountCheck is the last connection check of an account draft.
type accountCheck struct {
	generation    uint64
	running, done bool
	entries       []setting.ModelEntry
	err           string
}

const (
	fieldProvider             = "provider"
	fieldModel                = "model"
	fieldAPIKey               = "api-key"
	fieldAccount              = "account"
	fieldAccountLabel         = "account-label"
	fieldConnection           = "connection"
	fieldAutoPermAccount      = "auto-permission-account"
	fieldBaseURL              = "base-url"
	fieldAPIStandard          = "api-standard"
	fieldThinkingEffort       = "thinking-effort"
	fieldMultiAgent           = "multi-agent"
	fieldContextCompaction    = "context-compaction-percent"
	fieldContextRetention     = "context-retention-tokens"
	fieldMaxSubAgents         = "max-sub-agents"
	fieldServiceTier          = "service-tier"
	fieldSafetyConfirmAt      = "safety-confirm-at"
	fieldSafetyUnknown        = "safety-unknown-risk"
	fieldSafetyScript         = "safety-script-risk"
	fieldSafetyRules          = "safety-command-rules"
	fieldSafetyNotify         = "safety-notify-dangerous"
	fieldSafetyFullAccess     = "safety-full-access"
	fieldAutoPermission       = "auto-permission-enabled"
	fieldAutoPermModel        = "auto-permission-model"
	fieldAutoPermConfidence   = "auto-permission-confidence"
	fieldAutoPermDenyMode     = "auto-permission-deny-mode"
	fieldAutoPermUnresolved   = "auto-permission-unresolved-mode"
	fieldAutoPermThinking     = "auto-permission-thinking-effort"
	fieldAutoPermFormat       = "auto-permission-response-format"
	fieldAutoPermTimeout      = "auto-permission-timeout"
	fieldAutoPermOutputTokens = "auto-permission-output-tokens"
	fieldAutoPermRetries      = "auto-permission-retries"
	fieldAutoPermGrowth       = "auto-permission-retry-growth"
	fieldAutoPermRetryCeiling = "auto-permission-retry-ceiling"
	fieldAutoPermInputBytes   = "auto-permission-input-bytes"
	fieldAutoPermInstructions = "auto-permission-instructions"
	fieldHistoryEnabled       = "history-enabled"
	fieldHistoryGitIgnore     = "history-gitignore"
	fieldHistoryExternal      = "history-external"
	fieldHistorySafety        = "history-safety"
	fieldHistoryMaxFile       = "history-max-file"
	fieldHistoryDebounce      = "history-debounce"
	fieldHistoryReconcile     = "history-reconcile"
	fieldHistoryKeepHours     = "history-keep-hours"
	fieldHistoryKeepDaily     = "history-keep-daily"
	fieldHistoryMaxSnaps      = "history-max-snapshots"
	fieldHistoryBudget        = "history-budget"
	fieldHistoryIgnores       = "history-ignores"
)

// New creates a settings model from current AppSettings (application scope).
func New(th *theme.Theme, current setting.App, presets []setting.ProviderPreset) *Model {
	return NewScoped(th, current, presets, setting.ScopeApplication, current, setting.WorkspaceOverrides{})
}

// NewScoped creates a settings model for application or workspace scope.
func NewScoped(th *theme.Theme, current setting.App, presets []setting.ProviderPreset, scope setting.Scope, appDefaults setting.App, overrides setting.WorkspaceOverrides) *Model {
	appDefaults = setting.CloneApp(appDefaults)
	appDefaults.Prediction = setting.DefaultWorkspacePrediction()
	if scope == setting.ScopeWorkspace {
		appDefaults.Entry = current.Entry
		appDefaults = setting.MergeAppWorkspace(appDefaults, setting.WorkspaceOverrides{})
	}
	current = setting.CloneApp(current)
	setting.ApplyAppDefaults(&current)
	if scope != setting.ScopeWorkspace {
		current.Analysis = setting.DefaultWorkspaceAnalysis()
		current.Prediction = setting.DefaultWorkspacePrediction()
	}
	current.Agents.AgentProfiles = setting.CloneAgentProfiles(current.Agents.AgentProfiles)
	categories := make(map[string]setting.Category, len(current.Agents.Categories))
	maps.Copy(categories, current.Agents.Categories)
	current.Agents.Categories = categories
	editor := current.Editor
	lsp := current.LSP
	if len(presets) == 0 {
		for _, preset := range provider.PresetList() {
			presets = append(presets, setting.ProviderPreset{
				ID: preset.ID, Name: preset.Name, HelpText: preset.HelpText,
				BaseURL: preset.BaseURL, StandardID: preset.StandardID,
			})
		}
	}
	m := &Model{
		th: th, presets: presets, selected: catUI,
		accounts: cloneAccounts(current.Accounts), authGeneration: map[string]uint64{}, authErrors: map[string]string{}, fetchGeneration: map[string]uint64{}, voiceModels: map[string]voiceModelList{},
		models: make(map[string][]setting.ModelEntry), scope: scope, appDefaults: appDefaults,
		storedOverrides:     overrides,
		layerBase:           setting.CloneApp(current),
		agents:              &current.Agents,
		memoryAgent:         current.Memory.MemoryCategory,
		memoryRecall:        current.Memory,
		autoReviewer:        current.Safety.AutoPermission.Normalized(),
		capabilities:        capability.Normalize(current.Capabilities),
		capabilityDiscovery: make(map[capability.Kind][]capability.Entry),
		terminalShells:      setting.CloneTerminalShells(current.TerminalShells),
		agentShells:         setting.CloneTerminalShells(current.AgentShells),
	}
	accountIDs := make([]string, 0, len(m.accounts))
	for id := range m.accounts {
		accountIDs = append(accountIDs, id)
	}
	slices.Sort(accountIDs)
	if len(accountIDs) > 0 {
		m.accountID = accountIDs[0]
	}
	m.loadProxy(current.Network)
	m.categories = []Category{
		{Name: "Accounts", Group: "AI", Description: "Connect a plan, API key or local server.", Form: m.buildAccountsForm()},
		{Name: "Main Agent", Group: "AI", Description: "Workspace defaults for planning and delegation.", Form: m.buildAgentForm(current.Agents.Categories["default"], true)},
		{Name: "Researcher", Group: "AI", Description: "Workspace defaults for research and context gathering.", Form: m.buildAgentForm(current.Agents.Categories["researcher"], false)},
		{Name: "Crafter", Group: "AI", Description: "Workspace defaults for implementation work.", Form: m.buildAgentForm(current.Agents.Categories["crafter"], false)},
		{Name: "Errand", Group: "AI", Description: "Workspace defaults for mechanical tasks.", Form: m.buildAgentForm(current.Agents.Categories["errand"], false)},
		{Name: "Memory", Group: "AI", Description: "Choose what agents remember and recall.", Form: m.buildMemoryForm(current.Memory)},
		{Name: "Connection", Group: "Network", Description: "Set time limits for network requests.", Form: m.buildNetworkConnectionForm(current.Network)},
		{Name: "Proxy", Group: "Network", Description: "Choose how Crude reaches the network.", Form: m.buildProxyForm()},
		{Name: "Certificates", Group: "Network", Description: "Choose which certificates to trust.", Form: m.buildNetworkCertificatesForm(current.Network)},
		{Name: "Remote access", Group: "Network", Description: "Connect a device.", Form: m.buildRemoteAccessForm(current.Network)},
		{Name: "Command Safety", Group: "AI", Description: "Choose which commands need approval.", Form: m.buildSafetyForm(current.Safety)},
		{Name: "Auto Review", Group: "AI", Description: "An agent reviews requests for you.", Form: m.buildAutoReviewPolicyForm(current.Safety.AutoPermission)},
		{Name: "Appearance", Group: "IDE", Description: "Choose colors, text and layout.", Form: appearanceForm(current.Theme, current.UI, m.nerdFont(current.UI.UseNerdFont), m.usageRingField(current.UI), m.agentRailField(current.UI))},
		{Name: "Editor", Group: "IDE", Description: "Set editing and save preferences.", Form: formModel(
			ui.SeparatorFieldState("editing", "Editing"),
			tabSizeField(editor.TabSize),
			ui.BoolFieldState("word-wrap", "Word wrap", editor.WordWrap, "Wrap long lines inside the editor instead of scrolling sideways."),
			wrapColumnField(editor.WordWrapColumn),
			ui.BoolFieldState("line-numbers", "Line numbers", editor.LineNumbers, "Show the number of each line."),
			ui.SegmentedFieldState("syntax-theme", "Syntax colors", []ui.FormOption{{ID: setting.SyntaxThemeAuto, Label: "Theme"}, {ID: "catppuccin", Label: "Catppuccin"}, {ID: "dracula", Label: "Dracula"}, {ID: "github", Label: "GitHub"}, {ID: "monokai", Label: "Monokai"}, {ID: "solarized", Label: "Solarized"}}, editor.SyntaxTheme, "The colors of source code. Theme uses those of the window."),
			ui.SegmentedFieldState("render-whitespace", "Show whitespace", []ui.FormOption{{ID: "none", Label: "Never"}, {ID: "boundary", Label: "At edges"}, {ID: "all", Label: "Always"}}, editor.RenderWhitespace, "Show spaces and tabs as small marks. At edges marks the start and the end of a line."),
			ui.BoolFieldState("indent-guides", "Indent guides", editor.IndentGuides, "Show lines at each indentation step."),
			ui.BoolFieldState("minimap", "Minimap", editor.Minimap, "A small map of the file beside the text."),
			ui.SegmentedFieldState("text-direction", "Line direction", []ui.FormOption{{ID: setting.EditorTextDirectionByLine, Label: "By line"}, {ID: setting.EditorTextDirectionLTR, Label: "Left to right"}}, editor.TextDirectionOrDefault(), "By line starts an Arabic, Hebrew or Persian line at the right."),
			ui.SegmentedFieldState("markdown-view", "Open documents in", []ui.FormOption{{ID: setting.MarkdownViewPreview, Label: "Preview"}, {ID: setting.MarkdownViewSplit, Label: "Side by side"}, {ID: setting.MarkdownViewSource, Label: "Source"}}, editor.MarkdownViewOrDefault(), "For Markdown, Typst and SVG files. Alt+V changes the view of one file."),
			ui.SelectFieldState("markdown-headings", "Markdown headings", editor.MarkdownHeadingsOrDefault(), []ui.FormOption{
				{ID: setting.MarkdownHeadingsAuto, Label: "Automatic"},
				{ID: setting.MarkdownHeadingsTerminal, Label: "Large text"},
				{ID: setting.MarkdownHeadingsGraphics, Label: "Pictures"},
				{ID: setting.MarkdownHeadingsText, Label: "Normal text"},
			}, "Automatic uses the best that your terminal can show. Large text needs OSC 66. Pictures need Kitty or Sixel graphics."),
			ui.SegmentedFieldState("document-colors", "Document colors", []ui.FormOption{{ID: setting.DocumentColorsTheme, Label: "Match the theme"}, {ID: setting.DocumentColorsOriginal, Label: "Original"}}, editor.DocumentColorsOrDefault(), "On a dark theme, white pages and drawings take the colors of the theme. Photographs keep theirs."),
			ui.SeparatorFieldState("indentation", "Indentation"),
			ui.SegmentedFieldState("indent-style", "Indent with", []ui.FormOption{{ID: "auto", Label: "Detect"}, {ID: "space", Label: "Spaces"}, {ID: "tab", Label: "Tabs"}}, defaultString(editor.IndentStyle, "auto"), "Detect follows the file. An EditorConfig file comes first."),
			numberOrEmpty(capabilityIntField("indent-size", "Indent size", "columns", int64(editor.IndentSize), 0, 32, "1 to 32 columns. Leave it empty to follow the file."), editor.IndentSize == 0, "Detect"),
			ui.SeparatorFieldState("saving", "Saving"),
			newFileEncodingField(editor.NewFileEncoding),
			autoSaveModeField(editor.AutoSave),
			autoSaveDelayField(editor.AutoSaveDelay),
			ui.BoolFieldState("format-on-save", "Format when you save", editor.FormatOnSave, "Only when you save yourself. Auto save never changes your text."),
		)},
		{Name: "Code Intelligence", Group: "IDE", Description: "Set up suggestions and code checks.", Form: m.buildLSPForm(lsp)},
		{Name: "General", Group: "IDE", Description: "Manage updates, chats and attachments.", Form: m.buildGeneralForm(current.UI, current.Updates, current.History)},
		{Name: "Local History", Group: "IDE", Description: "Choose how long to keep file versions.", Form: m.buildHistoryForm(current.LocalHistory)},
	}
	m.categories = append(m.categories, Category{Name: "Agents", Group: "AI", Description: "The agents that work for you.", Form: formModel()})
	m.lspPriorities = lsp.ServerPriorities
	m.lspLanguages = cloneLSPLanguages(setting.NormalizeLSP(lsp).Languages)
	m.lspLanguagesBase = cloneLSPLanguages(m.lspLanguages)
	m.categories = append(m.categories,
		Category{Name: "Skills", Group: "AI", Description: "Find skills or add your own.", Form: formModel()},
		Category{Name: "MCP", Group: "AI", Description: "Connect tools and services.", Form: formModel()},
		Category{Name: "Sources", Group: "AI", Description: "Choose where to find skills and tools.", Form: formModel()},
		Category{Name: "Installs", Group: "AI", Description: "Choose what agents can install.", Form: m.buildAcquisitionForm()},
		Category{Name: "Language Tools", Group: "IDE", Description: "Manage project language servers.", Form: formModel()},
		Category{Name: "Terminal", Group: "IDE", Description: "Choose a shell and where it opens.", Form: m.buildTerminalForm(current.Terminal)},
		Category{Name: "Notifications", Group: "IDE", Description: "Choose when to get desktop alerts.", Form: m.buildNotificationsForm(current.UI.DesktopNotifications)},
		Category{Name: "Git", Group: "IDE", Description: "Choose how you and your agents use Git.", Form: m.buildGitForm(current)},
		Category{Name: "Voice", Group: "AI", Description: "Choose how Crude listens and speaks.", Form: m.buildVoiceForm(current.Voice)},
		Category{Name: "Errand", Group: "AI", Description: "The agent that does background work for Crude.", Form: formModel(m.errandFields(lsp)...)},
		Category{Name: "Compaction", Group: "AI", Description: "How Crude makes a long chat short.", Form: m.buildCompactionForm(current.Agents.Compaction)},
	)
	for index := range m.categories {
		m.bindForm(index)
	}
	for _, index := range []int{catMain, catResearcher, catCrafter, catErrand} {
		m.syncAgentConnection(index)
	}
	m.preferencesBase = m.preferenceBytes()
	m.collectedBase = m.AppSettings()
	return m
}

func (m *Model) preferenceBytes() []byte {
	s := m.AppSettings()
	s.Accounts = nil
	s.Capabilities.Skills, s.Capabilities.Connections, s.Capabilities.Sources = nil, nil, nil
	encoded, _ := json.Marshal(s)
	return encoded
}

// bindForm connects a category form to the page's change handling. Every
// rebuilt form uses it, so no edit escapes the automatic save.
func (m *Model) bindForm(index int) {
	form := m.categories[index].Form
	if form == nil {
		return
	}
	form.OnChanged(func(fieldID string) {
		m.handleFieldChanged(index, fieldID)
		m.changed(typedField(form.Field(fieldID)))
	})
}

// BeginPageReset claims the page for one reset write. It waits for a running
// save, and never starts while a value cannot be saved.
func (m *Model) BeginPageReset(category int) bool {
	if m == nil || m.saving || m.resetting || m.accountBusy || m.selected != category || !m.CanResetPage() {
		return false
	}
	m.resetting, m.saveError, m.saveFailed = true, "", ""
	for _, field := range m.categories[category].Form.Fields() {
		if !field.Disabled {
			field.Disabled = true
			m.resetLocked = append(m.resetLocked, field)
		}
	}
	return true
}

// FinishPageReset releases a reset whose write failed. A successful reset
// replaces the model with the stored values instead.
func (m *Model) FinishPageReset(err error) {
	if m == nil || !m.resetting {
		return
	}
	m.resetting = false
	for _, field := range m.resetLocked {
		field.Disabled = false
	}
	m.resetLocked = nil
	if err != nil {
		m.saveFailed = usertext.Failure("Could not restore the settings", err)
		m.saveError = m.saveFailed
	}
}

// locked reports a page reset in progress. Automatic saves never lock input.
func (m *Model) locked() bool { return m != nil && m.resetting }

func (m *Model) Saving() bool {
	return m != nil && m.saving
}

// SetSaveProgress shows what the running save waits for. It is ignored when
// no save runs.
func (m *Model) SetSaveProgress(text string) {
	if m != nil && m.saving {
		m.saveProgress = text
	}
}

// SaveProgress is what the running save waits for, or empty.
func (m *Model) SaveProgress() string {
	if m == nil || !m.saving {
		return ""
	}
	return m.saveProgress
}

func (m *Model) SaveError() string {
	if m == nil {
		return ""
	}
	return m.saveError
}

func (m *Model) accountEditorDirty() bool {
	if m.accountEditor == nil {
		return false
	}
	m.storeAccountForm()
	edit := m.accountEditor
	if edit.routing != nil && edit.routing.invalidNumber() {
		return true
	}
	if edit.isNew {
		return m.categories[catAccounts].Form.AnyDirty() || edit.draft.Label != edit.suggestedLabel || edit.draft.APIKey != "" || edit.draft.OAuth != nil || edit.draft.Connection.OpenRouter != nil
	}
	return edit.forgetCompaction || edit.original != nil && !reflect.DeepEqual(*edit.original, edit.draft)
}

func (m *Model) buildHistoryForm(settings setting.LocalHistory) *ui.FormModel {
	description := "Crude keeps copies of your files, so you can go back."
	if folder := m.layerBase.Entry.FolderSummary(); folder != "" {
		description = folder + " Local History is off by default here."
	}
	extra := ui.TextAreaFieldState(fieldHistoryIgnores, "Also ignore", strings.Join(settings.ExtraIgnorePatterns, "\n"), "One pattern for each line, as in .gitignore.")
	extra.Rows = 4
	return formModel(
		ui.SeparatorFieldState("history-capture", "What to keep"),
		ui.BoolFieldState(fieldHistoryEnabled, "Keep local history", settings.EnabledValue(), description),
		ui.BoolFieldState(fieldHistoryGitIgnore, "Skip ignored files", settings.UseGitIgnoreValue(), "Leave out what .gitignore names and what builds make."),
		ui.BoolFieldState(fieldHistoryExternal, "Include other programs", settings.CaptureExternalValue(), "Also keep what commands and other editors change."),
		ui.NumberFieldState(fieldHistoryMaxFile, "Skip files over", settings.MaxFileSizeMB, "MB", "Crude keeps no copies of larger files."),
		ui.NumberFieldState(fieldHistoryDebounce, "Wait before a copy", settings.DebounceMS, "ms", "Changes that follow each other become one copy."),
		ui.NumberFieldState(fieldHistoryReconcile, "Look for changes every", settings.ReconcileIntervalSeconds, "seconds", "Finds changes that your system did not report."),
		extra,
		ui.SeparatorFieldState("history-retention", "How long to keep it"),
		ui.NumberFieldState(fieldHistoryKeepHours, "Keep everything for", settings.RetentionKeepHours, "hours", "All copies from this time stay."),
		ui.NumberFieldState(fieldHistoryKeepDaily, "Then one a day for", settings.RetentionKeepDaily, "days", "Older copies become one for each day."),
		ui.NumberFieldState(fieldHistoryMaxSnaps, "Copies at most", settings.RetentionMaxSnapshots, "snapshots", "The oldest copies go first."),
		ui.NumberFieldState(fieldHistoryBudget, "Space at most", settings.StorageBudgetMB, "MB", "The oldest copies go when the history is larger."),
		ui.SeparatorFieldState("history-restore", "Before a restore"),
		&ui.FieldState{ID: fieldHistorySafety, Label: "Keep current files", Type: ui.FieldText, Value: ui.StringValue("Always on"), ReadOnly: true, Description: "Crude always does this, so you can undo a restore."},
	)
}

func formModel(fields ...*ui.FieldState) *ui.FormModel {
	m := ui.NewFormModel()
	for _, field := range fields {
		liftUnit(field)
		m.AddField(field)
	}
	return m
}

// settingsUnits are the measurement suffixes a settings label may carry in
// parentheses. They move into the field's Unit so labels read as names
// ("Debounce") and the value reads as a quantity ("750 ms").
var settingsUnits = []string{"ms", "seconds", "minutes", "hours", "bytes", "KB", "MB", "MiB", "tokens"}

// liftUnit moves a trailing "(unit)" from a single-line field's label into
// its Unit slot.
func liftUnit(field *ui.FieldState) {
	if field == nil || field.Unit != "" || (field.Type != ui.FieldText && field.Type != ui.FieldPassword) {
		return
	}
	for _, unit := range settingsUnits {
		if suffix := " (" + unit + ")"; strings.HasSuffix(field.Label, suffix) {
			field.Label, field.Unit = strings.TrimSuffix(field.Label, suffix), unit
			return
		}
	}
}

func autoSaveModeField(mode setting.AutoSaveMode) *ui.FieldState {
	return ui.SegmentedFieldState("auto-save", "Auto save", []ui.FormOption{
		{ID: string(setting.AutoSaveOff), Label: "Off"},
		{ID: string(setting.AutoSaveAfterDelay), Label: "After a pause"},
		{ID: string(setting.AutoSaveEditorFocusChange), Label: "When you leave the file"},
		{ID: string(setting.AutoSaveTerminalFocusLoss), Label: "When you leave Crude"},
	}, string(mode), "Crude saves what you typed and never formats it. When you leave Crude needs a terminal that reports its focus.")
}

func newFileEncodingField(encoding textencoding.Encoding) *ui.FieldState {
	var options []ui.FormOption
	for _, value := range textencoding.Choices() {
		options = append(options, ui.FormOption{ID: value.Key(), Label: value.Label()})
	}
	return ui.SegmentedFieldState("new-file-encoding", "New file encoding", options, encoding.Key(),
		"For new files. You can change it when you save. Other files keep their encoding.")
}

func autoSaveDelayField(delay int) *ui.FieldState {
	field := ui.NumberFieldState("auto-save-delay", "Length of the pause", delay, "ms", "How long you must stop typing, from 250 to 60000 ms.")
	field.Validator = func(value ui.FieldValue) []string {
		delay, err := strconv.Atoi(strings.TrimSpace(value.String()))
		if err != nil || delay < 250 || delay > 60000 {
			return []string{"Enter a delay from 250 to 60000 milliseconds"}
		}
		return nil
	}
	return field
}

// appearanceColorFields builds read-only hex+swatch rows reflecting the active
// preset (or an explicit override string when set). They are not editable:
// palette changes happen by cycling the preset.
func appearanceColorFields(preset string, overrides setting.Theme) []*ui.FieldState {
	th := theme.FromPreset(preset)
	resolve := func(override string, col color.Color) string {
		if override != "" {
			return override
		}
		return rendering.ThemeColorToHex(col)
	}
	c := th.Colors
	return []*ui.FieldState{
		readOnlyColorField("background", "Background", resolve(overrides.Bg, c.Bg)),
		readOnlyColorField("foreground", "Text", resolve(overrides.Fg, c.Fg)),
		readOnlyColorField("accent", "Accent", resolve(overrides.Accent, c.Accent)),
		readOnlyColorField("accent2", "Secondary accent", resolve(overrides.Accent2, c.Accent2)),
		readOnlyColorField("subpane-bg", "Panel background", resolve(overrides.SubPaneBg, c.SubPaneBg)),
		readOnlyColorField("border", "Border", resolve(overrides.Border, c.Border)),
		readOnlyColorField("selection", "Selection", resolve(overrides.Selection, c.Selection)),
	}
}

func readOnlyColorField(id, label, hex string) *ui.FieldState {
	v := ui.StringValue(hex)
	return &ui.FieldState{
		ID: id, Label: label, Type: ui.FieldText,
		Value: v, Initial: v, ReadOnly: true,
		Description: "Choose a theme to change the palette.",
	}
}

func (m *Model) buildAccountsForm() *ui.FormModel {
	return m.buildAccountEditorForm()
}

func cloneAccounts(src map[string]provider.Account) map[string]provider.Account {
	out := make(map[string]provider.Account, len(src))
	for id, a := range src {
		out[id] = provider.CloneAccount(a)
	}
	return out
}

// AccountOrder lists saved connections in the same order as Settings.
func AccountOrder(accounts map[string]provider.Account) []string {
	ids := slices.Collect(maps.Keys(accounts))
	slices.SortFunc(ids, func(a, b string) int {
		if c := strings.Compare(strings.ToLower(setting.AccountName(accounts, a)), strings.ToLower(setting.AccountName(accounts, b))); c != 0 {
			return c
		}
		if c := strings.Compare(accountConnectionLabel(accounts[a]), accountConnectionLabel(accounts[b])); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return ids
}

// AccountAgent names the service or the agent program of an account, as
// ui.TokenSet.AgentLogo knows it.
func AccountAgent(account provider.Account) string {
	if account.Connection.APIStandard == provider.AgentProtocolID {
		if address, err := provider.ParseAgentAddress(account.Connection.ProviderURL); err == nil && address.Registry != "" {
			return address.Registry
		}
	}
	return account.ProviderID
}

// accountRows lists the saved accounts by name, each with its connection,
// the agents that run on it and its credentials. Cells: account, connection,
// used by, credentials (see settingsAccountTable).
func (m *Model) accountRows() []ui.TableRow {
	users := m.accountUsers()
	query := strings.TrimSpace(m.accountQuery)
	match := textsearch.CompileFilter(query)
	ids := AccountOrder(m.accounts)
	rows := make([]ui.TableRow, 0, len(ids))
	for _, id := range ids {
		a := m.accounts[id]
		if query != "" && !match.MatchRow(setting.AccountName(m.accounts, id), accountConnectionLabel(a), a.Connection.ProviderURL, a.Connection.APIStandard, usedByText(users[id])) {
			continue
		}
		status := "No credentials"
		switch {
		case a.Connection.AuthType == provider.AuthNone:
			status = "No key needed"
		case a.OAuth != nil && a.OAuth.AccessToken != "":
			status = "Sign-in stored"
		case a.APIKey != "":
			status = "API key configured"
		}
		names := users[id]
		usedRole := ui.ColorMuted
		if len(names) > 0 {
			// The count reads as a link: its agent names open on hover.
			usedRole = ui.ColorAccent2
		}
		rows = append(rows, ui.TableRow{ID: id, Payload: names, Cells: []ui.TableCell{
			{Text: setting.AccountName(m.accounts, id)}, {Text: accountConnectionLabel(a), Role: ui.ColorMuted}, {Text: usedByCell(names), Role: usedRole}, {Text: status, Role: ui.ColorMuted},
		}})
	}
	return rows
}

func (m *Model) selectAccount(id string) {
	if id == m.accountID || m.accounts[id].ID != id {
		return
	}
	m.accountID = id
}
func (m *Model) connectionOptions(includeBlank bool) []ui.FormOption {
	out := []ui.FormOption{}
	if includeBlank {
		out = append(out, ui.FormOption{ID: "", Label: "Unconfigured"})
	}
	ids := make([]string, 0, len(m.accounts))
	for id := range m.accounts {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		aa, bb := m.accounts[a], m.accounts[b]
		if c := strings.Compare(aa.ProviderID, bb.ProviderID); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	for _, id := range ids {
		out = append(out, ui.FormOption{ID: id, Label: setting.AccountName(m.accounts, id)})
	}
	return out
}
func accountConnectionLabel(account provider.Account) string {
	if account.Connection.Name != "" {
		return account.Connection.Name
	}
	return account.ProviderID
}
func (m *Model) suggestAccountName(name string) string {
	used := make(map[string]bool, len(m.accounts))
	for _, a := range m.accounts {
		used[strings.ToLower(strings.TrimSpace(a.Label))] = true
	}
	label := name
	for i := 2; used[strings.ToLower(label)]; i++ {
		label = fmt.Sprintf("%s %d", name, i)
	}
	return label
}

func (m *Model) stopSignIn() {
	if e := m.accountEditor; e != nil {
		if e.cancelSignIn != nil {
			e.cancelSignIn()
			e.cancelSignIn = nil
		}
		m.authGeneration[e.draft.ID] = nextAccountRequest.Add(1)
		delete(m.authErrors, e.draft.ID)
		m.authWaitingID = ""
	}
}

func (m *Model) beginAccountEdit(create bool, providerID string) error {
	if m.accountBusy {
		return nil
	}
	edit := &accountEdit{isNew: create, connecting: create && providerID == ""}
	if create {
		id, err := provider.NewAccountID()
		if err != nil {
			return err
		}
		if providerID == "" {
			providerID = "chatgpt"
		}
		seed := provider.DefaultTemplates()[providerID]
		edit.draft = provider.Account{ID: id, ProviderID: providerID, Connection: provider.CloneTemplate(seed)}
		edit.seedID = providerID
		edit.suggestedLabel = m.suggestAccountName(seed.Name)
		edit.draft.Label = edit.suggestedLabel
		edit.newDrivenKey()
	} else {
		a, ok := m.accounts[m.accountID]
		if !ok {
			return fmt.Errorf("select an account to edit")
		}
		copy := provider.CloneAccount(a)
		edit.original = &copy
		edit.draft = provider.CloneAccount(a)
	}
	m.accountEditor = edit
	m.accountError = ""
	m.resetPlanUsage()
	m.rebuildAccountsForm()
	return nil
}

func (m *Model) beginAccountClone() error {
	if m.accountBusy {
		return nil
	}
	source, ok := m.accounts[m.accountID]
	if !ok {
		return fmt.Errorf("select an account to clone")
	}
	id, err := provider.NewAccountID()
	if err != nil {
		return err
	}
	m.accountEditor = &accountEdit{
		isNew: true, clone: true,
		seedID: source.ProviderID,
		draft: provider.Account{
			ID:         id,
			ProviderID: source.ProviderID,
			Connection: provider.CloneTemplate(source.Connection),
		},
	}
	// A copy of an MCP client account gets its own access key.
	m.accountEditor.newDrivenKey()
	m.accountError = ""
	m.resetPlanUsage()
	m.rebuildAccountsForm()
	return nil
}

func (m *Model) cancelAccountEdit() {
	if m.accountBusy {
		return
	}
	m.stopSignIn()
	m.CancelOpenRouter()
	m.accountEditor = nil
	m.resetPlanUsage()
	m.accountError = ""
	m.rebuildAccountsForm()
}

func (e *accountEdit) signingOut() bool {
	return e.disconnect && (setting.AccountChange{Before: e.original, After: &e.draft}).DisconnectsChatGPT()
}

// effectiveAccount gives Check and Add the same connection. Keep the optional
// key field editable in the draft; a saved keyless connection must explicitly
// say that it needs no credentials.
func (e *accountEdit) effectiveAccount() provider.Account {
	a := provider.CloneAccount(e.draft)
	if a.ProviderID == "custom" && a.Connection.AuthType == provider.AuthProtocol && a.APIKey == "" {
		a.Connection.AuthType = provider.AuthNone
	}
	return a
}

func (m *Model) accountEditChange() (setting.AccountChange, error) {
	if m.accountEditor == nil {
		return setting.AccountChange{}, fmt.Errorf("no account editor is open")
	}
	m.storeAccountForm()
	form := m.categories[catAccounts].Form
	form.ValidateAll()
	if form.AnyErrors() {
		return setting.AccountChange{}, fmt.Errorf("correct the highlighted fields")
	}
	edit := m.accountEditor
	a := edit.effectiveAccount()
	if a.ProviderID == "" || a.ID == "" {
		return setting.AccountChange{}, fmt.Errorf("choose a starting connection")
	}
	if err := m.validateOpenRouterEditor(); err != nil {
		return setting.AccountChange{}, err
	}
	if err := a.Connection.Validate(); err != nil {
		return setting.AccountChange{}, err
	}
	for id, existing := range m.accounts {
		if id != a.ID && strings.EqualFold(strings.TrimSpace(existing.Label), a.Label) {
			if name := form.Field(fieldAccountLabel); name != nil {
				name.Errors = []string{"Account names must be unique."}
			}
			return setting.AccountChange{}, fmt.Errorf("choose a distinct account name")
		}
	}
	if a.Connection.AuthType == provider.AuthChatGPT {
		if !edit.signingOut() && (a.OAuth == nil || a.OAuth.AccessToken == "" && a.OAuth.RefreshToken == "") {
			return setting.AccountChange{}, fmt.Errorf("sign in with ChatGPT before adding this account")
		}
	} else if a.Connection.AuthType != provider.AuthNone && a.APIKey == "" {
		if field := form.Field(fieldAPIKey); field != nil {
			field.Errors = []string{"Enter an API key for this account."}
		}
		return setting.AccountChange{}, fmt.Errorf("configure this account's credentials")
	}
	change := setting.AccountChange{ID: a.ID, ProviderID: a.ProviderID, Before: edit.original, After: &a, ForgetCompaction: edit.forgetCompaction}
	return change, nil
}

func (m *Model) accountSelectionChange(action string) (setting.AccountChange, error) {
	a, ok := m.accounts[m.accountID]
	if !ok {
		return setting.AccountChange{}, fmt.Errorf("select an account")
	}
	previous := provider.CloneAccount(a)
	change := setting.AccountChange{ID: a.ID, ProviderID: a.ProviderID, Before: &previous}
	switch action {
	case "remove":
		return change, nil
	default:
		return setting.AccountChange{}, fmt.Errorf("unknown account action")
	}
}

func (m *Model) applyAccountChange(result AccountChangeResultMsg) {
	m.accountBusy = false
	edit := m.accountEditor
	signInOnly := edit != nil && edit.signInOnly && edit.draft.ID == result.Change.ID
	if edit != nil {
		edit.signInOnly = false
	}
	if result.Err != nil {
		m.accountRemovals, m.accountsRemoved = nil, 0
		m.accountError = result.Err.Error()
		m.rebuildAccountsForm()
		return
	}
	m.accountError = ""
	if signInOnly {
		saved := provider.CloneAccount(result.Settings.Accounts[result.Change.ID])
		edit.original, edit.draft.OAuth = &saved, provider.CloneAccount(saved).OAuth
	} else {
		m.stopSignIn()
		m.CancelOpenRouter()
		m.accountEditor = nil
	}
	m.resetPlanUsage()
	if result.Change.Before != nil {
		key := accountModelKey(result.Change.ProviderID, result.Change.ID)
		delete(m.models, key)
		m.fetchGeneration[key] = nextAccountRequest.Add(1)
	}
	m.accounts = cloneAccounts(result.Settings.Accounts)
	m.accountQuery = ""
	if result.Change.After == nil {
		m.authGeneration[result.Change.ID] = nextAccountRequest.Add(1)
		m.fetchGeneration[accountModelKey(result.Change.ProviderID, result.Change.ID)]++
		m.accountID = ""
		for _, row := range m.accountRows() {
			m.accountID = row.ID
			break
		}
	} else {
		m.accountID = result.Change.ID
	}
	m.rebuildAccountsForm()
	m.refreshAgentConnectionFields()
	m.rebuildVoiceForm()
}

// A listing can publish service tiers before its own model reply arrives.
// Neither that projection nor a new display name changes the connection.
func sameModelConnection(a, b provider.Account) bool {
	return a.ID == b.ID && a.ProviderID == b.ProviderID && a.APIKey == b.APIKey &&
		reflect.DeepEqual(a.OAuth, b.OAuth) && reflect.DeepEqual(a.Connection, b.Connection)
}

// AdoptAccounts installs the account roster that another page changed, so
// account choices on this page offer it at once. The Accounts page with an
// open account editor keeps its own roster until the editor closes. It
// returns true only when the page needs to refresh its controls.
func (m *Model) AdoptAccounts(accounts map[string]provider.Account) bool {
	if m == nil || m.accountEditor != nil || maps.EqualFunc(m.accounts, accounts, func(a, b provider.Account) bool {
		return reflect.DeepEqual(a, b)
	}) {
		return false
	}
	// Model lists and pending replies belong to the saved connection, not
	// just its ID. An account can change endpoints without changing its ID.
	previous := m.accounts
	for id, old := range previous {
		if !sameModelConnection(old, accounts[id]) {
			key := accountModelKey(old.ProviderID, id)
			delete(m.models, key)
			delete(m.fetchGeneration, key)
		}
	}
	m.accounts = cloneAccounts(accounts)
	m.capabilityRevision++
	m.syncWebRouteAccount()
	if draft := m.capabilityDraft; draft != nil && draft.Field(webRouteAccount) != nil {
		selected := draft.Field(webRouteAccount).Value.String()
		if !sameModelConnection(previous[selected], m.accounts[selected]) {
			m.syncWebRouteModel()
		}
	}
	if _, ok := m.accounts[m.accountID]; !ok {
		m.accountID = ""
		for _, row := range m.accountRows() {
			m.accountID = row.ID
			break
		}
	}
	m.rebuildAccountsForm()
	m.refreshAgentConnectionFields()
	return true
}

func (m *Model) refreshAgentConnectionFields() {
	for _, index := range []int{catMain, catResearcher, catCrafter, catErrand, catAgents} {
		form := m.categories[index].Form
		if form == nil {
			continue
		}
		account := form.Field(fieldConnection)
		if account == nil {
			continue
		}
		m.syncAgentConnection(index)
		if selected := account.Value.String(); selected != "" {
			if _, exists := m.accounts[selected]; !exists {
				account.Errors = []string{"This account was removed. Choose another account."}
			} else {
				account.Errors = nil
			}
		}
	}
}

var nextAccountRequest atomic.Uint64

// SetSignIn says how the page finishes a browser sign-in: in the core, over
// the workspace's network route.
func (m *Model) SetSignIn(redeem func(context.Context, provider.ChatGPTCode) (*provider.OAuthCredentials, error)) {
	m.redeemSignIn = redeem
}

func (m *Model) SignInRequest() (string, uint64) {
	id := m.accountID
	if m.accountEditor != nil {
		id = m.accountEditor.draft.ID
	}
	m.authGeneration[id] = nextAccountRequest.Add(1)
	return id, m.authGeneration[id]
}

// Field IDs for the protocol option, capability, and sampling rows.
const (
	fieldCompactionMethod    = "compaction-method"
	fieldProtocolStore       = "protocol-store"
	fieldProtocolMediaReplay = "protocol-media-replay-recovery"
	fieldProtocolZDR         = "protocol-zdr"
	fieldProtocolSummaries   = "protocol-summaries"
	fieldProtocolTruncate    = "protocol-truncation"
	fieldProtocolTier        = "protocol-tier"
	fieldExtraBody           = "extra-body"
	fieldCtxWindow           = "model-context-window"
	fieldMaxOutput           = "model-max-output"
	fieldModalityPrefix      = "modality-"
	fieldTemperature         = "model-temperature"
	fieldTopP                = "model-top-p"
)

// serviceTierOptions turns the protocol's declared tiers into select options
// with the same speed names as every Speed control. The first tier is the wire
// default and carries the empty ID (inherit). Two native names of one speed
// (OpenAI "priority" and "fast") show once, as Fast; a saved other name stays
// visible so the choice never changes silently.
func serviceTierOptions(tiers []string, current string) []ui.FormOption {
	options := make([]ui.FormOption, 0, len(tiers))
	for i, tier := range tiers {
		if i == 0 && tier == "default" {
			options = append(options, ui.FormOption{ID: "", Label: "Model default"})
		} else if i == 0 {
			options = append(options, ui.FormOption{ID: "", Label: tierLabel(tier) + " (default)"})
			continue
		}
		role := provider.RoleServiceTier(tier)
		label := tierLabel(tier)
		if role != "" {
			label = ui.SpeedLabel(role)
			if preferred := provider.NativeServiceTier(tiers, role); preferred != tier {
				if tier != current {
					continue
				}
				label += " (" + tier + ")"
			}
		}
		if role == "flex" {
			label += " (slower, cheaper)"
		}
		options = append(options, ui.FormOption{ID: tier, Label: label})
	}
	return options
}

// tierLabel humanizes a tier identifier without a speed name ("auto" →
// "Auto").
func tierLabel(tier string) string {
	words := strings.Split(strings.ReplaceAll(tier, "-", "_"), "_")
	for i, word := range words {
		if word != "" {
			words[i] = strings.ToUpper(word[:1]) + word[1:]
		}
	}
	return strings.Join(words, " ")
}

func protocolStoreValue(settings *provider.ProtocolSettings) *bool {
	if settings == nil {
		return nil
	}
	return settings.Store
}

func protocolMediaReplayValue(settings *provider.ProtocolSettings) *bool {
	if settings == nil {
		return nil
	}
	return settings.MediaReplayRecovery
}

func protocolSummariesValue(settings *provider.ProtocolSettings) *bool {
	if settings == nil {
		return nil
	}
	return settings.ReasoningSummaries
}

// extraBodyField builds the raw-JSON power-user field: a multi-line editor
// (JSON blobs do not fit one row) validating that the input is a JSON object.
func (m *Model) extraBodyField(cfg provider.Template) *ui.FieldState {
	f := ui.TextAreaFieldState(fieldExtraBody, "Extra JSON body", formatExtraBody(cfg.ExtraBody),
		"A JSON object. Crude adds its fields to each request.")
	f.Validator = func(value ui.FieldValue) []string {
		trimmed := strings.TrimSpace(value.String())
		if trimmed == "" {
			return nil
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
			return []string{"Must be a JSON object, e.g. {\"key\": \"value\"}"}
		}
		return nil
	}
	return f
}

// formatExtraBody renders stored extras as compact JSON for editing.
func formatExtraBody(extra map[string]any) string {
	if len(extra) == 0 {
		return ""
	}
	raw, err := json.Marshal(extra)
	if err != nil {
		return ""
	}
	return string(raw)
}

// Dialer field IDs. Each row offers a ladder of concrete values; the built-in
// default leads the ladder and is labeled "(default)" so the inherited
// behavior is always visible in the control itself.
const (
	fieldDialTimeout         = "dial-request-timeout"
	fieldDialConnect         = "dial-connect-timeout"
	fieldDialAttempts        = "dial-max-attempts"
	fieldDialBackoff         = "dial-max-backoff"
	fieldDialProgressStartup = "dial-progress-startup-timeout"
	fieldDialProgressFloor   = "dial-progress-timeout-floor"
	fieldDialProgressCeiling = "dial-progress-timeout-ceiling"
)

var (
	dialTimeoutLadder  = []int{30, 60, 120, 300, 600} // default: unlimited (0)
	dialConnectLadder  = []int{5, 10, 30, 60}         // default: inherit Network
	dialAttemptsLadder = []int{1, 2, 3, 5, 10}        // default: 6
	dialBackoffLadder  = []int{15, 30, 60, 300}       // default: 30s
	dialProgressLadder = []int{15, 30, 45, 60, 120, 300, 600, 900, 1800}
)

// dialerFields builds the transport-tuning rows for one provider. A nil dialer
// selects the built-in defaults; nothing is persisted unless a row moves off
// its default.
func dialerFields(dialer *provider.DialSettings) []*ui.FieldState {
	d := dialerValue(dialer)
	startup := dialSecondsField(fieldDialProgressStartup, "First reply within", d.ProgressStartupTimeoutSeconds,
		int(provider.DefaultProgressStartupTimeout.Seconds()), dialProgressLadder,
		"How long the server can be silent before its first reply.")
	floor := dialSecondsField(fieldDialProgressFloor, "Then wait at least", d.ProgressTimeoutFloorSeconds,
		int(provider.DefaultProgressTimeoutFloor.Seconds()), dialProgressLadder,
		"A fast server gets less time, but never less than this.")
	ceiling := dialSecondsField(fieldDialProgressCeiling, "Then wait at most", d.ProgressTimeoutCeilingSeconds,
		int(provider.DefaultProgressTimeoutCeiling.Seconds()), dialProgressLadder,
		"A slow server gets more time, but never more than this.")
	backoff := dialSecondsField(fieldDialBackoff, "Longest pause", d.MaxBackoffSeconds,
		int(provider.DefaultMaxBackoff.Seconds()), dialBackoffLadder,
		"From 1 to 300 seconds. If a server asks for more, up to 5 minutes.")
	backoff.Validator = func(value ui.FieldValue) []string {
		if backoff.ReadOnly {
			return nil
		}
		seconds, err := strconv.Atoi(strings.TrimSpace(value.String()))
		if err != nil || seconds < 1 || seconds > 300 {
			return []string{"Enter a retry delay from 1 to 300 seconds."}
		}
		return nil
	}
	validateProgress := func(_ ui.FieldValue) []string {
		if startup.ReadOnly {
			return nil
		}
		policy := provider.DialSettings{
			ProgressStartupTimeoutSeconds: dialSecondsFromChoice(startup.Value.String(), int(provider.DefaultProgressStartupTimeout.Seconds())),
			ProgressTimeoutFloorSeconds:   dialSecondsFromChoice(floor.Value.String(), int(provider.DefaultProgressTimeoutFloor.Seconds())),
			ProgressTimeoutCeilingSeconds: dialSecondsFromChoice(ceiling.Value.String(), int(provider.DefaultProgressTimeoutCeiling.Seconds())),
		}
		if policy.Validate() != nil {
			return []string{"First reply within must be between the two waits below it."}
		}
		return nil
	}
	startup.Validator, floor.Validator, ceiling.Validator = validateProgress, validateProgress, validateProgress
	return []*ui.FieldState{
		ui.SeparatorFieldState("dialer", "Timeouts and retries"),
		dialSecondsField(fieldDialTimeout, "Longest request", d.RequestTimeoutSeconds, 0, dialTimeoutLadder,
			"Crude stops a request after this time. A silent server stops it earlier."),
		dialConnectField(d.ConnectTimeoutSeconds),
		startup, floor, ceiling,
		dialCountField(fieldDialAttempts, "Tries per request", d.MaxAttempts, provider.DefaultMaxAttempts, dialAttemptsLadder,
			"Crude sends a failed request again, after a longer pause each time."),
		backoff,
	}
}

func dialConnectField(seconds int) *ui.FieldState {
	field := ui.CycleFieldState(fieldDialConnect, "Stop connecting after", nil, strconv.Itoa(seconds),
		"How long the server can take to accept a connection.")
	field.Options = []ui.FormOption{{ID: "0", Label: "As in Connection"}}
	for _, option := range dialFieldOptions(seconds, 0, dialConnectLadder, "s") {
		if option.ID != "0" {
			field.Options = append(field.Options, option)
		}
	}
	field.Validator = func(value ui.FieldValue) []string {
		if field.ReadOnly {
			return nil
		}
		seconds, err := strconv.Atoi(value.String())
		if err != nil || seconds < 0 || seconds > 300 {
			return []string{"Use As in Connection, or 1 to 300 seconds."}
		}
		return nil
	}
	return field
}

// dialSecondsField renders one timeout row.
func dialSecondsField(id, label string, value, builtinDefault int, ladder []int, description string) *ui.FieldState {
	f := ui.CycleFieldState(id, label, nil, dialChoiceID(value, builtinDefault), description)
	f.Options = dialFieldOptions(value, builtinDefault, ladder, "s")
	return f
}

// dialCountField renders one unit-less count row.
func dialCountField(id, label string, value, builtinDefault int, ladder []int, description string) *ui.FieldState {
	f := ui.CycleFieldState(id, label, nil, dialChoiceID(value, builtinDefault), description)
	f.Options = dialFieldOptions(value, builtinDefault, ladder, "")
	return f
}

// dialChoiceID maps a stored value to its option ID; unset values select the
// built-in default.
func dialChoiceID(value, builtinDefault int) string {
	if value <= 0 {
		return strconv.Itoa(builtinDefault)
	}
	return strconv.Itoa(value)
}

// dialFieldOptions builds a ladder of concrete choices in natural order: the
// built-in default sits at its own value (marked "(default)") and Unlimited
// (0) comes last, so the stepper's ‹ always means less and › always more. A
// stored value outside the ladder is inserted so it stays visible and editable.
func dialFieldOptions(current, builtinDefault int, ladder []int, unit string) []ui.FormOption {
	values := append([]int{builtinDefault}, ladder...)
	if current > 0 {
		values = append(values, current)
	}
	// 0 means Unlimited: it ranks after every finite value.
	rank := func(value int) int {
		if value == 0 {
			return math.MaxInt
		}
		return value
	}
	slices.SortFunc(values, func(a, b int) int { return cmp.Compare(rank(a), rank(b)) })
	values = slices.Compact(values)
	options := make([]ui.FormOption, 0, len(values))
	for _, value := range values {
		options = append(options, ui.FormOption{
			ID:    strconv.Itoa(value),
			Label: dialChoiceLabel(value, builtinDefault, unit),
		})
	}
	return options
}

// dialChoiceLabel renders one concrete value; the built-in default is marked.
func dialChoiceLabel(value, builtinDefault int, unit string) string {
	label := strconv.Itoa(value) + unit
	if value == 0 {
		label = "Unlimited"
	}
	if value == builtinDefault {
		label += " (default)"
	}
	return label
}

// dialerValue returns a non-nil view of the stored dialer so field rendering
// never needs nil checks.
func dialerValue(dialer *provider.DialSettings) *provider.DialSettings {
	if dialer == nil {
		return &provider.DialSettings{}
	}
	return dialer
}

// dialSecondsFromChoice parses an option ID into seconds. Values equal to the
// built-in default persist as 0 (unset); 0 for the request timeout row means
// unlimited, which is itself the built-in default.
func dialSecondsFromChoice(choice string, builtinDefault int) int {
	seconds, err := strconv.Atoi(choice)
	if err != nil || seconds == builtinDefault {
		return 0
	}
	return seconds
}

// dialAttemptsFromChoice parses the attempts option ID; the built-in default
// persists as 0 (unset).
func dialAttemptsFromChoice(choice string) int {
	return dialSecondsFromChoice(choice, provider.DefaultMaxAttempts)
}

// dialerFromForm folds the connection-tuning rows back into persisted settings.
// Rows left on the built-in default persist as unset, and an all-default form
// stores nil: defaults, not a frozen copy of them.
func dialerFromForm(timeout, connect, attempts, backoff, startup, floor, ceiling string) *provider.DialSettings {
	dialer := provider.DialSettings{
		RequestTimeoutSeconds:         dialSecondsFromChoice(timeout, 0),
		ConnectTimeoutSeconds:         dialSecondsFromChoice(connect, 0),
		MaxAttempts:                   dialAttemptsFromChoice(attempts),
		MaxBackoffSeconds:             dialSecondsFromChoice(backoff, int(provider.DefaultMaxBackoff.Seconds())),
		ProgressStartupTimeoutSeconds: dialSecondsFromChoice(startup, int(provider.DefaultProgressStartupTimeout.Seconds())),
		ProgressTimeoutFloorSeconds:   dialSecondsFromChoice(floor, int(provider.DefaultProgressTimeoutFloor.Seconds())),
		ProgressTimeoutCeilingSeconds: dialSecondsFromChoice(ceiling, int(provider.DefaultProgressTimeoutCeiling.Seconds())),
	}
	if dialer == (provider.DialSettings{}) {
		return nil
	}
	return &dialer
}

// chatgptAuthFields builds the OAuth status + sign-in/sign-out rows shown in
// place of the API-key field for the ChatGPT subscription provider.
func (m *Model) chatgptAuthFields(account provider.Account) []*ui.FieldState {
	signedIn := account.OAuth != nil && (account.OAuth.AccessToken != "" || account.OAuth.RefreshToken != "")
	status := "Not signed in"
	if signedIn {
		status = "Sign-in stored"
	}
	if m.authWaitingID == account.ID {
		status = "Waiting for browser sign-in"
	}
	hint := "No API key needed."
	if signedIn {
		hint = "Choose Reconnect to use a different ChatGPT account."
	}
	if m.authWaitingID == account.ID {
		hint = "Finish sign-in in your browser. Then return to Crude."
	} else if m.accountEditor.signingOut() {
		status = "Ready to disconnect"
		hint = "Choose Update account to sign out. Your agents keep this account."
	} else if signedIn && !m.planUsageReadable() {
		status = "Signed in"
		hint = "Choose Update account to keep this sign-in."
		if m.accountEditor.isNew {
			hint = "Choose Add account to keep this sign-in."
		}
		if m.accountBusy {
			hint = "Crude saves this sign-in."
		}
	}
	statusField := ui.TextFieldState("chatgpt-status", "ChatGPT", status, hint)
	statusField.DescriptionImportant = !m.planUsageReadable() || m.authWaitingID == account.ID
	statusField.ReadOnly = true
	if message := m.authErrors[account.ID]; message != "" {
		statusField.Errors = []string{message}
	}
	fields := []*ui.FieldState{statusField}
	if m.accountEditor.isNew || !signedIn {
		return fields
	}
	return append(fields, m.planUsageFields(time.Now())...)
}

func (m *Model) rebuildAccountsForm() {
	form := m.buildAccountsForm()
	// Changing the API format or refreshing plan usage rebuilds the fields,
	// not the user's place in the same editor.
	if previous := m.categories[catAccounts].Form; previous != nil && m.accountEditor != nil {
		for _, field := range form.Fields() {
			if old := previous.Field(field.ID); field.IsSection() && old != nil {
				field.Expanded = old.Expanded
			}
		}
	}
	m.categories[catAccounts].Form = form
	m.bindForm(catAccounts)
}

// All optional topics in a Settings form share one disclosure.
func advancedSettings(help string) *ui.FieldState {
	return ui.SectionFieldState("advanced", "Advanced", help)
}

// buildAgentForm builds an agent's behavior form. When isMain is true it also
// carries the Multi-Agent enable/disable toggle so the main settings surface
// mirrors the /settings deck. Communication protocol is deliberately not an
// agent property; it is resolved from the provider at use time.
func (m *Model) buildAgentForm(cfg setting.Category, isMain bool, modelSection ...*ui.FieldState) *ui.FormModel {
	providerID := m.accounts[cfg.AccountID].ProviderID
	fields := []*ui.FieldState{
		ui.SeparatorFieldState("agent", "Agent behavior"),
		ui.SelectFieldState(fieldConnection, "Account", cfg.AccountID, m.accountOptions(cfg.AccountID), "The account that this agent uses."),
		ui.ModelFieldState(fieldModel, "Model", cfg.Model, ui.ModelOptions(m.models[accountModelKey(providerID, cfg.AccountID)]), "The models of this account. Open it to load the list."),
		thinkingSegments(cfg.ThinkingEffort),
		m.serviceTierSegments(cfg.AccountID, cfg.Model, cfg.ServiceTier),
	}
	fields = append(fields, advancedSettings("Show optional model settings."))
	fields = append(fields, modelSection...)
	fields = append(fields, m.capabilityFields(cfg)...)
	compactionField := ui.CompactionFieldState(fieldContextCompaction, cfg.ContextCompactionPercent,
		compactAtDescription(m.compactionHint(cfg.AccountID, cfg.Model)))
	retentionField := optionalNumberField(fieldContextRetention, "Keep word for word", cfg.ContextRetentionTokens, "tokens",
		"How much old text a summary keeps as it was. Empty keeps what fits.",
		setting.MinContextRetentionTokens, setting.MaxContextRetentionTokens)
	fields = append(fields, ui.SeparatorFieldState("context-management", "Long chats"),
		compactionField,
		retentionField,
	)
	fields = append(fields, m.samplingFields(cfg)...)
	prompt := ui.TextAreaFieldState("agent-instructions", "Instructions", cfg.Instructions, "What this agent must always know and do.")
	prompt.Rows = 10
	fields = append(fields, ui.TextFieldState("agent-description", "Purpose", cfg.Description, "When to use this agent."), prompt)
	if isMain {
		fields = append(fields,
			ui.SeparatorFieldState("delegation", "Delegation"),
			ui.BoolFieldState(fieldMultiAgent, "Use sub-agents",
				m.agentsEnabled(), "This agent can give parts of its work to others."),
			optionalNumberField(fieldMaxSubAgents, "Sub-agents at once", m.maxSubAgents(), "agents",
				"More of them wait for a free place. Auto is 4.", 1, setting.MaxConcurrentSubAgents),
			optionalNumberField(fieldMaxWait, "Longest wait", m.maxWaitMinutes(), "min",
				fmt.Sprintf("An agent that waits looks again after this time. Auto is %d.", setting.DefaultMaxWaitMinutes),
				1, setting.MaxWaitMinutesLimit),
			m.workMessagesField(),
			ui.SeparatorFieldState("commands", "Commands"),
			m.agentShellField(),
		)
	}
	return formModel(fields...)
}

// serviceTierSegments picks the role's processing tier. Account keeps the
// connection's own setting. syncConnection narrows the choices to the speeds
// of the effective account whenever the account changes.
func (m *Model) serviceTierSegments(accountID, modelID, current string) *ui.FieldState {
	return ui.SegmentedFieldState(fieldServiceTier, "Speed", m.speedOptions(ui.FormOption{ID: "", Label: "Account"}, accountID, modelID, current), current,
		"Fast and Ultrafast cost more. Flex is slower and cheaper.")
}

// speedOptions offers the speeds that the account's protocol can send. An
// unknown or missing account offers every speed rather than guessing.
func (m *Model) speedOptions(inherit ui.FormOption, accountID, modelID, current string) []ui.FormOption {
	native, known := []string(nil), false
	if account, ok := m.accounts[accountID]; ok {
		native, known = setting.ModelServiceTiers(account, m.models[accountModelKey(account.ProviderID, accountID)], modelID)
	}
	choices, sends := provider.SpeedChoices(native, known, current)
	return ui.SpeedOptions(inherit, choices, current, sends)
}

// thinkingSegments shows every reasoning level at once; Default leaves the
// choice to the provider.
func thinkingSegments(current string) *ui.FieldState {
	options := []ui.FormOption{{ID: "", Label: "Default"}}
	for _, level := range conversation.ThinkingLevels {
		options = append(options, ui.FormOption{ID: level, Label: ui.EffortLabel(level)})
	}
	return ui.SegmentedFieldState(fieldThinkingEffort, "Thinking", options, current,
		"How long the model thinks before it answers. More thinking costs more.")
}

const contextHelp = "How much the model can read at once. Leave empty for the value of the model."

// capabilityFields builds the Model capabilities section: window limits and
// modality toggles for the agent's model. Values left blank inherit whatever
// the model registry reports at use time, so they never freeze stale numbers.
func (m *Model) capabilityFields(cfg setting.Category) []*ui.FieldState {
	fields := []*ui.FieldState{
		ui.SeparatorFieldState("capabilities", "Model limits and attachments"),
		numericField(fieldCtxWindow, "Context window", cfg.ModelContextWindow, contextHelp),
		numericField(fieldMaxOutput, "Longest answer", cfg.ModelMaxOutput,
			"Leave empty for the value of the model."),
	}
	for _, field := range fields[1:] {
		field.Unit, field.Placeholder = "tokens", "auto"
	}
	fields[1].Inherited = cfg.ModelContextWindow == 0
	fields[2].Inherited = cfg.ModelMaxOutput == 0
	for _, modality := range provider.KnownModalities() {
		field := ui.ToggleFieldState(
			fieldModalityPrefix+modality,
			modalityLabel(modality),
			slices.Contains(cfg.ModelModalities, modality),
			modalityDescription(modality),
		)
		field.Inherited = cfg.ModelModalities == nil
		fields = append(fields, field)
	}
	return fields
}

// samplingFields builds the Sampling section: temperature and top-p overrides
// in their standard 0–2 / 0–1 ranges. Blank inherits the provider default.
func (m *Model) samplingFields(cfg setting.Category) []*ui.FieldState {
	temperature, topP := "", ""
	if cfg.ModelTemperature != nil {
		temperature = strconv.FormatFloat(*cfg.ModelTemperature, 'f', -1, 64)
	}
	if cfg.ModelTopP != nil {
		topP = strconv.FormatFloat(*cfg.ModelTopP, 'f', -1, 64)
	}
	temperatureField := ui.TextFieldState(fieldTemperature, "Temperature", temperature,
		"Use 0 to 2. Higher values add variety. Anthropic ignores this setting.")
	temperatureField.Validator = floatRangeValidator(0, 2)
	topPField := ui.TextFieldState(fieldTopP, "Top P", topP,
		"Use 0 to 1. Lower values limit word choices. Anthropic ignores this setting.")
	topPField.Validator = floatRangeValidator(0, 1)
	for _, field := range []*ui.FieldState{temperatureField, topPField} {
		field.Numeric, field.Placeholder = true, "default"
	}
	return []*ui.FieldState{
		ui.SeparatorFieldState("sampling", "Style of the answers"),
		temperatureField,
		topPField,
	}
}

// floatRangeValidator builds a validator accepting blank input or a float in
// [min, max].
func floatRangeValidator(min, max float64) func(ui.FieldValue) []string {
	return func(value ui.FieldValue) []string {
		trimmed := strings.TrimSpace(value.String())
		if trimmed == "" {
			return nil
		}
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || parsed < min || parsed > max {
			return []string{fmt.Sprintf("Must be a number between %s and %s.",
				strconv.FormatFloat(min, 'f', -1, 64), strconv.FormatFloat(max, 'f', -1, 64))}
		}
		return nil
	}
}

func intRangeValidator(min, max int) func(ui.FieldValue) []string {
	return func(value ui.FieldValue) []string {
		parsed, err := strconv.Atoi(strings.TrimSpace(value.String()))
		if err != nil || parsed < min || parsed > max {
			return []string{fmt.Sprintf("Must be an integer between %d and %d.", min, max)}
		}
		return nil
	}
}

// numericField renders an optional integer field; 0 and blank mean inherit.
func numericField(id, label string, value int, description string) *ui.FieldState {
	current := ""
	if value > 0 {
		current = strconv.Itoa(value)
	}
	f := ui.TextFieldState(id, label, current, description)
	f.Numeric = true
	f.Validator = func(v ui.FieldValue) []string {
		trimmed := strings.TrimSpace(v.String())
		if trimmed == "" {
			return nil
		}
		if n, err := strconv.Atoi(trimmed); err != nil || n <= 0 {
			return []string{"Must be a positive whole number."}
		}
		return nil
	}
	return f
}

// modalityLabel humanizes a modality constant for the toggle label.
func modalityLabel(modality string) string {
	switch modality {
	case provider.ModalityImage:
		return "Images"
	case provider.ModalityPDF:
		return "PDF documents"
	case provider.ModalityVideo:
		return "Video"
	case provider.ModalityAudio:
		return "Audio"
	}
	return strings.ToUpper(modality[:1]) + modality[1:]
}

// modalityDescription explains what each input modality toggle enables.
func modalityDescription(modality string) string {
	switch modality {
	case provider.ModalityImage:
		return "Accept image attachments."
	case provider.ModalityPDF:
		return "Accept PDF attachments."
	case provider.ModalityVideo:
		return "Accept video attachments."
	case provider.ModalityAudio:
		return "Accept audio attachments."
	}
	return "The model accepts " + modality + " attachments."
}

// agentsEnabled is a placeholder that is replaced by NewScoped wiring below;
// it reads the controller-level multi-agent flag from the model.
func (m *Model) agentsEnabled() bool {
	if m.agents != nil {
		return m.agents.Enabled
	}
	return true
}

// What Memory does; its agent and model are on the other tabs of its page.
func (m *Model) buildMemoryForm(mem setting.Memory) *ui.FormModel {
	return formModel(
		ui.SeparatorFieldState("memory-recall", "Use"),
		ui.BoolFieldState("auto-recall", "Use memories", mem.AutoRecallEnabled(), "The Memory Agent picks the saved facts that your request needs."),
		ui.NumberFieldState("recall-budget", "Space per request", mem.RecallBudgetOrDefault(setting.DefaultMemoryRecallBudget), "tokens", "The most tokens that memories add to a request."),
		ui.NumberFieldState("recall-limit", "Memories per request", mem.RecallLimitOrDefault(setting.DefaultMemoryRecallLimit), "", "The most important come first."),
		ui.SeparatorFieldState("memory-background", "Learning"),
		ui.BoolFieldState("auto-extract", "Learn from finished work", mem.AutoExtractEnabled(), "Save useful facts when an agent finishes."),
		ui.NumberFieldState("extract-every", "Learn every", mem.ExtractCadenceOrDefault(setting.DefaultMemoryExtractCadence), "turns", "Crude looks for new facts after this many turns, or when you are quiet for two minutes."),
		ui.BoolFieldState("consolidation", "Tidy memories", mem.ConsolidationEnabled(), "Join facts that say the same and let old ones go."),
	)
}

func (m *Model) buildSafetyForm(settings setting.Safety) *ui.FormModel {
	severity := func(ids ...string) []ui.FormOption {
		labels := map[string]string{"unknown": "Unknown", "safe": "Safe", "project-write": "Writes", "network": "Network", "destructive": "Destructive", "blocked": "Blocked"}
		options := make([]ui.FormOption, len(ids))
		for index, id := range ids {
			options[index] = ui.FormOption{ID: id, Label: labels[id]}
		}
		return options
	}
	riskOptions := severity("unknown", "safe", "project-write", "network", "destructive", "blocked")
	rules := ui.KeyValuesFieldState(fieldSafetyRules, "Command rules", formatCommandRules(settings.CommandRules),
		"For example, scripts/*.sh → safe. Kinds: unknown, safe, project-write, network, destructive, blocked.")
	rules.Placeholder = "Add rule"
	rules.Columns = []string{"Pattern", "Kind"}
	rules.Validator = commandRulesValidator
	var access []*ui.FieldState
	if m.scope == setting.ScopeApplication {
		reach := setting.FullAccessAllChats
		if !settings.FullAccessShared() {
			reach = setting.FullAccessOneChat
		}
		access = []*ui.FieldState{
			ui.SeparatorFieldState("full-access", "Full Access"),
			ui.SegmentedFieldState(fieldSafetyFullAccess, "Applies to", []ui.FormOption{{ID: setting.FullAccessAllChats, Label: "All chats"}, {ID: setting.FullAccessOneChat, Label: "One chat"}}, reach,
				"All chats: when you switch Full Access on or off in a chat, the other chats and new ones follow."),
		}
	}
	return formModel(append(access,
		ui.SeparatorFieldState("command-policy", "Command policy"),
		ui.SegmentedFieldState(fieldSafetyConfirmAt, "Ask before", severity("unknown", "project-write", "network", "destructive"), settings.ConfirmAt,
			"Crude asks before a command of this kind and of every more dangerous kind."),
		ui.SegmentedFieldState(fieldSafetyUnknown, "Treat unknown as", riskOptions, settings.UnknownCommandRisk,
			"For a command that Crude cannot understand."),
		ui.SegmentedFieldState(fieldSafetyScript, "Treat scripts as", riskOptions, settings.ScriptExecutionRisk,
			"For .sh files and for commands that start a shell."),
		rules,
		ui.SeparatorFieldState("safety-attention", "Notices"),
		ui.BoolFieldState(fieldSafetyNotify, "Show blocked actions", settings.NotifyDangerous != "off",
			"Keep a notice of every dangerous or blocked action. Blocks always apply."),
	)...)
}

func (m *Model) buildAutoReviewPolicyForm(settings setting.AutoPermission) *ui.FormModel {
	return formModel(m.autoReviewPolicyFields(settings)...)
}

func (m *Model) buildAutoReviewerForm() *ui.FormModel {
	auto := m.autoReviewer.Normalized()
	purpose := ui.TextFieldState("agent-description", "Purpose", "Decides if an agent may do an action", "The reviewer has no tools. You cannot change its safety rules.")
	purpose.ReadOnly = true
	instructions := ui.TextAreaFieldState("agent-instructions", "Extra restrictions", auto.Instructions,
		"Your own rules can make the review stricter, not looser.")
	instructions.Rows = 8
	instructions.Validator = func(value ui.FieldValue) []string {
		if len(strings.TrimSpace(value.String())) > 1024 {
			return []string{"Use at most 1024 bytes of additional restrictions."}
		}
		return nil
	}
	fields := []*ui.FieldState{
		ui.SelectFieldState(fieldConnection, "Account", auto.AccountID, m.accountOptions(auto.AccountID), "Errand's account, or a separate account for reviews."),
		ui.ModelFieldState(fieldModel, "Model", auto.Model, nil, "Errand's model, or a decision or chat model on the chosen account."),
		modelTypeField(fieldReviewModelType, auto.ModelType),
		m.serviceTierSegments(auto.AccountID, auto.Model, auto.ServiceTier),
		purpose, instructions,
	}
	fields = append(fields, m.autoReviewPolicyFields(auto)...)
	return formModel(fields...)
}

func (m *Model) autoReviewPolicyFields(settings setting.AutoPermission) []*ui.FieldState {
	auto := settings.Normalized()
	agentOrAsk := []ui.FormOption{{ID: "deny", Label: "Tell the agent"}, {ID: "ask", Label: "Ask me"}}
	thinking := ui.SegmentedFieldState(fieldAutoPermThinking, "Thinking effort", []ui.FormOption{
		{ID: "low", Label: "Low"}, {ID: "medium", Label: "Medium"}, {ID: "high", Label: "High"}, {ID: "max", Label: "Max"},
	}, auto.ThinkingEffort, "Low uses fewer tokens. A review fails if its model does not have the level.")
	format := ui.SegmentedFieldState(fieldAutoPermFormat, "Answer format", []ui.FormOption{
		{ID: setting.AutoPermissionFormatAuto, Label: "Auto"},
		{ID: setting.AutoPermissionFormatJSONSchema, Label: "JSON schema"},
		{ID: setting.AutoPermissionFormatJSONObject, Label: "JSON object"},
		{ID: setting.AutoPermissionFormatPrompt, Label: "Prompt only"},
	}, auto.ResponseFormat, "Auto fits most models. Choose another only if reviews fail.")
	retries := autoPermissionIntField(fieldAutoPermRetries, "Try again", auto.MaxAttempts-1, 0, 5,
		"Try again after a technical failure. A decision is final.")
	retries.Unit = "times"
	growth := ui.SegmentedFieldState(fieldAutoPermGrowth, "Tokens, later tries", []ui.FormOption{
		{ID: setting.AutoPermissionGrowthFixed, Label: "Fixed"},
		{ID: setting.AutoPermissionGrowth2x, Label: "2×"},
		{ID: setting.AutoPermissionGrowth4x, Label: "4×"},
	}, auto.RetryTokenGrowth, "Each new try can use more tokens.")
	ceiling := autoPermissionIntField(fieldAutoPermRetryCeiling, "Tokens at most", auto.MaxRetryOutputTokens, 16, 8192,
		"No try uses more.")
	ceiling.Unit = "tokens"
	confidence := autoPermissionIntField(fieldAutoPermConfidence, "How sure it must be", auto.MinAllowConfidence, 1, 100,
		"If the review is less sure, Crude does what you choose in When unsure.")
	confidence.Unit, confidence.Numeric = "%", true
	unresolved := ui.SegmentedFieldState(fieldAutoPermUnresolved, "When unsure", agentOrAsk, auto.UnresolvedMode,
		"Also used when a review fails. Neither choice runs the action.")
	timeout := autoPermissionIntField(fieldAutoPermTimeout, "Time per try", auto.TimeoutSeconds, 1, 120,
		"A review that takes longer fails. It never approves.")
	timeout.Unit = "seconds"
	initial := autoPermissionIntField(fieldAutoPermOutputTokens, "Tokens, first try", auto.MaxOutputTokens, 16, 4096,
		"The most tokens of the first answer, with its thinking.")
	initial.Unit = "tokens"
	input := autoPermissionIntField(fieldAutoPermInputBytes, "Largest request", auto.MaxInputBytes/1024, 64, 1024,
		"The review reads the action, not your conversation. 64 to 1024 KiB.")
	input.Unit = "KiB"
	return []*ui.FieldState{
		ui.SeparatorFieldState("auto-permission-section-outcomes", "Review outcomes"),
		confidence,
		ui.SegmentedFieldState(fieldAutoPermDenyMode, "When it blocks", agentOrAsk, auto.DenyMode,
			"After 3 blocks in a row, you decide. Never a permanent grant."),
		unresolved,
		thinking,
		format,
		ui.SeparatorFieldState("auto-permission-section-recovery", "If a review fails"),
		timeout,
		initial,
		retries,
		growth,
		ceiling,
		ui.SeparatorFieldState("auto-permission-section-bounds", "Size"),
		input,
	}
}

func autoPermissionIntField(id, label string, value, minValue, maxValue int, description string) *ui.FieldState {
	field := ui.TextFieldState(id, label, strconv.Itoa(value), description)
	field.Validator = intRangeValidator(minValue, maxValue)
	return field
}

func autoPermissionFromForm(current setting.AutoPermission, form *ui.FormModel) setting.AutoPermission {
	auto := current.Normalized()
	if form == nil {
		return auto
	}
	value := func(id, fallback string) string {
		if field := form.Field(id); field != nil {
			return field.Value.String()
		}
		return fallback
	}
	auto.MinAllowConfidence = parseOpt(value(fieldAutoPermConfidence, strconv.Itoa(auto.MinAllowConfidence)), auto.MinAllowConfidence)
	auto.DenyMode = value(fieldAutoPermDenyMode, auto.DenyMode)
	auto.UnresolvedMode = value(fieldAutoPermUnresolved, auto.UnresolvedMode)
	auto.ThinkingEffort = value(fieldAutoPermThinking, auto.ThinkingEffort)
	auto.ServiceTier = value(fieldServiceTier, auto.ServiceTier)
	auto.ResponseFormat = value(fieldAutoPermFormat, auto.ResponseFormat)
	auto.ModelType = value(fieldReviewModelType, auto.ModelType)
	auto.TimeoutSeconds = parseOpt(value(fieldAutoPermTimeout, strconv.Itoa(auto.TimeoutSeconds)), auto.TimeoutSeconds)
	auto.MaxOutputTokens = parseOpt(value(fieldAutoPermOutputTokens, strconv.Itoa(auto.MaxOutputTokens)), auto.MaxOutputTokens)
	auto.MaxAttempts = parseOpt(value(fieldAutoPermRetries, strconv.Itoa(auto.MaxAttempts-1)), auto.MaxAttempts-1) + 1
	auto.RetryTokenGrowth = value(fieldAutoPermGrowth, auto.RetryTokenGrowth)
	auto.MaxRetryOutputTokens = parseOpt(value(fieldAutoPermRetryCeiling, strconv.Itoa(auto.MaxRetryOutputTokens)), auto.MaxRetryOutputTokens)
	// The page shows KiB; an untouched value keeps its exact bytes.
	if kib := parseOpt(value(fieldAutoPermInputBytes, ""), auto.MaxInputBytes/1024); kib != auto.MaxInputBytes/1024 {
		auto.MaxInputBytes = kib * 1024
	}
	return auto.Normalized()
}

func validateAutoReviewPolicyForm(form *ui.FormModel) {
	if form == nil {
		return
	}
	for _, id := range []string{fieldAutoPermConfidence, fieldAutoPermFormat, fieldAutoPermTimeout, fieldAutoPermOutputTokens, fieldAutoPermRetries, fieldAutoPermRetryCeiling, fieldAutoPermInputBytes} {
		if field := form.Field(id); field != nil {
			field.Validate()
		}
	}
	initial := parseOpt(formFieldValue(form, fieldAutoPermOutputTokens), 256)
	retries := parseOpt(formFieldValue(form, fieldAutoPermRetries), 2)
	growth := formFieldValue(form, fieldAutoPermGrowth)
	ceiling := parseOpt(formFieldValue(form, fieldAutoPermRetryCeiling), 1024)
	field := form.Field(fieldAutoPermRetryCeiling)
	if field == nil || field.HasErrors() {
		return
	}
	if ceiling < initial {
		field.Errors = append(field.Errors, "The retry ceiling must be at least the first attempt budget.")
	} else if retries > 0 && growth != setting.AutoPermissionGrowthFixed && ceiling == initial {
		field.Errors = append(field.Errors, "Growing retries need a ceiling above the first attempt budget.")
	}
}

func (m *Model) validateAutoReviewFormat(form *ui.FormModel, accountID string) {
	if form == nil || accountID == "" {
		return
	}
	account := m.accounts[accountID]
	protocol, _ := provider.ProtocolByID(account.Connection.StandardForModel("", account.ProviderID))
	if field := form.Field(fieldAutoPermFormat); field != nil && !setting.SupportsReviewFormat(protocol, field.Value.String()) {
		field.Errors = append(field.Errors, "This connection does not support this format. Select Auto or Prompt only.")
	}
}

func formFieldValue(form *ui.FormModel, id string) string {
	if form == nil {
		return ""
	}
	if field := form.Field(id); field != nil {
		return field.Value.String()
	}
	return ""
}

// Command rules edit as a two-column table, one "pattern: severity" line per
// rule. The severity is the text after the last colon, so patterns may
// themselves contain colons.
func formatCommandRules(rules []setting.CommandSeverityRule) string {
	lines := make([]string, 0, len(rules))
	for _, rule := range rules {
		if strings.TrimSpace(rule.Pattern) != "" && strings.TrimSpace(rule.Risk) != "" {
			lines = append(lines, strings.TrimSpace(rule.Pattern)+": "+strings.TrimSpace(rule.Risk))
		}
	}
	return strings.Join(lines, "\n")
}

func splitCommandRule(line string) (string, string, bool) {
	before, after, ok := strings.CutLast(line, ":")
	if !ok {
		return "", "", false
	}
	pattern, risk := strings.TrimSpace(before), strings.TrimSpace(after)
	return pattern, risk, pattern != "" && risk != ""
}

func parseCommandRules(value string) []setting.CommandSeverityRule {
	var rules []setting.CommandSeverityRule
	for line := range strings.SplitSeq(value, "\n") {
		if pattern, risk, ok := splitCommandRule(line); ok {
			rules = append(rules, setting.CommandSeverityRule{Pattern: pattern, Risk: risk})
		}
	}
	return rules
}

func commandRulesValidator(value ui.FieldValue) []string {
	validRisk := map[string]bool{"unknown": true, "safe": true, "project-write": true, "network": true, "destructive": true, "blocked": true}
	for line := range strings.SplitSeq(value.String(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if _, risk, ok := splitCommandRule(line); !ok || !validRisk[risk] {
			return []string{"Each rule needs a pattern and one of: unknown, safe, project-write, network, destructive, blocked."}
		}
	}
	return nil
}

type standardDefault struct {
	ID     string
	Label  string
	Detail string
}

func standardOptions(def *standardDefault) []ui.FormOption {
	options := make([]ui.FormOption, 0, len(provider.StandardList())+1)
	if def != nil {
		options = append(options, ui.FormOption{ID: def.ID, Label: def.Label, Detail: def.Detail})
	}
	for _, standard := range provider.StandardList() {
		options = append(options, ui.FormOption{
			ID: standard.ID, Label: standard.Name, Detail: standard.Description,
		})
	}
	return options
}

func providerStandard(providerID string, cfg provider.Template) string {
	if cfg.APIStandard != "" {
		return cfg.APIStandard
	}
	return provider.DefaultStandardID(providerID)
}

func parseOpt(value string, defaultVal int) int {
	if value == "" {
		return defaultVal
	}
	if _, err := fmt.Sscanf(value, "%d", &defaultVal); err != nil {
		return defaultVal
	}
	return defaultVal
}

func (m *Model) currentForm() *ui.FormModel {
	if m == nil || m.selected < 0 || m.selected >= len(m.categories) {
		return nil
	}
	return m.categories[m.editedCategory()].Form
}

// editedCategory has the form with the connection on the page: the agent editor
// on a page about one agent.
func (m *Model) editedCategory() int {
	if _, ok := pinnedRole(m.selected); ok {
		return catAgents
	}
	return m.selected
}

func (m *Model) value(category int, fieldID string) string {
	if category < 0 || category >= len(m.categories) || m.categories[category].Form == nil {
		return ""
	}
	field := m.categories[category].Form.Field(fieldID)
	if field == nil {
		return ""
	}
	return field.Value.String()
}

// ValueForTest exposes a form field's string value for tests.
func (m *Model) ValueForTest(category int, fieldID string) string {
	return m.value(category, fieldID)
}

// SetValueForTest sets a form field value, firing the same onChanged path a
// user edit would.
func (m *Model) SetValueForTest(category int, fieldID, value string) {
	if m.locked() || category < 0 || category >= len(m.categories) || m.categories[category].Form == nil {
		return
	}
	m.categories[category].Form.SetValue(fieldID, ui.StringValue(value))
}

func (m *Model) SelectAccountForTest(id string) { m.selectAccount(id) }

func (m *Model) isAgentCategory(index int) bool {
	return index == catMain || index == catResearcher || index == catCrafter || index == catErrand || index == catAgents
}

func (m *Model) handleFieldChanged(category int, fieldID string) {
	if category == catNetworkRemoteAccess && (fieldID == fieldRemoteListen || fieldID == fieldRemoteFamily) {
		m.changeRemoteListen(fieldID)
		return
	}
	if category == catNetworkProxy {
		m.changeProxy(fieldID)
		return
	}
	if category == catLSP && fieldID == fieldAnalysisTrust {
		m.syncAnalysisChoice()
		return
	}
	if category == catErrandPage && strings.HasPrefix(fieldID, "prediction.") {
		// These fields share a combined validity contract. Revalidate the
		// retained siblings after each edit, not only the edited leaf or Save:
		// correcting the cap/endpoint must remove the old mode/protocol errors.
		for _, field := range m.categories[catErrandPage].Form.Fields() {
			if strings.HasPrefix(field.ID, "prediction.") {
				field.Validate()
			}
		}
		return
	}
	if category == catUI && fieldID == fieldOtherSessions {
		syncOtherSessions(m.categories[catUI].Form.Fields())
		return
	}
	if category == catVoice {
		m.syncVoiceForm(fieldID)
		return
	}
	if category == catNotifications && fieldID == fieldNotifyEnabled {
		syncNotificationsForm(m.categories[catNotifications].Form)
		return
	}
	if category == catTerminal && fieldID == fieldTerminalShell {
		m.syncTerminalCommand(m.categories[catTerminal].Form)
		return
	}
	if category == catAppearance && fieldID == fieldRunOn {
		// The browser keeps this choice and answers with its new state.
		field := m.fieldAt(catAppearance, fieldRunOn)
		field.Initial, field.Dirty = field.Value, false
		if m.chooseRunOn != nil {
			m.chooseRunOn(field.Value.String())
		}
		return
	}
	if category == catAppearance && fieldID == "preset" {
		m.syncAppearanceColors()
		return
	}
	if category == catCompaction {
		m.syncCompaction()
		return
	}
	if category == catAutoReviewPolicy {
		validateAutoReviewPolicyForm(m.categories[catAutoReviewPolicy].Form)
		m.autoReviewer = autoPermissionFromForm(m.autoReviewer, m.categories[catAutoReviewPolicy].Form)
		m.validateAutoReviewFormat(m.categories[catAutoReviewPolicy].Form, m.autoReviewer.AccountID)
		return
	}
	if category == catAccounts && m.accountEditor != nil {
		if fieldID == fieldPlanOffer {
			// A choice of reset is local to this read, never an account edit.
			if usage := m.planUsage.usage; usage != nil && m.planUsageReadable() {
				field := m.categories[catAccounts].Form.Field(fieldPlanOffer)
				m.planUsage.offerID = field.Value.String()
				describeOffer(field, usage.Resets.Offers)
				field.Initial, field.Dirty = field.Value, false
			}
			return
		}
		m.accountError = ""
		m.storeAccountForm()
		if fieldID == accountFieldAuthType || fieldID == accountFieldProtocol {
			m.rebuildAccountsForm()
		}
		return
	}
	if m.isAgentCategory(category) && fieldID == fieldConnection {
		form := m.categories[category].Form
		if field := form.Field(fieldModel); field != nil {
			form.SetValue(fieldModel, ui.StringValue(""))
			field.Errors, field.Loading, field.LoadMessage = nil, false, ""
		}
		if field := form.Field(fieldConnection); field != nil {
			field.Errors = nil
		}
		m.syncAgentConnection(category)
		m.autofillCapabilities(category)
		return
	}
	if m.isAgentCategory(category) && fieldID == fieldModel {
		m.syncAgentConnection(category)
	}
	if (m.isAgentCategory(category) || category == catMemory) && fieldID == fieldModel {
		m.autofillCapabilities(category)
		return
	}
	if m.isAgentCategory(category) && strings.HasPrefix(fieldID, fieldModalityPrefix) {
		for _, modality := range provider.KnownModalities() {
			if field := m.categories[category].Form.Field(fieldModalityPrefix + modality); field != nil {
				field.Inherited = false
			}
		}
		m.autofillCapabilities(category)
		return
	}
	if m.isAgentCategory(category) && (fieldID == fieldCtxWindow || fieldID == fieldMaxOutput) {
		field := m.categories[category].Form.Field(fieldID)
		field.Inherited = field.Value.IsEmpty()
		if fieldID == fieldCtxWindow {
			describeContext(field, m.modelEntry(category))
		}
		return
	}
}

func describeContext(field *ui.FieldState, entry setting.ModelEntry) {
	field.Description, field.DescriptionImportant = contextHelp, false
	if entry.MaxContextWindow <= 0 {
		return
	}
	limits := fmt.Sprintf("Maximum: %d tokens.", entry.MaxContextWindow)
	if entry.ContextWindow > 0 && entry.ContextWindow < entry.MaxContextWindow {
		limits = fmt.Sprintf("Default: %d. ", entry.ContextWindow) + limits
	}
	if !field.Inherited && parsePositiveInt(field.Value.String()) > entry.MaxContextWindow {
		limits += " Your value exceeds this limit."
	}
	field.Description, field.DescriptionImportant = limits+" "+contextHelp, true
}

func (m *Model) modelEntry(category int) setting.ModelEntry {
	accountID, modelID := m.effectiveConnection(category)
	providerID := m.accounts[accountID].ProviderID
	for _, entry := range m.models[accountModelKey(providerID, accountID)] {
		if entry.ID == modelID {
			return entry
		}
	}
	return setting.ModelEntriesFromInfos([]provider.ModelInfo{{ID: modelID}})[0]
}

// autofillCapabilities pre-fills an agent form's capability and sampling rows
// from the selected model's registry entry. Fields the registry doesn't know
// are left untouched so previously saved overrides survive a model switch.
func (m *Model) autofillCapabilities(category int) {
	form := m.categories[category].Form
	if form == nil {
		return
	}
	entry := m.modelEntry(category)
	if field := form.Field(fieldCtxWindow); field != nil {
		describeContext(field, entry)
	}
	if field := form.Field(fieldCtxWindow); field != nil && field.Inherited {
		value := ""
		if entry.ContextWindow > 0 {
			value = strconv.Itoa(entry.ContextWindow)
		}
		field.Value = ui.StringValue(value)
		field.Initial, field.Dirty = field.Value, false
	}
	if field := form.Field(fieldMaxOutput); field != nil && field.Inherited {
		value := ""
		if entry.MaxOutput > 0 {
			value = strconv.Itoa(entry.MaxOutput)
		}
		field.Value = ui.StringValue(value)
		field.Initial, field.Dirty = field.Value, false
	}
	for _, modality := range provider.KnownModalities() {
		field := form.Field(fieldModalityPrefix + modality)
		if field == nil {
			continue
		}
		supported, known := entry.ModalitySupport[modality]
		if entry.ModalitySupport == nil && entry.Modalities != nil {
			supported, known = slices.Contains(entry.Modalities, modality), true
		}
		if field.Inherited {
			field.Value = ui.StringValue(modalityChoice(supported))
			field.Initial = field.Value
			field.Dirty = false
		}
		field.DescriptionImportant = false
		field.Description = "Model card: unknown."
		if known {
			field.Description = "Model card: " + modalityChoice(supported) + "."
			if !field.Inherited && (field.Value.String() == "yes") != supported {
				field.Description = "Inconsistent: override " + field.Value.String() + "; card " + modalityChoice(supported) + "."
				field.DescriptionImportant = true
			}
		}
		if slices.Contains(entry.ConflictingModalities, modality) {
			field.Description += " Catalog entries disagree."
			field.DescriptionImportant = true
		}
	}
}

// modalityChoice renders a modality toggle's cycle value.
func modalityChoice(enabled bool) string {
	if enabled {
		return "yes"
	}
	return "no"
}

// syncAppearanceColors refreshes read-only colour rows after a preset cycle.
func (m *Model) syncAppearanceColors() {
	if m == nil || catAppearance >= len(m.categories) || m.categories[catAppearance].Form == nil {
		return
	}
	preset := m.value(catAppearance, "preset")
	form := m.categories[catAppearance].Form
	for _, field := range appearanceColorFields(preset, setting.Theme{}) {
		if f := form.Field(field.ID); f != nil {
			f.Value = field.Value
			f.Initial = field.Value
			f.Dirty = false
		}
	}
}

// Update accepts asynchronous workspace results. User interaction is owned by
// the mounted component tree rather than a parallel legacy form event loop.
func (m *Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case LanguageServerHealthMsg:
		if msg.Target == m {
			m.lspHealth, m.lspRoot = msg.Servers, msg.Root
		}
		return *m, nil
	case CodeToolsResultMsg:
		cmd := m.applyCodeToolsResult(msg)
		return *m, cmd
	case RemoteAccessResultMsg:
		cmd := m.applyRemoteAccessResult(msg)
		return *m, cmd
	case RemoteAccessWatchMsg:
		cmd := m.applyRemoteAccessWatch(msg)
		return *m, cmd
	case CapabilityResultMsg:
		m.applyCapabilityResult(msg)
	case setting.ModelCatalogUpdatedMsg:
		// The catalog lives in the core; this shell cannot re-derive model
		// cards locally. Refetch every loaded account list through the core.
		var cmds []tea.Cmd
		for accountID, account := range m.accounts {
			if _, loaded := m.models[accountModelKey(account.ProviderID, accountID)]; loaded {
				cmds = append(cmds, m.fetchModelsForAccountCmd(account.ProviderID, accountID))
			}
		}
		return *m, tea.Batch(cmds...)
	case AccountChangeResultMsg:
		if msg.Target == m {
			m.applyAccountChange(msg)
		}
	case OpenRouterDirectoryMsg:
		m.applyOpenRouterDirectory(msg)
	case VoiceModelsMsg:
		m.applyVoiceModels(msg)
	case ModelsMsg:
		m.settleAccountCheck(msg.ProviderID, msg.AccountID, msg.Generation, msg.Models, "")
		if account, ok := m.accounts[msg.AccountID]; ok && account.ProviderID == msg.ProviderID && msg.Generation > 0 && m.fetchGeneration[accountModelKey(msg.ProviderID, msg.AccountID)] == msg.Generation {
			m.setModelsForAccount(msg.ProviderID, msg.AccountID, msg.Models)
		}
	case ModelsErrorMsg:
		m.settleAccountCheck(msg.ProviderID, msg.AccountID, msg.Generation, nil, msg.Error)
		if account, ok := m.accounts[msg.AccountID]; ok && account.ProviderID == msg.ProviderID && msg.Generation > 0 && m.fetchGeneration[accountModelKey(msg.ProviderID, msg.AccountID)] == msg.Generation {
			m.setModelsErrorForAccount(msg.ProviderID, msg.AccountID, msg.Error)
		}
	case ChatGPTSignInResultMsg:
		if m.accountEditor != nil && m.accountEditor.draft.ID == msg.AccountID && m.accountEditor.draft.Connection.AuthType == provider.AuthChatGPT && msg.Generation > 0 && m.authGeneration[msg.AccountID] == msg.Generation {
			m.stopSignIn()
			if msg.Err == nil && msg.Creds != nil && msg.Creds.AccessToken != "" {
				m.setChatGPTAuth(msg.AccountID, msg.Creds, "")
			} else {
				text := "Sign-in failed"
				if msg.Err != nil {
					text = msg.Err.Error()
				}
				m.authErrors[msg.AccountID] = text
				m.rebuildAccountsForm()
			}
		}
	case PlanUsageResultMsg:
		return *m, m.applyPlanUsage(msg)
	case ProxyCheckResultMsg:
		m.applyProxyCheck(msg)
	case PlanResetResultMsg:
		return *m, m.applyPlanReset(msg)
	case ChatGPTSignOutMsg:
		if m.accountEditor != nil && m.accountEditor.draft.ID == msg.AccountID && m.accountEditor.draft.Connection.AuthType == provider.AuthChatGPT && msg.Generation > 0 && m.authGeneration[msg.AccountID] == msg.Generation {
			m.authWaitingID = ""
			m.authGeneration[msg.AccountID] = nextAccountRequest.Add(1)
			m.setChatGPTAuth(msg.AccountID, nil, "")
		}
	}
	return *m, nil
}
func (m *Model) setChatGPTAuth(id string, creds *provider.OAuthCredentials, errMsg string) {
	if m.accountEditor == nil || m.accountEditor.draft.ID != id {
		return
	}
	a := m.accountEditor.draft
	m.accountEditor.disconnect = creds == nil
	m.resetPlanUsage()
	if creds != nil {
		copy := *creds
		a.OAuth = &copy
	} else {
		a.OAuth = nil
	}
	m.accountEditor.draft = a
	delete(m.authErrors, id)
	m.fetchGeneration[accountModelKey(a.ProviderID, id)] = nextAccountRequest.Add(1)
	delete(m.models, accountModelKey(a.ProviderID, id))
	m.rebuildAccountsForm()
	if errMsg != "" {
		if f := m.categories[catAccounts].Form.Field("chatgpt-status"); f != nil {
			f.Errors = []string{errMsg}
		}
	}
}

func accountModelKey(providerID, accountID string) string { return providerID + "/" + accountID }
func (m *Model) resolvedAccount(category int) (string, string) {
	switch category {
	case catAccounts:
		if m.accountEditor != nil {
			return m.accountEditor.draft.ProviderID, m.accountEditor.draft.ID
		}
		return m.accounts[m.accountID].ProviderID, m.accountID
	default:
		id, _ := m.effectiveConnection(category)
		return m.accounts[id].ProviderID, id
	}
}
func (m *Model) OpenSelect(fieldID string) tea.Cmd {
	if m.selected == catAccounts && fieldID == openRouterScope {
		return m.openRouterModels()
	}
	if m.selected == catAccounts && slices.Contains(providerFields[:], fieldID) {
		return m.fetchOpenRouterDirectory()
	}
	if m.selected == catVoice {
		return m.openVoiceModels(fieldID)
	}
	if fieldID != fieldModel || m.currentForm() == nil {
		return nil
	}
	return m.prefetchModels(m.editedCategory())
}

// prefetchModels asks the core for the selected account's model list when a
// form showing that account has none yet. The core owns the model catalog, so
// its entries are the only source of a model's capabilities: an agent editor
// prefetches on open and on every account change, and capability rows fill as
// soon as the list arrives instead of waiting for the model dropdown.
func (m *Model) prefetchModels(category int) tea.Cmd {
	if m == nil || category < 0 || category >= len(m.categories) || m.categories[category].Form == nil {
		return nil
	}
	providerID, accountID := m.resolvedAccount(category)
	if providerID == "" || accountID == "" {
		return nil
	}
	field := m.categories[category].Form.Field(fieldModel)
	if field == nil || len(field.Options) > 0 || field.Loading {
		return nil
	}
	if models, loaded := m.models[accountModelKey(providerID, accountID)]; loaded && len(models) > 0 {
		field.Options = m.parentModelOptions(accountID, m.parentOf(category))
		m.autofillCapabilities(category)
		return nil
	}
	field.Loading, field.LoadMessage = true, "Fetching models…"
	return m.fetchModelsForAccountCmd(providerID, accountID)
}
func (m *Model) fetchModelsForAccountCmd(providerID, accountID string) tea.Cmd {
	account, ok := cloneAccounts(m.accounts)[accountID]
	if m.accountEditor != nil && m.accountEditor.draft.ID == accountID {
		m.storeAccountForm()
		account = m.accountEditor.effectiveAccount()
		ok = true
	}
	if !ok || account.ProviderID != providerID {
		return nil
	}
	effective := account.Connection
	key := accountModelKey(providerID, accountID)
	m.fetchGeneration[key] = nextAccountRequest.Add(1)
	generation := m.fetchGeneration[key]
	return func() tea.Msg {
		return FetchModelsMsg{Target: m, ProviderID: providerID, AccountID: accountID, Generation: generation, BaseURL: effective.ProviderURL, APIKey: account.APIKey, StandardID: providerStandard(providerID, effective), Account: account}
	}
}
func (m *Model) setModelsForAccount(providerID, accountID string, models []setting.ModelEntry) {
	m.models[accountModelKey(providerID, accountID)] = models
	m.setSecondaryModels(providerID, accountID, models, "")
	m.setWebRouteModels(providerID, accountID, models, "")
	for index := range m.categories {
		if !m.isAgentCategory(index) && index != catMemory {
			continue
		}
		pid, aid := m.resolvedAccount(index)
		if pid != providerID || aid != accountID {
			continue
		}
		if field := m.categories[index].Form.Field(fieldModel); field != nil {
			field.Options = m.parentModelOptions(accountID, m.parentOf(index))
			field.Errors, field.Loading, field.LoadMessage = nil, false, ""
		}
		if m.isAgentCategory(index) {
			m.syncAgentConnection(index)
			m.autofillCapabilities(index)
		}
	}
}
func (m *Model) setModelsErrorForAccount(providerID, accountID, message string) {
	m.setWebRouteModels(providerID, accountID, nil, message)
	m.setSecondaryModels(providerID, accountID, nil, message)
	for index := range m.categories {
		if !m.isAgentCategory(index) && index != catMemory {
			continue
		}
		pid, aid := m.resolvedAccount(index)
		if pid != providerID || aid != accountID {
			continue
		}
		if field := m.categories[index].Form.Field(fieldModel); field != nil {
			field.Errors, field.Loading, field.LoadMessage = []string{message}, false, ""
		}
	}
}

// SelectedCategory returns the index of the current settings category.
func (m *Model) SelectedCategory() int { return m.selected }

// Categories exposes the settings pages for tests that assert painted rail
// content after navigation.
func (m *Model) Categories() []Category { return m.categories }

// Scope returns the settings scope that the form edits.
func (m *Model) Scope() setting.Scope {
	if m == nil || m.scope == "" {
		return setting.ScopeApplication
	}
	return m.scope
}

// SetScope switches the form between application and workspace settings.
func (m *Model) SetScope(scope setting.Scope) {
	if m.scope == scope {
		return
	}
	m.storeAccountForm()
	m.cancelRemoteAccess()
	m.cancelCodeTools()
	m.scope = scope
	if scope == setting.ScopeWorkspace && m.selected == catAccounts {
		m.SelectCategory(catUI)
	}
	if len(m.categories) > catAccounts {
		m.rebuildAccountsForm()
	}
	if len(m.categories) > catNetworkCertificates {
		m.rebuildNetworkForms()
		m.collectNetwork(&m.collectedBase.Network)
	}
	m.syncAnalysisScope()
	m.syncPredictionScope()
	m.syncUpdatesScope()
	m.rebuildVoiceForm()
}

// Overrides returns the workspace overrides that the draft would save.
func (m *Model) Overrides() setting.WorkspaceOverrides {
	if m.Scope() != setting.ScopeWorkspace {
		return setting.WorkspaceOverrides{}
	}
	out := m.storedOverrides
	_ = setting.ApplyEdits(&out, m.Edits())
	return out
}

// Edits carries only actual changes within this draft. Comparing against the
// initial collectors excludes display-derived account/provider/catalog facts.
func (m *Model) Edits() []setting.Edit {
	edits := setting.Edits(m.collectedBase, m.AppSettings())
	filtered := edits[:0]
	for _, edit := range edits {
		if len(edit.Path) == 0 || edit.Path[0] == "accounts" || (edit.Path[0] == "analysis" || edit.Path[0] == "prediction") && m.Scope() != setting.ScopeWorkspace || edit.Path[0] == "capabilities" && (len(edit.Path) < 2 || edit.Path[1] != "acquisition") || (edit.Path[0] == "updates" || edit.Path[0] == "voice") && m.Scope() != setting.ScopeApplication {
			continue
		}
		leaf := edit.Path[len(edit.Path)-1]
		if edit.Path[0] == "agents" && (leaf == "Provider" || leaf == "ProviderURL" || leaf == "APIStandard" || leaf == "ModelInputPrice" || leaf == "ModelOutputPrice" || leaf == "ModelCachePrice" || leaf == "ModelSupportsTools") {
			continue
		}
		if m.Scope() == setting.ScopeWorkspace && setting.ValidateWorkspaceNetworkEdits([]setting.Edit{edit}) != nil {
			continue // the application's network settings changed below this page
		}
		if m.Scope() == setting.ScopeWorkspace && slices.Equal(edit.Path, []string{"network", "proxy_mode"}) && string(edit.After) == `""` {
			edit.After = nil // the application's choice, also when it changes later
		}
		// A cleared workspace limit selects Auto. Null would restore the
		// parent's fixed value. Only convert actual edits, never scope changes.
		if m.Scope() == setting.ScopeWorkspace && len(edit.Path) == 3 && edit.Path[0] == "agents" && edit.Path[1] == "compaction" && string(edit.After) == "null" {
			switch leaf {
			case "percent":
				edit.After = json.RawMessage(strconv.Itoa(setting.AutomaticCompaction))
			case "keep_tokens":
				edit.After = json.RawMessage("0")
			}
		}
		filtered = append(filtered, edit)
	}
	if m.Scope() == setting.ScopeWorkspace {
		for _, path := range m.resetPaths {
			filtered = slices.DeleteFunc(filtered, func(e setting.Edit) bool {
				return len(e.Path) >= len(path) && slices.Equal(e.Path[:len(path)], path)
			})
			filtered = append(filtered, setting.Edit{Path: path})
			for _, edit := range setting.Edits(m.appDefaults, m.AppSettings()) {
				if len(edit.Path) >= len(path) && slices.Equal(edit.Path[:len(path)], path) {
					if edit.Path[0] == "agents" && edit.Path[len(edit.Path)-1] == "Provider" {
						continue
					}
					filtered = append(filtered, edit)
				}
			}
		}
	}
	return filtered
}

func (m *Model) resetWorkspacePath(path ...string) {
	if m.Scope() == setting.ScopeWorkspace {
		if !slices.ContainsFunc(m.resetPaths, func(p []string) bool { return slices.Equal(p, path) }) {
			m.resetPaths = append(m.resetPaths, slices.Clone(path))
		}
	}
}

// SectionResetModel installs the committed page reset while keeping the
// user's unsaved edits on other pages.
func (m *Model) SectionResetModel(application, effective setting.App, overrides setting.WorkspaceOverrides, category int) *Model {
	ownership, _ := pageOwnershipFor(category, m.Scope())
	return m.rebased(application, effective, overrides, func(e setting.Edit) bool { return !ownership.owns(e.Path) }, nil)
}

// SavedModel continues on the persisted settings after a successful Save:
// every edit is now the baseline, and the page and search are kept.
func (m *Model) SavedModel(application, effective setting.App, overrides setting.WorkspaceOverrides) *Model {
	return m.rebased(application, effective, overrides, nil, nil)
}

// AccountRemovedModel continues on the committed settings after an account
// was removed. The core released the account's uses in the same write; the
// unsaved edits are kept, except that they cannot name the account either.
// The page, search and browsed account are kept.
func (m *Model) AccountRemovedModel(application, effective setting.App, overrides setting.WorkspaceOverrides, accountID string) *Model {
	next := m.rebased(application, effective, overrides, func(setting.Edit) bool { return true }, func(draft *setting.App) {
		setting.ReleaseAccount(draft, accountID)
	})
	if _, ok := next.accounts[m.accountID]; ok {
		next.accountID = m.accountID
	}
	next.accountRemovals, next.accountsRemoved = m.accountRemovals, m.accountsRemoved+1
	return next
}

// rebased builds a model on committed layers, re-applying the unsaved edits
// keep selects, or none when it is nil. The draft base is the layer the scope
// edits: effective settings for a workspace, application settings otherwise.
// prepare, when set, adjusts the draft after the edits.
func (m *Model) rebased(application, effective setting.App, overrides setting.WorkspaceOverrides, keep func(setting.Edit) bool, prepare func(*setting.App)) *Model {
	// Every open page comes here when any setting changes, mostly with nothing
	// to keep. Finding the edits and a second form cost most of that.
	var pending []setting.Edit
	if keep == nil {
		keep = func(setting.Edit) bool { return false }
	} else {
		pending = slices.DeleteFunc(m.Edits(), func(e setting.Edit) bool { return !keep(e) })
	}
	base := effective
	if m.Scope() != setting.ScopeWorkspace {
		base = application
	}
	baseline := NewScoped(m.th, base, m.presets, m.Scope(), application, overrides)
	next := baseline
	if len(pending) > 0 || prepare != nil {
		draft := setting.CloneApp(base)
		_ = setting.ApplyEdits(&draft, pending)
		if prepare != nil {
			prepare(&draft)
		}
		// Edits patch persisted fields; the live inventory is observation metadata.
		draft.Entry = base.Entry
		draft.TerminalShells, draft.AgentShells = base.TerminalShells, base.AgentShells
		next = NewScoped(m.th, draft, m.presets, m.Scope(), application, overrides)
		next.collectedBase, next.layerBase, next.preferencesBase = baseline.collectedBase, baseline.layerBase, baseline.preferencesBase
		next.lspLanguagesBase = baseline.lspLanguagesBase
	}
	m.retainInvalidWrapColumn(next, keep)
	if slices.ContainsFunc(pending, func(e setting.Edit) bool { return e.Path[0] == "network" }) || m.proxyNeedsAddress() && keep(setting.Edit{Path: []string{"network"}}) {
		next.proxy = m.proxy
		next.rebuildProxyForm()
	}
	next.selected = m.selected
	next.capabilitySnapshot = m.capabilitySnapshot
	next.SetRunOn(m.runOn, m.chooseRunOn)
	next.redeemSignIn = m.redeemSignIn
	return next
}

func (m *Model) SelectCategory(index int) {
	if index >= 0 && index < len(m.categories) && (index != catAccounts || m.Scope() == setting.ScopeApplication) {
		if m.selected == catLanguageServers && index != m.selected {
			m.cancelCodeTools()
			m.codeTools.detail, m.codeTools.notice = "", ""
		}
		if m.selected == catNetworkRemoteAccess && index != m.selected {
			m.cancelRemoteAccess()
			m.rebuildRemoteAccessStatus()
		}
		m.selected = index
	}
}

func (m *Model) CategoryItems() []ui.ListItem {
	visible := m.pageOrder()
	items := make([]ui.ListItem, 0, len(visible)*2)
	lastGroup := ""
	for _, index := range visible {
		category := m.categories[index]
		if category.Group != lastGroup {
			if lastGroup != "" {
				items = append(items, ui.ListItem{ID: "settings/gap/" + strings.ToLower(category.Group), Spacer: true})
			}
			items = append(items, ui.ListItem{ID: "settings/group/" + strings.ToLower(category.Group), Label: category.Group, Header: true})
			lastGroup = category.Group
		}
		item := ui.ListItem{ID: fmt.Sprintf("settings/category/%d", index), Label: category.Name, Payload: index}
		if m.Scope() == setting.ScopeApplication && m.workspaceOverridesPage(index) {
			item.Detail = railWorkspaceMarker.ForFont(panelchrome.NerdFont(m.th))
			if panelchrome.NerdFont(m.th) {
				item.Detail += " " // the pencil is wider than its cell, and the row has a round end
			}
			item.Tooltip = "This workspace changes values on this page."
		}
		items = append(items, item)
	}
	return items
}

// railWorkspaceMarker tags a page whose values this workspace changes.
var railWorkspaceMarker = ui.ActionIcon{Text: "W", Nerd: "\uf040"} // cod-edit

func (m *Model) workspaceOverridesPage(index int) bool {
	switch index {
	case catAgents, catMain, catResearcher, catCrafter, catErrand:
		if m.workspaceOverridesOwned(catAgents) {
			return true
		}
		return false
	case catErrandPage:
		return m.workspaceOverridesOwned(index) || m.storedOverrides.CategoryOverridden("prediction")
	case catCompaction:
		return m.workspaceOverridesOwned(index)
	case catLSP:
		return m.storedOverrides.CategoryOverridden("lsp") || m.storedOverrides.CategoryOverridden("analysis")
	case catLanguageServers:
		return m.storedOverrides.CategoryOverridden("lsp")
	case catAppearance:
		return m.workspaceOverridesOwned(index)
	case catEditor:
		return m.storedOverrides.CategoryOverridden("editor")
	case catUI, catNotifications, catGit, catSafety:
		return m.workspaceOverridesOwned(index)
	case catMemory:
		return m.storedOverrides.CategoryOverridden("memory")
	case catAutoReviewPolicy:
		return m.workspaceOverridesOwned(index)
	case catHistory:
		return m.storedOverrides.CategoryOverridden("local_history")
	case catTerminal:
		return m.storedOverrides.CategoryOverridden("terminal")
	case catNetworkProxy:
		return m.storedOverrides.CategoryOverridden("network")
	case catSkills, catMCP, catSources, catAcquisition:
		var groups map[string]json.RawMessage
		_ = json.Unmarshal(m.storedOverrides.Capabilities, &groups)
		key := map[int]string{catSkills: "skills", catMCP: "connections", catSources: "sources", catAcquisition: "acquisition"}[index]
		return len(groups[key]) > 0
	}
	return false
}

// pageOrder lists the pages in sidebar order. Agent roles live inside the
// Agents page.
func (m *Model) pageOrder() []int {
	indices := make([]int, 0, len(m.categories))
	for index := range m.categories {
		if index == catAgents || !m.isAgentCategory(index) {
			indices = append(indices, index)
		}
	}
	slices.SortStableFunc(indices, func(left, right int) int {
		leftGroup, rightGroup := m.categories[left].Group, m.categories[right].Group
		if leftGroup == rightGroup {
			return railPosition(left) - railPosition(right)
		}
		return slices.Index(railGroups, leftGroup) - slices.Index(railGroups, rightGroup)
	})
	return indices
}

// IDE settings are first. Within IDE, start with everyday preferences and
// keep the two language pages next to each other.
var railGroups = []string{"IDE", "AI", networkGroupName}
var idePages = []int{catUI, catAppearance, catEditor, catTerminal, catNotifications, catLSP, catLanguageServers, catGit, catHistory}

// The agents come first, then the ones that Crude runs itself, what agents may
// do, and what they can use. Voice follows Agents: it is how you talk to them.
var aiPages = []int{catAccounts, catAgents, catVoice, catErrand, catErrandPage, catMemory, catCompaction, catSafety, catAutoReviewPolicy, catSkills, catMCP, catSources, catAcquisition}

func railPosition(index int) int {
	for _, pages := range [][]int{idePages, aiPages} {
		if position := slices.Index(pages, index); position >= 0 {
			return position
		}
	}
	return index
}

const networkGroupName = "Network"

const (
	catAccounts = iota
	catMain
	catResearcher
	catCrafter
	catErrand
	catMemory
	catNetworkConnection
	catNetworkProxy
	catNetworkCertificates
	catNetworkRemoteAccess
	catSafety
	catAutoReviewPolicy
	catAppearance
	catEditor
	catLSP
	catUI
	catHistory
	catAgents
	catSkills
	catMCP
	catSources
	catAcquisition
	catLanguageServers
	catTerminal
	catNotifications
	catGit
	catVoice
	catErrandPage // the page; catErrand is the agent
	catCompaction
)

// AppSettings returns the values held by the shared form models.
func (m *Model) AppSettings() setting.App {
	var settings setting.App
	m.collectAccounts(&settings)
	m.collectAgents(&settings.Agents)
	m.collectMemory(&settings.Memory)
	m.collectNetwork(&settings.Network)
	m.collectSafety(&settings.Safety)
	m.collectHistory(&settings.LocalHistory)
	m.collectAppearance(&settings.Theme)
	m.collectEditor(&settings.Editor)
	m.collectLSP(&settings.LSP)
	settings.Analysis = m.collectAnalysis()
	settings.Prediction = m.collectPrediction()
	m.collectUI(&settings.UI)
	m.collectTerminal(&settings.Terminal)
	m.collectGit(&settings.Git)
	m.collectUpdates(&settings.Updates)
	m.collectOtherSessions(&settings.History)
	m.collectVoice(&settings.Voice)
	settings.Capabilities = capability.Clone(m.capabilities)
	settings.Capabilities.Acquisition = m.acquisitionFromForm()
	return settings
}

func (m *Model) collectHistory(settings *setting.LocalHistory) {
	patterns := strings.FieldsFunc(m.value(catHistory, fieldHistoryIgnores), func(r rune) bool { return r == '\n' || r == '\r' })
	for index := range patterns {
		patterns[index] = strings.TrimSpace(patterns[index])
	}
	*settings = setting.LocalHistory{
		Enabled:                     onOff(m.value(catHistory, fieldHistoryEnabled) == "on"),
		UseGitIgnore:                onOff(m.value(catHistory, fieldHistoryGitIgnore) == "on"),
		CaptureExternalChanges:      onOff(m.value(catHistory, fieldHistoryExternal) == "on"),
		SafetySnapshotBeforeRestore: "on",
		MaxFileSizeMB:               parseOpt(m.value(catHistory, fieldHistoryMaxFile), 100),
		DebounceMS:                  parseOpt(m.value(catHistory, fieldHistoryDebounce), 750),
		ReconcileIntervalSeconds:    parseOpt(m.value(catHistory, fieldHistoryReconcile), 60),
		RetentionKeepHours:          parseOpt(m.value(catHistory, fieldHistoryKeepHours), 24),
		RetentionKeepDaily:          parseOpt(m.value(catHistory, fieldHistoryKeepDaily), 30),
		RetentionMaxSnapshots:       parseOpt(m.value(catHistory, fieldHistoryMaxSnaps), 500),
		StorageBudgetMB:             parseOpt(m.value(catHistory, fieldHistoryBudget), 1024),
		ExtraIgnorePatterns:         patterns,
	}
}

func (m *Model) collectMemory(cfg *setting.Memory) {
	*cfg = setting.Memory{
		AutoRecall:         onOff(m.value(catMemory, "auto-recall") == "on"),
		AutoExtract:        onOff(m.value(catMemory, "auto-extract") == "on"),
		Consolidation:      onOff(m.value(catMemory, "consolidation") == "on"),
		RecallBudgetTokens: parseOpt(m.value(catMemory, "recall-budget"), setting.DefaultMemoryRecallBudget),
		RecallLimit:        parseOpt(m.value(catMemory, "recall-limit"), setting.DefaultMemoryRecallLimit),
		ExtractEveryTurns:  parseOpt(m.value(catMemory, "extract-every"), setting.DefaultMemoryExtractCadence),
		RecallDuringWork:   m.memoryRecall.RecallDuringWork,
		RecallEveryRounds:  m.memoryRecall.RecallEveryRounds,
		RecallAccountID:    m.memoryRecall.RecallAccountID,
		RecallModel:        m.memoryRecall.RecallModel,
		RecallModelType:    m.memoryRecall.RecallModelType,
		MemoryCategory:     m.memoryAgent,
	}
}

func (m *Model) collectSafety(settings *setting.Safety) {
	*settings = setting.Safety{
		ConfirmAt:           m.value(catSafety, fieldSafetyConfirmAt),
		UnknownCommandRisk:  m.value(catSafety, fieldSafetyUnknown),
		ScriptExecutionRisk: m.value(catSafety, fieldSafetyScript),
		CommandRules:        parseCommandRules(m.value(catSafety, fieldSafetyRules)),
		NotifyDangerous:     onOff(m.value(catSafety, fieldSafetyNotify) == "on"),
		// A chat owns the choice itself. This page owns its reach.
		FullAccess:   m.layerBase.Safety.FullAccess,
		FullAccessIn: m.layerBase.Safety.FullAccessIn,
	}
	if m.scope == setting.ScopeApplication {
		settings.FullAccessIn = explicitChoice(m.value(catSafety, fieldSafetyFullAccess), setting.FullAccessAllChats)
	}
	auto := autoPermissionFromForm(m.autoReviewer, m.categories[catAutoReviewPolicy].Form)
	m.autoReviewer = auto
	settings.AutoPermission = auto
	m.collectAgentGit(settings)
}

func onOff(enabled bool) string {
	if enabled {
		return "on"
	}
	return "off"
}

func (m *Model) collectAccounts(settings *setting.App) {
	m.storeAccountForm()
	settings.Accounts = cloneAccounts(m.accounts)
}

func (m *Model) storeAccountForm() { m.storeAccountEditorForm() }

// protocolSettingsFromForm folds the protocol option rows back into persisted
// settings. A form left entirely on defaults stores nil: protocol defaults,
// not a frozen copy of them. Fields the protocol does not expose never render,
// so their form lookups read empty and stay unset.
func (m *Model) protocolSettingsFromForm(category int) *provider.ProtocolSettings {
	settings := provider.ProtocolSettings{
		Store:               m.triStateAt(category, fieldProtocolStore),
		MediaReplayRecovery: m.triStateAt(category, fieldProtocolMediaReplay),
		ZeroDataRetention:   m.toggleAt(category, fieldProtocolZDR),
		ReasoningSummaries:  m.triStateAt(category, fieldProtocolSummaries),
		Truncation:          m.truncationAt(category, fieldProtocolTruncate),
		ServiceTier:         m.value(category, fieldProtocolTier),
	}
	if method := m.value(category, fieldCompactionMethod); method != "auto" {
		settings.Compaction = method
	}
	if settings == (provider.ProtocolSettings{}) {
		return nil
	}
	return &settings
}

// triStateAt reads an optional-boolean row; nil means the protocol default.
func (m *Model) triStateAt(category int, fieldID string) *bool {
	return ui.TriStateFieldValue(m.fieldAt(category, fieldID))
}

// toggleAt reads a yes/no row as a plain bool.
func (m *Model) toggleAt(category int, fieldID string) bool {
	return ui.ToggleFieldValue(m.fieldAt(category, fieldID))
}

// truncationAt reads the context-overflow row; "truncate" persists true.
func (m *Model) truncationAt(category int, fieldID string) *bool {
	if m.value(category, fieldID) == "truncate" {
		on := true
		return &on
	}
	return nil
}

// fieldAt returns a form field, tolerating a missing form.
func (m *Model) fieldAt(category int, fieldID string) *ui.FieldState {
	if category < 0 || category >= len(m.categories) || m.categories[category].Form == nil {
		return nil
	}
	return m.categories[category].Form.Field(fieldID)
}

// extraBodyFromForm parses the extra-body JSON field; blank is nil and
// invalid JSON is nil (the field validator blocks saving invalid input).
func extraBodyFromForm(value string) map[string]any {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return nil
	}
	return decoded
}

func (m *Model) collectAgents(agents *setting.Agents) {
	*agents = *m.agents
	agents.AgentProfiles = setting.CloneAgentProfiles(m.agents.AgentProfiles)
	agents.Categories = make(map[string]setting.Category)
	for _, entry := range agentRoles {
		if entry.index == catMemory || entry.index == catAutoReviewPolicy {
			continue
		}
		category := m.agentCategoryFromForm(m.categories[entry.index].Form, m.agents.Categories[entry.key])
		agents.Categories[entry.key] = category
	}
	if field := m.categories[catMain].Form.Field(fieldMultiAgent); field != nil {
		agents.Enabled = ui.BoolFieldValue(field)
	}
	if field := m.categories[catMain].Form.Field(fieldMaxSubAgents); field != nil {
		agents.MaxConcurrent = optionalIntValue(field)
	}
	if shell, ok := agentShellChoice(m.categories[catMain].Form); ok {
		agents.Shell = shell
	}
	if field := m.categories[catMain].Form.Field(fieldMaxWait); field != nil {
		agents.MaxWaitMinutes = optionalIntValue(field)
	}
	if choice, ok := workMessagesChoice(m.categories[catMain].Form); ok {
		agents.WorkMessages = choice
	}
	m.collectErrand(agents)
	m.collectCompaction(&agents.Compaction)
}

func (m *Model) agentCategoryFromForm(form *ui.FormModel, category setting.Category) setting.Category {
	value := func(id string) string {
		if field := form.Field(id); field != nil {
			return field.Value.String()
		}
		return ""
	}
	previousModel := category.Model
	category.AccountID, category.Model, category.ThinkingEffort = value(fieldConnection), value(fieldModel), value(fieldThinkingEffort)
	category.Provider = m.accounts[category.AccountID].ProviderID
	category.Description, category.Instructions = value("agent-description"), value("agent-instructions")
	// Public catalog facts are not edits to the user's settings. Keep existing
	// explicit values, but never carry old-model facts across a model change.
	if previousModel != category.Model {
		category.ModelInputPrice, category.ModelOutputPrice, category.ModelCachePrice = 0, 0, 0
		category.ModelSupportsTools = false
	}
	category.ModelContextWindow = parsePositiveInt(value(fieldCtxWindow))
	category.ModelMaxOutput = parsePositiveInt(value(fieldMaxOutput))
	if field := form.Field(fieldCtxWindow); field != nil && field.Inherited {
		category.ModelContextWindow = 0
	}
	if field := form.Field(fieldMaxOutput); field != nil && field.Inherited {
		category.ModelMaxOutput = 0
	}
	category.ModelModalities = nil
	explicitModalities := false
	for _, modality := range provider.KnownModalities() {
		if field := form.Field(fieldModalityPrefix + modality); field != nil && !field.Inherited {
			explicitModalities = true
		}
	}
	if explicitModalities {
		category.ModelModalities = []string{}
		for _, modality := range provider.KnownModalities() {
			if value(fieldModalityPrefix+modality) == "yes" {
				category.ModelModalities = append(category.ModelModalities, modality)
			}
		}
	}
	category.ModelTemperature = parseFloatPtr(value(fieldTemperature))
	category.ModelTopP = parseFloatPtr(value(fieldTopP))
	category.ContextCompactionPercent, _ = setting.ParseCompactionChoice(value(fieldContextCompaction))
	category.ContextRetentionTokens = parseIntPtr(value(fieldContextRetention))
	category.ServiceTier = value(fieldServiceTier)
	return category
}

// parsePositiveInt parses an optional integer field; blank or invalid is 0.
func parsePositiveInt(value string) int {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// parseFloatPtr parses an optional float field; blank or invalid is nil.
func parseFloatPtr(value string) *float64 {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return nil
	}
	return &parsed
}

func parseIntPtr(value string) *int {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return nil
	}
	return &parsed
}

// framePadFieldState renders one shell-frame padding input. Values are whole
// numbers of cells including zero; blank means "inherit the default" (the
// initial value shows the effective pad so the row reads as a plain number).
func framePadFieldState(id, label string, value int, description string) *ui.FieldState {
	f := ui.TextFieldState(id, label, strconv.Itoa(value), description)
	f.Validator = func(v ui.FieldValue) []string {
		trimmed := strings.TrimSpace(v.String())
		if trimmed == "" {
			return nil
		}
		if n, err := strconv.Atoi(trimmed); err != nil || n < 0 {
			return []string{"Must be a whole number of cells (0 or more)."}
		}
		return nil
	}
	return f
}

// liveFramePadField is a shell-frame padding row wired for live preview:
// every keystroke emits form.changed so the shell re-insets immediately.
func liveFramePadField(id, label, unit string, value int, description string) *ui.FieldState {
	f := framePadFieldState(id, label, value, description)
	f.Live, f.Unit = true, unit
	return f
}

// framePadField parses one shell-frame padding row. A blank or invalid field
// returns nil so the leaf stays unset and inherits the theme default.
func framePadField(value string) *int {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 0 {
		return nil
	}
	return &n
}

// framePreview reports whether a changed field is one of the live shell-frame
// padding rows and returns the complete frame for the preview message. The
// message is SAVE-FAITHFUL: it mirrors exactly what collectAppearance would
// persist, so what the user previews is what a save produces. The settings
// model resolves a blank field the same way collectAppearance does (a zero
// pointer), which applyFramePreview maps to the configured default.
func (m *Model) framePreview(fieldID string) (FramePreviewMsg, bool) {
	if m == nil || m.SelectedCategory() != catAppearance {
		return FramePreviewMsg{}, false
	}
	switch fieldID {
	case "frame-top", "frame-bottom", "frame-left", "frame-right":
		return FramePreviewMsg{
			Top:    framePadField(m.value(catAppearance, "frame-top")),
			Bottom: framePadField(m.value(catAppearance, "frame-bottom")),
			Left:   framePadField(m.value(catAppearance, "frame-left")),
			Right:  framePadField(m.value(catAppearance, "frame-right")),
		}, true
	}
	return FramePreviewMsg{}, false
}

func (m *Model) collectAppearance(cfg *setting.Theme) {
	// Colour rows are read-only preset reflections; the preset name and the
	// shell frame paddings persist.
	*cfg = setting.Theme{
		Preset:    m.value(catAppearance, "preset"),
		PadTop:    framePadField(m.value(catAppearance, "frame-top")),
		PadBottom: framePadField(m.value(catAppearance, "frame-bottom")),
		PadLeft:   framePadField(m.value(catAppearance, "frame-left")),
		PadRight:  framePadField(m.value(catAppearance, "frame-right")),
	}
}

func (m *Model) collectEditor(cfg *setting.Editor) {
	*cfg = setting.Editor{TabSize: parseOpt(m.value(catEditor, "tab-size"), 4), WordWrap: m.value(catEditor, "word-wrap") == "on", LineNumbers: m.value(catEditor, "line-numbers") == "on", SyntaxTheme: m.value(catEditor, "syntax-theme"), RenderWhitespace: m.value(catEditor, "render-whitespace"), AutoSave: setting.AutoSaveMode(m.value(catEditor, "auto-save")), AutoSaveDelay: parseOpt(m.value(catEditor, "auto-save-delay"), 1000), FormatOnSave: m.value(catEditor, "format-on-save") == "on"}
	cfg.WordWrapColumn = m.layerBase.Editor.WordWrapColumn
	if column, err := parseWrapColumn(m.value(catEditor, fieldWordWrapColumn)); err == nil {
		cfg.WordWrapColumn = column
	}
	cfg.IndentStyle = m.value(catEditor, "indent-style")
	if cfg.IndentStyle == "auto" {
		cfg.IndentStyle = ""
	}
	cfg.IndentGuides = m.value(catEditor, "indent-guides") == "on"
	cfg.Minimap = m.value(catEditor, "minimap") == "on"
	cfg.IndentSize = parseOpt(m.value(catEditor, "indent-size"), 0)
	cfg.NewFileEncoding = textencoding.FromKey(m.value(catEditor, "new-file-encoding"))
	cfg.TextDirection = explicitChoice(m.value(catEditor, "text-direction"), setting.EditorTextDirectionByLine)
	cfg.MarkdownView = explicitChoice(m.value(catEditor, "markdown-view"), setting.MarkdownViewPreview)
	cfg.MarkdownHeadings = explicitChoice(m.value(catEditor, "markdown-headings"), setting.MarkdownHeadingsAuto)
	cfg.DocumentColors = explicitChoice(m.value(catEditor, "document-colors"), setting.DocumentColorsTheme)
}

func (m *Model) collectUI(cfg *setting.UI) {
	*cfg = m.layerBase.UI
	cfg.SidebarWidth = parseOpt(m.value(catAppearance, "sidebar-width"), 34)
	m.collectFileTree(cfg)
	cfg.SettingsWindow = m.appearanceChoice("settings-window", cfg.SettingsWindow, cfg.SettingsWindow != nil && *cfg.SettingsWindow)
	cfg.ContextHelp = defaultString(m.value(catAppearance, "context-help"), "compact")
	cfg.AttachmentOpen = m.value(catUI, "attachment-open")
	cfg.ChatView = explicitChoice(m.value(catAppearance, "chat-view"), setting.ChatViewCompact)
	cfg.RightToLeft = explicitChoice(m.value(catAppearance, "right-to-left"), setting.RightToLeftAuto)
	cfg.CaretMovement = explicitChoice(m.value(catAppearance, "caret-movement"), setting.CaretMovementVisual)
	if m.Scope() == setting.ScopeApplication {
		cfg.SessionClear = setting.SessionClear{KeepPrompts: m.value(catUI, "clear-keep-prompts") == "on", KeepMemory: m.value(catUI, "clear-keep-memory") == "on", KeepBoard: m.value(catUI, "clear-keep-board") == "on"}
		cfg.ModelSwitchContext = setting.ModelSwitchMode(explicitChoice(m.value(catUI, fieldModelSwitchContext), string(setting.ModelSwitchAsk)))
		cfg.SkipLFSTrackConfirmation = m.value(catGit, fieldLFSConfirm) == "off"
		cfg.SkipAgentStopConfirmation = m.value(catUI, fieldAgentStopConfirm) == "off"
		cfg.ShowAgentRail = m.appearanceChoice(fieldAgentRail, cfg.ShowAgentRail, cfg.ShowAgentRailOrDefault())
		cfg.ShowUsageRing = m.appearanceChoice(fieldUsageRing, cfg.ShowUsageRing, cfg.ShowUsageRingOrDefault())
		cfg.SkipWorkspaceSwitchConfirmation = m.value(catUI, fieldWorkspaceSwitchConfirm) == "off"
	}
	m.collectDesktopNotifications(&cfg.DesktopNotifications)
}

// explicitChoice stores the default choice as absent, so it keeps
// inheriting the default instead of pinning it.
func explicitChoice(value, fallback string) string {
	if value == fallback {
		return ""
	}
	return value
}

func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func tabSizeField(value int) *ui.FieldState {
	field := ui.NumberFieldState("tab-size", "Tab size", value, "columns", "Tab width and default indentation. Use 1 to 32 columns.")
	field.Validator = func(value ui.FieldValue) []string {
		n, err := strconv.Atoi(strings.TrimSpace(value.String()))
		if err != nil || n < 1 || n > 32 {
			return []string{"Enter a number from 1 to 32."}
		}
		return nil
	}
	return field
}

// optionalNumberField edits a setting whose blank value means "Auto": Crude
// decides adaptively until the user chooses an explicit number.
func optionalNumberField(id, label string, value *int, unit, description string, low, high int) *ui.FieldState {
	text := ""
	if value != nil {
		text = strconv.Itoa(*value)
	}
	field := ui.TextFieldState(id, label, text, description)
	field.Numeric, field.Unit, field.Placeholder = true, unit, "Auto"
	field.Validator = func(v ui.FieldValue) []string {
		trimmed := strings.TrimSpace(v.String())
		if trimmed == "" {
			return nil
		}
		parsed, err := strconv.Atoi(trimmed)
		if err != nil || parsed < low || parsed > high {
			return []string{fmt.Sprintf("Leave blank for Auto, or enter %d–%d.", low, high)}
		}
		return nil
	}
	return field
}

// maxWaitMinutes is the configured wait bound; nil shows Auto.
func (m *Model) maxWaitMinutes() *int {
	if m.agents == nil || m.agents.MaxWaitMinutes <= 0 {
		return nil
	}
	value := m.agents.MaxWaitMinutes
	return &value
}

// maxSubAgents is the configured sub-agent limit; nil shows Auto.
func (m *Model) maxSubAgents() *int {
	if m.agents == nil || m.agents.MaxConcurrent <= 0 {
		return nil
	}
	value := m.agents.MaxConcurrent
	return &value
}

func optionalIntValue(field *ui.FieldState) int {
	if value := parseIntPtr(field.Value.String()); value != nil {
		return *value
	}
	return 0
}
