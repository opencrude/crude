package viewmodel

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/internal/providersim"
	"crude/types/conversation"
	"github.com/charmbracelet/x/ansi"
)

// The HTTP responder supplies deterministic model decisions, not tool outcomes.
// Every file write, host decision, process, revision and read goes through Crude.
type investigationJourneyCall struct {
	name string
	args map[string]any
}

func investigationJourneyProvider(t *testing.T, calls []investigationJourneyCall, proposal string) *providersim.Server {
	t.Helper()
	sim := providersim.New(t)
	var waits atomic.Int32
	sim.Respond(func(r providersim.Request) providersim.Turn {
		// On a busy computer a command can take so long that it goes on in the
		// background. A model waits for its result before it changes the files.
		if text := allText(r); strings.Count(text, "promoted to async command") > strings.Count(text, " settled.") {
			return simulatedTool(fmt.Sprintf("wait-%d", waits.Add(1)), "wait", map[string]any{"seconds": 5})
		}
		index := r.Index - 1 - int(waits.Load())
		if index < len(calls) {
			c := calls[index]
			found := false
			for _, tool := range r.Tools {
				found = found || tool.Name == c.name
			}
			if !found {
				t.Errorf("step %d: %s not in offered tools", index, c.name)
			}
			return simulatedTool(fmt.Sprintf("probe-%d", index), c.name, c.args)
		}
		if index == len(calls) {
			return simulatedAnswer("<proposed_plan>\n" + proposal + "\n</proposed_plan>")
		}
		return simulatedAnswer("Done.")
	})
	return sim
}

const (
	investigationOriginal = "package sample\nfunc value() int { return 3 }\n"
	investigationCheck    = "package sample\nimport \"testing\"\nfunc TestValue(t *testing.T){if value()!=5{t.Fatalf(\"expected five, got %d\",value())}}\n"
	investigationTestPath = "value_test.go"
	investigationPrompt   = "/plan Reproduce the incorrect value before proposing the change."
)

// investigationFixture is a Git project whose value is wrong, a scripted model
// that reproduces the failure in a Plan investigation, fixes it there, and
// proposes a plan, and a connected shell with YOLO on.
type investigationFixture struct {
	root   string
	shell  remoteJourneyShell
	app    *App
	id     string
	shells []remoteJourneyShell
}

func newInvestigationFixture(t *testing.T) investigationFixture {
	t.Helper()
	root := t.TempDir()
	const testCmd = "go test -count=1 -run TestValue ."
	const proposal = "# Correct the value\n\nKeep the regression test."
	for file, contents := range map[string]string{"go.mod": "module example.invalid/investigation\n\ngo 1.22\n", "value.go": investigationOriginal} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "baseline"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v: %s", err, out)
		}
	}
	// Keep the test hermetic even when HOME points to the isolated shell profile.
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	cache, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOCACHE", strings.TrimSpace(string(cache)))
	model := investigationJourneyProvider(t, []investigationJourneyCall{{"open_plan_investigation", map[string]any{}}, {"write_file", map[string]any{"path": investigationTestPath, "content": investigationCheck}}, {"execute_command", map[string]any{"command": testCmd}}, {"write_file", map[string]any{"path": "value.go", "content": strings.Replace(investigationOriginal, "return 3", "return 5", 1)}}, {"execute_command", map[string]any{"command": testCmd}}}, proposal)
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, model.BaseURL(providersim.Chat)), root)
	f := investigationFixture{root: root, shell: shell, app: shell.app, shells: []remoteJourneyShell{shell}}
	f.id = remoteJourneyCreate(t, shell)
	if !f.app.ws.SetYoloForAgent(f.id, true) {
		t.Fatal("YOLO setup failed")
	}
	remoteJourneyUntil(t, f.shells, func() bool { return f.app.ws.YoloForAgent(f.id) })
	return f
}

// sourceUnchanged reports how the source differs from its baseline, if at all.
func (f investigationFixture) sourceUnchanged() error {
	if body, err := os.ReadFile(filepath.Join(f.root, "value.go")); err != nil || string(body) != investigationOriginal {
		return fmt.Errorf("the source value.go changed: %q, %v", body, err)
	}
	if _, err := os.Stat(filepath.Join(f.root, investigationTestPath)); !os.IsNotExist(err) {
		return fmt.Errorf("the investigation test reached the source: %v", err)
	}
	return nil
}

