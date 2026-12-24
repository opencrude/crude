package viewmodel

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/internal/providersim"
	"crude/workspace"
)

// The capture driver sends /compact and the queued prompt through the composer.
// F5 finishes the first step, F6 releases extraction, F8 toggles the audit,
// F7 closes the live shell, and F9 verifies
// the cold-resumed session and exits. Each stage signals its painted evidence.
func TestCompactionVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_COMPACTION") != "1" {
		t.Skip("dedicated terminal capture")
	}
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CRUDE_HOME", home)
	step, gate := providersim.NewGate(), providersim.NewGate()
	var normal, extraction atomic.Int32
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		text := "Initial work completed. Full source remains archived."
		if string(request.ToolChoice) == `"none"` {
			extraction.Add(1)
			return simulatedAnswer("<<<intent>>>\nKeep the request.\n<<<work>>>\nSource retained.\n<<<state>>>\nCheckpoint ready.\n<<<continuation>>>\nContinue with the next human input.").WithGate(gate)
		} else if normal.Add(1) == 1 {
			return simulatedAnswer(text).WithGate(step)
		}
		return simulatedAnswer("Queued prompt executed exactly once after compaction.")
	})
	endpoint := server.BaseURL(providersim.Chat)
	runtime := remoteJourneyRuntime(t, endpoint, func(w *workspace.Workspace) { restrictFixture(t, w) })
	shell := newRemoteJourneyShell(t, runtime, root)
	t.Cleanup(gate.Release)
	t.Cleanup(step.Release)
	id := remoteJourneyCreate(t, shell)
	shell.app.Tree.Visible = false
	runAppCommand(t, shell.app, shell.app.submitPreparedInput(id, provider.UserInput{
		Text:        "Retain the complete source. " + strings.Repeat("accepted source evidence ", 3_000),
		DisplayText: "Review the saved source evidence without deleting prior work.",
	}, shell.app.composer.input.DraftRevision()))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return normal.Load() == 1 && shell.app.ws.AgentTurnActive(id) })
	shell.app.setFocusInput()
	evidence := os.Getenv("CRUDE_CAPTURE_EVIDENCE")
	live := &compactionVisualModel{captureShell: captureShell{shell.app}, id: id, finishStep: step.Release, release: gate.Release, evidence: evidence}
	runCompactionVisualProgram(t, live)
	if live.phase != "settled" || normal.Load() != 2 || extraction.Load() != 1 || live.App.composer.input.Value() != "Private draft remains" || live.App.ws.AgentMgr().Node(id).State.ActiveCompaction.Phase != "" {
		t.Fatalf("live journey not settled: phase=%q normal=%d extraction=%d draft=%q", live.phase, normal.Load(), extraction.Load(), live.App.composer.input.Value())
	}

	resumed := coldResumeCompactionJourney(t, runtime, []remoteJourneyShell{shell}, root, endpoint)
	resumed.app.Tree.Visible = false
	revived := &compactionVisualModel{captureShell: captureShell{resumed.app}, id: resumed.app.AgentView.ActiveID(), revived: true, evidence: evidence}
	runCompactionVisualProgram(t, revived)
	revived.App.StopAsyncIO()
	if err := revived.App.CloseWorkspaceAttachment(); err != nil {
		t.Fatal(err)
	}
	if revived.phase != "revived" || live.settledTitle != revived.settledTitle || normal.Load() != 2 || extraction.Load() != 1 {
		t.Fatalf("cold resume changed the checkpoint or replayed work: live=%q revived=%q normal=%d extraction=%d", live.settledTitle, revived.settledTitle, normal.Load(), extraction.Load())
	}
	if path := os.Getenv("CRUDE_VISUAL_PROOF"); path != "" {
		proof := fmt.Sprintf("PASS compaction native\nlive grid: %dx%d\nactive: %s\nsettled: %s\nrevived grid: %dx%d\nrevived: %s\n", live.App.width, live.App.height, live.activeTitle, live.settledTitle, revived.App.width, revived.App.height, revived.settledTitle)
		if err := os.WriteFile(path, []byte(proof), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func runCompactionVisualProgram(t *testing.T, model *compactionVisualModel) {
	t.Helper()
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	model.App.SetProgram(program)
	defer model.App.SetProgram(nil)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if model.evidenceErr != nil {
		t.Fatal(model.evidenceErr)
	}
}

type compactionVisualModel struct {
	captureShell
	id, phase, evidence       string
	activeTitle, settledTitle string
	finishStep, release       func()
	revived, sawSize          bool
	evidenceErr               error
}

type compactionVisualEvidenceError struct{ err error }

func (m *compactionVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case compactionVisualEvidenceError:
		m.evidenceErr = msg.err
		return m, tea.Quit
	case tea.WindowSizeMsg:
		m.sawSize = true
	case tea.KeyPressMsg:
		switch msg.Code {
		case tea.KeyF5:
			if m.finishStep != nil {
				m.finishStep()
			}
			return m, nil
		case tea.KeyF6:
			if m.release != nil {
				m.release()
			}
			return m, nil
		case tea.KeyF7:
			if !m.revived {
				return m, tea.Quit
			}
		case tea.KeyF8:
			for y := m.App.chat.rect.Y; y < m.App.chat.rect.Y+m.App.chat.rect.H; y++ {
				if strings.Contains(shellBufferRow(m.App, y), "Compacted context (Manual") {
					x := m.App.chat.rect.X + 8
					_, press := m.App.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
					_, release := m.App.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
					return m, tea.Batch(press, release)
				}
			}
		case tea.KeyF9:
			if m.revived {
				return m, tea.Quit
			}
		}
	}
	_, cmd := m.App.Update(msg)
	return m, tea.Batch(cmd, m.observePaint())
}

func (m *compactionVisualModel) observePaint() tea.Cmd {
	if !m.sawSize || m.App.mainSurf == nil || m.App.mainSurf.Width() != m.App.width || m.App.mainSurf.Height() != m.App.height || m.App.focusedPopup() != nil {
		return nil
	}
	settled := paintedCompactionTitle(m.App, "Compacted context (Manual - Errand) ")
	if m.revived {
		if m.phase == "" && settled != "" && paintedCompactionChatContains(m.App, "Queued prompt executed exactly once") {
			m.settledTitle = settled
			return m.mark("revived")
		}
		return nil
	}
	switch m.phase {
	case "":
		if paintedCompactionChatContains(m.App, "Review the saved source") {
			return m.mark("ready")
		}
	case "ready":
		if paintedCompactionChatContains(m.App, "/compact · Waiting") {
			return m.mark("waiting")
		}
	case "waiting":
		if active := paintedCompactionTitle(m.App, "Compacting context (Manual - Errand) "); active != "" {
			m.activeTitle = active
			return m.mark("active")
		}
	case "active":
		if m.App.ws.AgentMgr().Node(m.id).State.Messages.PendingSteeringCount() == 1 && paintedCompactionChatContains(m.App, "Queue this after compaction · Waiting") {
			return m.mark("queued")
		}
	case "queued":
		if settled != "" && paintedCompactionChatContains(m.App, "Queued prompt executed exactly once") {
			m.settledTitle = settled
			return m.mark("settled")
		}
	}
	return nil
}

func paintedCompactionChatContains(app *App, text string) bool {
	for y := app.chat.rect.Y; y < app.chat.rect.Y+app.chat.rect.H-1; y++ {
		if strings.Contains(shellBufferRow(app, y), text) {
			return true
		}
	}
	return false
}

func (m *compactionVisualModel) mark(phase string) tea.Cmd {
	m.phase = phase
	if m.evidence == "" {
		return nil
	}
	return func() tea.Msg {
		file, err := os.OpenFile(m.evidence, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return compactionVisualEvidenceError{err}
		}
		_, err = fmt.Fprintln(file, phase)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return compactionVisualEvidenceError{err}
		}
		return nil
	}
}
