package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/screens/problems"
	"crude/tui/screens/termdock"

	"crude/types/insight"
	"crude/types/statuscenter"
	"crude/types/usertext"
)

type coverageFixture struct {
	shellport.LSPService
	insights insight.ProjectInsights
	plan     insight.AssemblyPlan
	servers  []statuscenter.LSPServerHealth
}

func (f *coverageFixture) ProjectInsights() insight.ProjectInsights              { return f.insights }
func (f *coverageFixture) Assembly() insight.AssemblyPlan                        { return f.plan }
func (f *coverageFixture) ServerHealthSnapshots() []statuscenter.LSPServerHealth { return f.servers }

// problemByRef finds the pane row of one diagnostic in one exact batch.
func problemByRef(model problems.Model, factsID string, index int) (problems.Problem, bool) {
	for _, problem := range model.Problems {
		if ref, ok := problem.Ref.(problemRef); ok && ref.factsID == factsID && ref.index == index {
			return problem, true
		}
	}
	return problems.Problem{}, false
}

// The Problems status names the next action without narrating healthy servers.
func TestProblemsStatusShowsOnlyWorkOrAction(t *testing.T) {
	app, ed, _, facts := qualifiedDiagnosticApp(t)
	f := &coverageFixture{LSPService: app.ws.LSPMgr()}
	app.ws = &diagnosticFixtureWorkspace{Workspace: app.ws, service: f, root: app.ws.RootPath()}
	app.lsp.facts = map[string]insight.Diagnostics{ed.FilePath(): facts}
	for _, tc := range []struct {
		name       string
		status     insight.LanguageServiceStatus
		servers    []statuscenter.LSPServerHealth
		wantAction string
		wantLabel  string
		wantText   string
		attention  bool
		wantDetail string
	}{
		// A short label leads the footer; the sentence waits in its menu.
		{"restricted", insight.LanguageServiceStatus{State: insight.LanguageRestricted, Label: "Restricted mode", Message: "Language servers do not run in restricted mode.", Action: insight.LanguageActionTrustFolder, ActionLabel: "Trust folder"}, nil, "language:trust", "Trust folder", "Restricted mode", true, "Language servers do not run in restricted mode."},
		{"off", insight.LanguageServiceStatus{State: insight.LanguageOff, Message: "Language servers are off.", Action: insight.LanguageActionOpenSettings, ActionLabel: "Open settings"}, nil, "language:settings", "Open settings", "Language servers are off.", true, ""},
		{"paused", insight.LanguageServiceStatus{State: insight.LanguageOff, Message: "Language servers are stopped.", Action: insight.LanguageActionStartServers, ActionLabel: "Start language servers"}, nil, "lsp:start-all", "Start language servers", "Language servers are stopped.", true, ""},
		// Otherwise the footer says how many servers run, not what each does.
		{"two ready, one starting", insight.LanguageServiceStatus{State: insight.LanguageReady}, []statuscenter.LSPServerHealth{{Name: "gopls", Connected: true}, {Name: "pyright", Connected: true}, {Name: "rust", Starting: true}}, "language:settings", "Language settings", "2 language servers running", false, ""},
		{"one failed", insight.LanguageServiceStatus{State: insight.LanguageReady}, []statuscenter.LSPServerHealth{{Name: "gopls", Connected: true}, {Name: "rust", Error: "exit 1"}}, "language:settings", "Language settings", "1 language server running", false, ""},
		{"none", insight.LanguageServiceStatus{State: insight.LanguageReady}, nil, "language:settings", "Language settings", "No language servers running", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.insights = insight.ProjectInsights{Language: tc.status, DiagnosticsObserved: 1}
			f.servers = tc.servers
			model := app.problemsModel()
			status := model.Status
			if status.Action != tc.wantAction || status.ActionLabel != tc.wantLabel || status.Text != tc.wantText || status.Attention != tc.attention || status.Detail != tc.wantDetail {
				t.Fatalf("status = %+v, want %q %q %q attention=%v", status, tc.wantAction, tc.wantLabel, tc.wantText, tc.attention)
			}
			if len(model.Problems) != 1 || model.Problems[0].Severity != problems.Error || model.Problems[0].Note != "" {
				t.Fatalf("problems = %+v", model.Problems)
			}
			if strings.Contains(status.Text, "gopls") || strings.Contains(status.Text, "Scope") {
				t.Fatalf("status lists installation detail: %q", status.Text)
			}
		})
	}
}