func TestPlanInvestigationThroughConnectedShell(t *testing.T) {
	f := newInvestigationFixture(t)
	app, id, shells, root, path := f.app, f.id, f.shells, f.root, investigationTestPath
	_, _ = app.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	app.composer.input.SetInput(investigationPrompt)
	app.setFocusInput()
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	remoteJourneyUntilWithin(t, shells, 30*time.Second, func() bool {
		letPromptAppear(app)
		return len(app.agents.prompts) > 0
	})
	consent := app.agents.prompts[0]
	if consent.request.operation != conversation.PlanInvestigationHostOperation || consent.offerAutoReview {
		t.Fatalf("wrong prompt: %+v", consent.request)
	}
	paint := frameText(app)
	for _, want := range []string{"outside a sandbox", "Command: go test", "Allow for this plan (y)", "Do not run (n)"} {
		if !strings.Contains(paint, want) {
			t.Fatalf("at 80×24, consent did not show %q:\n%s", want, paint)
		}
	}
	if app.ws.ResolveConfirmation(id, consent.request.blockID, "always") {
		t.Fatal("ordinary approval granted experiment consent")
	}
	if _, err := os.Stat(filepath.Join(root, path)); !os.IsNotExist(err) {
		t.Fatal("test file reached source before approval")
	}
	pressKeys(t, app, tea.KeyPressMsg{Code: tea.KeyEnter}, tea.KeyPressMsg{Code: tea.KeyTab}, tea.KeyPressMsg{Code: 'y', Text: "y"})
	var rev conversation.PlanRevision
	remoteJourneyUntilWithin(t, shells, 90*time.Second, func() bool {
		letPromptAppear(app)
		var ok bool
		rev, ok = app.latestPlanRevision(id)
		projection := app.activeSessionDeck()
		return (ok && projection != nil && projection.decisionAgentID == id) || len(app.agents.prompts) > 0
	})
	if len(app.agents.prompts) > 0 {
		t.Fatalf("unexpected second permission: %+v", app.agents.prompts[0].request)
	}
	if len(rev.Evidence) != 2 || rev.Evidence[0].Status != conversation.PlanEvidenceFailed || rev.Evidence[1].Status != conversation.PlanEvidencePassed {
		t.Fatalf("test did not fail then pass: %+v", rev.Evidence)
	}
	paint = frameText(app)
	for _, want := range []string{"Implement (y)", "New session (c)", "Review (r)", "Keep planning (n)"} {
		if !strings.Contains(paint, want) {
			t.Fatalf("at 80×24, the decision did not show %q:\n%s", want, paint)
		}
	}
	for i, e := range rev.Evidence {
		body, err := app.ws.ReadPlanEvidence(t.Context(), id, rev.Number, e.Digest)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256([]byte(body))) != e.Digest || !strings.Contains(body, "TestValue") || !strings.Contains(body, path) {
			t.Fatalf("revision %d receipt %d: verify=%v body=%q", rev.Number, i, err, body)
		}
		if i == 0 && !strings.Contains(body, "expected five, got 3") {
			t.Fatalf("baseline failed for a different reason: %s", body)
		}
		if i == 1 {
			runAppCommand(t, app, app.readPlanEvidence(id, rev.Number, e.Digest))
			screen := app.sessionTextOverlay()
			if !screen.ReadOnly() || screen.Value() != body {
				t.Fatal("reviewer did not see the verified receipt as read-only text")
			}
		}
	}
	if _, err := app.ws.ReadPlanEvidence(t.Context(), id, rev.Number+1, rev.Evidence[0].Digest); err == nil {
		t.Fatal("evidence accepted a different revision")
	}
	app.setMode(ModeChat)
	out, err := app.ws.SettlePlanReview(id, conversation.PlanReviewSettle{Action: conversation.PlanReviewImplement, Revision: rev.Number})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range rev.Evidence {
		if !strings.Contains(out.Text, e.Digest) {
			t.Fatal("implementation input lost approved evidence")
		}
	}
	remoteJourneyUntilWithin(t, shells, 30*time.Second, func() bool { return !app.ws.PlanModeForAgent(id) && !app.ws.AgentTurnActive(id) })
	if err := f.sourceUnchanged(); err != nil {
		t.Fatalf("approval copied the prototype: %v", err)
	}
}

