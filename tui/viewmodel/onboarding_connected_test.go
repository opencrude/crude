package viewmodel

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core"
	"crude/core/coreprotocol"
	"crude/internal/providersim"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"

	"github.com/charmbracelet/x/ansi"
)

// This owner implements the existing application seam. The test drives account
// and preference commits through the real framed core and native Settings forms.
type onboardingJourneyOwner struct {
	mu       sync.Mutex
	settings setting.App
	manager  *provider.AccountManager
	failSave bool
}

func (o *onboardingJourneyOwner) StartupSnapshot(context.Context) (coreprotocol.StartupSnapshot, error) {
	return coreprotocol.StartupSnapshot{}, nil
}

func (o *onboardingJourneyOwner) SaveStartup(context.Context, []setting.Edit) (setting.Onboarding, error) {
	return setting.Onboarding{}, errors.New("unexpected detached save")
}

func (o *onboardingJourneyOwner) ReadStartupSettings(context.Context) (setting.App, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return setting.CloneApp(o.settings), nil
}

func (o *onboardingJourneyOwner) account(change setting.AccountChange) (setting.App, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if change.After == nil {
		delete(o.settings.Accounts, change.ID)
	} else {
		o.settings.Accounts[change.ID] = provider.CloneAccount(*change.After)
	}
	o.manager.Replace(o.settings.Accounts)
	return setting.CloneApp(o.settings), nil
}

func (o *onboardingJourneyOwner) preferences(edits []setting.Edit) (setting.App, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.failSave {
		o.failSave = false
		return setting.App{}, errors.New("model choice could not be written")
	}
	if err := setting.ApplyEdits(&o.settings, edits); err != nil {
		return setting.App{}, err
	}
	return setting.CloneApp(o.settings), nil
}

func TestOnboardingConnectedAccountModelSaveAndExplicitSession(t *testing.T) {
	t.Run("with key", func(t *testing.T) { runCustomOnboarding(t, "local-test-not-a-real-credential") })
	t.Run("without key", func(t *testing.T) { runCustomOnboarding(t, "") })
}