// Work in progress has no footer label of its own. "Checking" came and went
// with every server request and every file of a pass, and told the user
// nothing (Ivy, Atlas v14 to v19). Problems, the Files badges and the
// Problems button change when a result changes; a result that a server will
// replace does not count. The footer keeps saying how many servers run.
func TestProblemsWorkInProgressKeepsTheServerCount(t *testing.T) {
	app, ed, _, facts := qualifiedDiagnosticApp(t)
	f := &coverageFixture{LSPService: app.ws.LSPMgr()}
	app.ws = &diagnosticFixtureWorkspace{Workspace: app.ws, service: f, root: app.ws.RootPath()}
	app.lsp.facts = map[string]insight.Diagnostics{ed.FilePath(): facts}
	f.servers = []statuscenter.LSPServerHealth{{Name: "gopls", Connected: true, Busy: true}, {Name: "rust-analyzer", Connected: true}}
	ready := insight.LanguageServiceStatus{State: insight.LanguageReady}
	for name, insights := range map[string]insight.ProjectInsights{
		"request in flight":  {Language: ready, DiagnosticsObserved: 1, ServerBusy: true, ServerSyncing: true},
		"result rechecking":  {Language: ready, DiagnosticsObserved: 1, DiagnosticsRechecking: 1},
		"project check runs": {Language: ready, DiagnosticsObserved: 1, ProjectCheckActive: true},
		"server reports work": {Language: ready, DiagnosticsObserved: 1, ServersWorking: true,
			Analysis: []insight.ServerAnalysis{{Server: "gopls", Checked: 2, Total: 8, Active: true}}},
		"server starts": {Language: insight.LanguageServiceStatus{State: insight.LanguageStarting, Label: "Starting", Message: "Starting gopls."}},
	} {
		f.insights = insights
		if got := app.problemsModel().Status.Text; got != "2 language servers running" {
			t.Fatalf("%s shows %q in the footer", name, got)
		}
	}
}

// A state that needs the user shows in the bottom-left footer, never in the
// first row of the Problems pane.
func TestProblemsActionStatusAppearsInTheLeftFooter(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 32
	f := &coverageFixture{LSPService: app.ws.LSPMgr(), insights: insight.ProjectInsights{
		Language: insight.LanguageServiceStatus{State: insight.LanguageRestricted, Label: "Restricted mode",
			Message: "Language servers do not run in restricted mode.", Action: insight.LanguageActionTrustFolder, ActionLabel: "Trust folder"},
	}}
	app.ws = &diagnosticFixtureWorkspace{Workspace: app.ws, service: f, root: app.ws.RootPath()}
	app.toggleWorkspacePanel(termdock.PanelProblems)
	app.paintShellFrame()
	anchor, ok := app.footerSegmentRect(problemsChecksAction)
	if !ok || anchor.X >= app.width/2 || !strings.Contains(rowText(app, app.height-1), "Restricted mode") {
		t.Fatalf("the status did not appear in the bottom-left footer: %q", rowText(app, app.height-1))
	}
	rect, shown := app.mountedRowRect(app.problems.screen)
	if !shown {
		t.Fatal("Problems is not mounted")
	}
	for y := rect.Y; y < rect.Y+rect.H; y++ {
		if strings.Contains(rowText(app, y), "Restricted mode") {
			t.Fatalf("the status was repeated in the pane: %q", rowText(app, y))
		}
	}
}

// Every diagnostic reaches the pane with its 1-based position, source and
// workspace-relative folder.
func TestProblemsModelCarriesEveryDiagnostic(t *testing.T) {
	app, ed, _, facts := qualifiedDiagnosticApp(t)
	path := ed.FilePath()
	facts.Diagnostics = []insight.LSPDiagnostic{
		{Line: 8, Col: 2, Severity: insight.DiagWarning, Message: "late warning", Source: "vet"},
		{Line: 4, Col: 9, Severity: insight.DiagError, Message: "second error", Source: "compiler"},
	}
	app.lsp.facts = map[string]insight.Diagnostics{path: facts}
	model := app.problemsModel()
	if len(model.Problems) != 2 {
		t.Fatalf("problems = %d, want 2", len(model.Problems))
	}
	second, ok := problemByRef(model, facts.ID, 1)
	if !ok || second.Line != 5 || second.Col != 10 || second.Source != "compiler" || second.Severity != problems.Error || second.Path != path {
		t.Fatalf("second problem = %+v", second)
	}
}