// TestPlanInvestigationNativeCapture runs the investigation journey in a real
// terminal for scripts/tuishot.sh. The user types the Plan request, answers
// the host-run question, opens the evidence from the Command Palette and
// implements the plan. CRUDE_CAPTURE_EVIDENCE receives one line as each step
// becomes visible; F9 checks the outcome and writes CRUDE_VISUAL_PROOF.
func TestPlanInvestigationNativeCapture(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_PLAN_INVESTIGATION") != "1" {
		t.Skip("native terminal capture")
	}
	f := newInvestigationFixture(t)
	f.app.setFocusInput()
	m := &investigationCapture{App: f.app, t: t, f: f, seen: map[string]bool{}}
	program := tea.NewProgram(m, tea.WithWidthMethod(ansi.GraphemeWidth))
	m.App.SetProgram(program)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for {
			select {
			case msg := <-f.shell.fifo:
				program.Send(msg)
			case <-ctx.Done():
				return
			}
		}
	}()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

type investigationCapture struct {
	captureShell
	t       *testing.T
	f       investigationFixture
	seen    map[string]bool
	consent bool
}

func (m *investigationCapture) Init() tea.Cmd { return tickCmd() }

func (m *investigationCapture) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Code == tea.KeyF9 {
		m.finish()
		return m, tea.Quit
	}
	_, cmd := m.App.Update(msg)
	m.observe()
	return m, cmd
}

// observe publishes each step once, after the shell shows it.
func (m *investigationCapture) observe() {
	id := m.f.id
	if len(m.App.agents.prompts) > 0 && m.App.agents.prompts[0].request.operation == conversation.PlanInvestigationHostOperation {
		m.consent = true
		m.publish("consent")
	}
	rev, ok := m.App.latestPlanRevision(id)
	if ok && len(rev.Evidence) == 2 && rev.Open() {
		m.publish("proposed")
	}
	if screen := m.App.sessionTextOverlay(); screen != nil && screen.IsOpen() && screen.ReadOnly() && strings.Contains(screen.Value(), "expected five, got 3") {
		m.publish("evidence")
	}
	if ok && rev.Outcome == conversation.PlanOutcomeImplemented && !m.App.ws.PlanModeForAgent(id) && !m.App.ws.AgentTurnActive(id) {
		m.publish("implemented")
	}
}

func (m *investigationCapture) publish(step string) {
	if m.seen[step] {
		return
	}
	m.seen[step] = true
	if path := os.Getenv("CRUDE_CAPTURE_EVIDENCE"); path != "" {
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err == nil {
			_, err = fmt.Fprintln(file, step)
			err = errors.Join(err, file.Close())
		}
		if err != nil {
			m.t.Error(err)
		}
	}
}

func (m *investigationCapture) finish() {
	rev, _ := m.App.latestPlanRevision(m.f.id)
	var statuses []conversation.PlanEvidenceStatus
	for _, e := range rev.Evidence {
		statuses = append(statuses, e.Status)
	}
	switch {
	case !m.consent:
		m.t.Error("the host-run question was not shown")
	case len(statuses) != 2 || statuses[0] != conversation.PlanEvidenceFailed || statuses[1] != conversation.PlanEvidencePassed:
		m.t.Errorf("evidence = %v, want failed then passed", statuses)
	case !m.seen["evidence"]:
		m.t.Error("the failing evidence was not opened")
	case rev.Outcome != conversation.PlanOutcomeImplemented || m.App.ws.PlanModeForAgent(m.f.id):
		m.t.Errorf("revision %d outcome %q; Plan mode %t", rev.Number, rev.Outcome, m.App.ws.PlanModeForAgent(m.f.id))
	}
	if err := m.f.sourceUnchanged(); err != nil {
		m.t.Error(err)
	}
	if path := os.Getenv("CRUDE_VISUAL_PROOF"); path != "" {
		if err := os.WriteFile(path, fmt.Appendf(nil, "evidence=%v outcome=%s passed=%t\n", statuses, rev.Outcome, !m.t.Failed()), 0600); err != nil {
			m.t.Error(err)
		}
	}
}