func runCustomOnboarding(t *testing.T, apiKey string) {
	server := providersim.New(t, providersim.WithModels(providersim.Chat, "startup-model"))
	requests := func(method string) int {
		count := 0
		for _, request := range server.Requests() {
			if request.Method == method {
				count++
			}
		}
		return count
	}
	owner := &onboardingJourneyOwner{settings: setting.App{
		Accounts:     map[string]provider.Account{},
		Onboarding:   setting.Onboarding{IntroductionCompleted: true},
		LocalHistory: setting.LocalHistory{Enabled: "off"},
		Memory:       setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"},
	}}
	owner.manager = provider.NewAccountManager(owner.settings.Accounts, nil)
	runtime, err := core.New(func(root string) (*workspace.Workspace, error) {
		settings, _ := owner.ReadStartupSettings(t.Context())
		ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, noopLogger{})
		ws.SetAppDefaults(settings)
		ws.OnAppAccountCommit = owner.account
		ws.OnAppPreferencesCommit = owner.preferences
		ws.SetBackendConfig(&session.Config{Agents: session.DefaultAgentsConfig(), AccountManager: owner.manager}, t.TempDir())
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.SetStartupOwner(owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(); err != nil {
			t.Error(err)
		}
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := shell.app
	loadOnboarding(t, app)
	app.maybeShowAISetupReminder()
	if !strings.Contains(paintOnboarding(t, app), "No AI account is configured.") {
		t.Fatal("connected no-account state did not paint the reminder")
	}
	runAppCommand(t, app, app.activateAISetupReminder(1))
	window := app.activeSettingsPage()
	body := window
	if body == nil || !strings.Contains(ansi.Strip(app.View().RenderContent()), "Add account") {
		t.Fatal("OK did not render Add Account directly")
	}
	model := body.Model()
	category := model.SelectedCategory()
	body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.connect", Payload: "connect/custom"})
	model.SetValueForTest(category, "account-label", "Local setup test")
	model.SetValueForTest(category, "account-endpoint", server.BaseURL(providersim.Chat))
	if apiKey != "" {
		model.SetValueForTest(category, "api-key", apiKey)
	}
	check := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.check"})
	runAppCommand(t, app, check.Cmd)
	checked, _ := owner.ReadStartupSettings(t.Context())
	if len(checked.Accounts) != 0 || requests(http.MethodGet) == 0 || requests(http.MethodPost) != 0 {
		t.Fatal("Check must read the draft's model list without saving or starting a turn")
	}
	submit := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.commit"})
	if submit.Cmd == nil {
		t.Fatal("valid native Add Account form did not emit its commit")
	}
	_, command := app.Update(submit.Cmd())
	runAppCommand(t, app, command)
	body = app.activeSettingsPage()
	window, model = body, body.Model()
	if !strings.Contains(body.PaneTitle(), "Main Agent") || requests(http.MethodGet) == 0 {
		t.Fatal("account commit did not open Main Agent and fetch the account's models")
	}
	committed, _ := owner.ReadStartupSettings(t.Context())
	if len(committed.Accounts) != 1 || committed.Agents.Categories["default"].Model != "" || app.ws.AgentMgr().Count() != 0 {
		t.Fatal("account save applied a model or created a session")
	}
	for _, account := range committed.Accounts {
		if account.ProviderID != "custom" || account.APIKey != apiKey || (account.Connection.AuthType == provider.AuthNone) != (apiKey == "") {
			t.Fatal("the saved Custom account does not match the selected authentication")
		}
	}
	// The native form owns the model draft, including the populated dropdown.
	frame := settingsHostForTest(app, window)
	frame.MarkLayout()
	frame.Layout()
	form := frame.Component(body.ControlID(settingsui.AgentSettingsFormID)).(*ui.Form)
	if field := form.Field("model"); field == nil || len(field.FieldState().Options) == 0 {
		t.Fatal("account model list did not reach the rendered model control")
	}
	form.SetValueForTest("model", ui.StringValue("startup-model"))
	if model.AppSettings().Agents.Categories["default"].Model != "startup-model" {
		t.Fatal("agent Save did not apply the selected model")
	}
	owner.mu.Lock()
	owner.failSave = true
	owner.mu.Unlock()
	for attempt := range 2 {
		runAppCommand(t, app, app.startSettingsSave(model))
		if attempt == 0 && (app.activeSettingsPage() != window || model.SaveError() == "" || model.AppSettings().Agents.Categories["default"].Model != "startup-model") {
			t.Fatal("failed model Save lost its draft, error, or retry surface")
		}
	}
	committed, _ = owner.ReadStartupSettings(t.Context())
	if committed.Agents.Categories["default"].Model != "startup-model" || app.ws.AgentMgr().Count() != 0 || requests(http.MethodPost) != 0 {
		t.Fatal("model Save did not commit cleanly or setup started AI work")
	}
	current := app.activeSettingsPage()
	if current == nil || len(current.Model().Edits()) != 0 {
		t.Fatal("Save closed Settings or left the saved model dirty")
	}
	// The saved Main Agent moves setup on to Errand's model, with the reason
	// beside the field, and saves nothing for Errand by itself.
	if current.Model().Page() != settingsui.PageErrand || !strings.Contains(current.PaneTitle(), "Errand") {
		t.Fatalf("Main Agent save did not continue to Errand: %q", current.PaneTitle())
	}
	frame = settingsHostForTest(app, current)
	form = frame.Component(current.ControlID(settingsui.AgentSettingsFormID)).(*ui.Form)
	if field := form.Field("model"); field == nil || !strings.Contains(field.FieldState().Description, "fast, low-cost model") {
		t.Fatal("Errand model field does not explain the recommended model")
	}
	if committed, _ = owner.ReadStartupSettings(t.Context()); committed.Agents.Categories[setting.ErrandRoleID].Model != "" {
		t.Fatal("opening Errand saved a model")
	}
	// Edit the mounted Model tab, not the Background work form of the page.
	form.SetValueForTest("model", ui.StringValue("startup-model"))
	if current.Model().AppSettings().Agents.Categories[setting.ErrandRoleID].Model != "startup-model" {
		t.Fatal("the Errand model picker did not update its own role")
	}
	runAppCommand(t, app, app.settings.drainSurfaceCommands())
	if committed, _ = owner.ReadStartupSettings(t.Context()); committed.Agents.Categories[setting.ErrandRoleID].Model != "startup-model" {
		t.Fatal("Errand model was not saved")
	}
	if after := app.activeSettingsPage(); after == nil || len(after.Model().Edits()) != 0 {
		t.Fatal("Errand save left setup dirty")
	}
	remoteJourneyCreate(t, shell)
	if requests(http.MethodPost) != 0 {
		t.Fatal("explicit session creation sent a provider prompt")
	}
}