type restartRecorder struct {
	*coverageFixture
	restarted []string
}

func (r *restartRecorder) RestartServer(id string) bool {
	r.restarted = append(r.restarted, id)
	return true
}

func (r *restartRecorder) ControlServers(_ context.Context, request insight.LSPServerControl) error {
	for _, target := range request.Targets {
		r.restarted = append(r.restarted, target.ID)
	}
	return nil
}

type refusedRestartFixture struct{ *coverageFixture }

func (*refusedRestartFixture) RestartServer(string) bool { return true }
func (*refusedRestartFixture) ControlServers(context.Context, insight.LSPServerControl) error {
	return usertext.InputError("Crude could not confirm that the previous server stopped.")
}

func TestProblemsRestartReportsCoreRefusal(t *testing.T) {
	app, ed, _, facts := qualifiedDiagnosticApp(t)
	fixture := &refusedRestartFixture{coverageFixture: &coverageFixture{LSPService: app.ws.LSPMgr()}}
	app.ws = &diagnosticFixtureWorkspace{Workspace: app.ws, service: fixture, root: app.ws.RootPath()}
	app.lsp.facts = map[string]insight.Diagnostics{ed.FilePath(): facts}
	fixture.insights = insight.ProjectInsights{Language: insight.LanguageServiceStatus{
		State: insight.LanguageFailed, Label: "Language server failed", Action: insight.LanguageActionRestartServer, ActionLabel: "Restart gopls",
	}}
	fixture.servers = []statuscenter.LSPServerHealth{{ID: "go", Name: "gopls", Error: "shutdown timed out"}}
	_, cmd := app.Update(problems.ActionMsg{Action: app.problemsModel().Status.Action})
	var waiting []string
	for _, segment := range app.footerHelpSegments() {
		waiting = append(waiting, segment.Text)
	}
	if !strings.Contains(strings.Join(waiting, " "), "Requesting language server restarts") {
		t.Fatalf("the request gave no immediate feedback: %q", waiting)
	}
	runAppCommand(t, app, cmd)
	notices := notificationSummaries(app)
	if len(notices) == 0 || !strings.Contains(strings.Join(notices, " "), "could not confirm") {
		t.Fatalf("the refused restart gave no useful feedback: %q", notices)
	}
	var footer []string
	for _, segment := range app.footerHelpSegments() {
		footer = append(footer, segment.Text)
	}
	if !strings.Contains(strings.Join(footer, " "), "Restart blocked. See Workspace.") {
		t.Fatalf("the refusal is not visible at the action: %q", footer)
	}
}

func TestRestartRefusalNeverConfusesAnUnknownOutcome(t *testing.T) {
	refused := usertext.InputError("The server cannot restart.")
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"local refusal", refused, true},
		{"connected refusal", &coreprotocol.Fault{Code: coreprotocol.FaultLanguageServerControlRefused}, true},
		{"wrapped refusal", fmt.Errorf("control: %w", refused), true},
		{"timeout", context.DeadlineExceeded, false},
		{"mixed", errors.Join(refused, context.DeadlineExceeded), false},
		{"wrapped mixed", fmt.Errorf("control: %w", errors.Join(refused, context.DeadlineExceeded)), false},
		{"uncertain", &coreclient.UncertainError{Cause: refused}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := restartRefused(tc.err); got != tc.want {
				t.Fatalf("refused = %v, want %v", got, tc.want)
			}
		})
	}
}

type mixedRestartFixture struct {
	*coverageFixture
	requested []string
}

func (f *mixedRestartFixture) ControlServers(_ context.Context, request insight.LSPServerControl) error {
	id := request.Targets[0].ID
	f.requested = append(f.requested, id)
	if id == "blocked" {
		return usertext.InputError("Crude could not confirm that the previous server stopped.")
	}
	return nil
}

func TestProblemsRestartContinuesPastOneRefusal(t *testing.T) {
	app, ed, _, facts := qualifiedDiagnosticApp(t)
	fixture := &mixedRestartFixture{coverageFixture: &coverageFixture{LSPService: app.ws.LSPMgr()}}
	app.ws = &diagnosticFixtureWorkspace{Workspace: app.ws, service: fixture, root: app.ws.RootPath()}
	app.lsp.facts = map[string]insight.Diagnostics{ed.FilePath(): facts}
	fixture.servers = []statuscenter.LSPServerHealth{
		{ID: "blocked", Name: "blocked", Error: "shutdown timed out"},
		{ID: "retry", Name: "retry", Error: "exited"},
		{ID: "healthy", Name: "healthy", Connected: true},
	}
	_, command := app.Update(problems.ActionMsg{Action: "lsp:restart-failed"})
	runAppCommand(t, app, command)
	if strings.Join(fixture.requested, ",") != "blocked,retry" {
		t.Fatalf("restart requests = %v", fixture.requested)
	}
	if got := strings.Join(notificationSummaries(app), " "); !strings.Contains(got, "not confirm every") {
		t.Fatalf("the partial outcome was not reported: %q", got)
	}
}

func TestProblemsRestartDropsResultAfterWorkspaceChange(t *testing.T) {
	app, _, _, _ := qualifiedDiagnosticApp(t)
	fixture := &refusedRestartFixture{coverageFixture: &coverageFixture{LSPService: app.ws.LSPMgr()}}
	app.ws = &diagnosticFixtureWorkspace{Workspace: app.ws, service: fixture, root: app.ws.RootPath()}
	fixture.servers = []statuscenter.LSPServerHealth{{ID: "go", Name: "gopls", Error: "shutdown timed out"}}
	_, command := app.Update(problems.ActionMsg{Action: "lsp:restart-failed"})
	if command == nil {
		t.Fatal("restart did not start its command")
	}
	result := command()
	app.workspaces.switchGen.Add(1)
	app.Update(result)
	if notices := notificationSummaries(app); len(notices) != 0 {
		t.Fatalf("an old workspace reported its failure in the new one: %q", notices)
	}
}

// The Problems button for a failed server restarts that server, never opens
// Settings and never restarts the servers that still work. Several failures
// share one button.
func TestProblemsRestartButtonRestartsOnlyFailedServers(t *testing.T) {
	app, ed, _, facts := qualifiedDiagnosticApp(t)
	fixture := &restartRecorder{coverageFixture: &coverageFixture{LSPService: app.ws.LSPMgr()}}
	app.ws = &diagnosticFixtureWorkspace{Workspace: app.ws, service: fixture, root: app.ws.RootPath()}
	app.lsp.facts = map[string]insight.Diagnostics{ed.FilePath(): facts}
	failed := insight.LanguageServiceStatus{State: insight.LanguageFailed, Label: "Language server failed",
		Message: "gopls failed. The server reported an error. Check its installation and restart it.",
		Action:  insight.LanguageActionRestartServer, ActionLabel: "Restart gopls"}
	fixture.insights = insight.ProjectInsights{Language: failed, DiagnosticsObserved: 1}
	fixture.servers = []statuscenter.LSPServerHealth{
		{ID: "go", Name: "gopls", Error: "exit 2"},
		{ID: "py", Name: "pyright", Connected: true},
		{ID: "automatic", Name: "automatic", Error: "restarting", Restarting: true},
	}
	status := app.problemsModel().Status
	if status.Action != "lsp:restart-failed" || status.ActionLabel != "Restart gopls" {
		t.Fatalf("one failure: %+v", status)
	}
	_, command := app.Update(problems.ActionMsg{Action: status.Action})
	runAppCommand(t, app, command)
	if len(fixture.restarted) != 1 || fixture.restarted[0] != "go" || app.activeSettingsPage() != nil {
		t.Fatalf("restart = %v, settings open = %v", fixture.restarted, app.activeSettingsPage() != nil)
	}
	fixture.restarted = nil
	fixture.servers = append(fixture.servers, statuscenter.LSPServerHealth{ID: "ts", Name: "tsserver", Error: "exit 1"})
	if status := app.problemsModel().Status; status.ActionLabel != "Restart failed servers" {
		t.Fatalf("two failures: %+v", status)
	}
	_, command = app.Update(problems.ActionMsg{Action: "lsp:restart-failed"})
	runAppCommand(t, app, command)
	if strings.Join(fixture.restarted, ",") != "go,ts" {
		t.Fatalf("restart = %v", fixture.restarted)
	}
}
