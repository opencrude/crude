package viewmodel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/internal/providersim"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/statusoverview"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/insight"
	"crude/types/inspect"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/langserver"
)

func TestConnectedAnalysisStaticOnlyKeepsEditingAndRejectsSessionProbe(t *testing.T) {
	type diagnosticResults struct{ probe, panel string }
	results := make(chan diagnosticResults, 1)
	endpoint := providersim.New(t)
	endpoint.Respond(func(request providersim.Request) providersim.Turn {
		var observed diagnosticResults
		for _, message := range request.Messages {
			if message.Role != "tool" {
				continue
			}
			switch simulatedToolResult(message).CallID {
			case "static-only-probe":
				observed.probe = simulatedText(message.Parts)
			case "static-only-problems":
				observed.panel = simulatedText(message.Parts)
			}
		}
		if observed.probe != "" || observed.panel != "" {
			results <- observed
			return simulatedAnswer("Static only probe refused.")
		}
		advertised := false
		for _, definition := range request.Tools {
			advertised = advertised || definition.Name == "lsp"
		}
		if !advertised {
			t.Error("explicit session probe mode did not offer the lsp tool")
		}
		return simulatedCalls(
			providersim.ToolCall{ID: "static-only-problems", Name: "crude_control", Arguments: `{"command":"diagnostics.problems","arguments":{}}`},
			providersim.ToolCall{ID: "static-only-probe", Name: "lsp", Arguments: `{"operation":"diagnostics","path":"main.go"}`},
		)
	})
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	if err := os.WriteFile(path, []byte("package main\nvar Answer = 42\n"), 0600); err != nil {
		t.Fatal(err)
	}
	server := &immediateTreeDiagRuntime{filePath: path, diags: []insight.LSPDiagnostic{{Severity: insight.DiagError, Message: "must never be published"}}}
	authority := make(chan *langserver.Manager, 1)
	runtime := remoteJourneyRuntime(t, endpoint.BaseURL(providersim.Chat), func(w *workspace.Workspace) {
		w.LSPMgr.SetRuntime(server)
		authority <- w.LSPMgr
		// Deliberately no grantSemanticFixture: a configured server, enabled
		// editor features and the retained core governor confer no Trust.
	})
	one := newRemoteJourneyShell(t, runtime, root)
	manager := <-authority
	id := remoteJourneyCreate(t, one)
	shells := []remoteJourneyShell{one}
	one.app.composer.input.SetInput("preserve private composer")
	requestShellForTest(t, runtime, shells, one, "settings.open", map[string]any{"scope": "session"}, nil)
	gateway := analysisControlGateway(t, runtime, one, root, []control.Effect{control.Read, control.Write})
	for _, step := range []struct {
		id string
		op ui.ControlOperation
	}{
		{"session-settings/form/code-intelligence", ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"off"`)}},
		{"session-settings/form/code-intelligence", ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"on"`)}},
		{"session-settings/actions/save", ui.ControlOperation{Verb: "activate"}},
	} {
		_, desc, node := invokeDeckControl(t, one, step.id, step.op)
		if desc.HumanOnly || desc.Effect != control.Write {
			t.Fatalf("session feature preference is not an ordinary choice: %+v", desc)
		}
		if result := gateway(node, step.op, desc.ID); result.State != control.Applied {
			t.Fatalf("session code intelligence choice: %+v", result)
		}
	}
	one.app.openSessionSettings()
	settings := one.app.sessionSettings().ToSettings()
	if settings.SessionCodeIntelligence == nil || !*settings.SessionCodeIntelligence {
		t.Fatal("session Code Intelligence was not explicitly enabled")
	}
	// Close the clean native deck without touching the persisted session choice.
	_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	runAppCommand(t, one.app, cmd)
	ed := liveTestOpen(t, one.app, path)
	remoteJourneyUntil(t, shells, func() bool {
		state, _ := ed.InsightStatus()
		return state == insight.Current
	})
	ed.SetCursorPosition(1, len("var Answer"))
	one.app.setFocusEditor()
	_, cmd = one.app.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	runAppCommand(t, one.app, cmd)
	liveTestSync(t, one.app)
	remoteJourneyUntil(t, shells, func() bool {
		state, _ := ed.InsightStatus()
		return state == insight.Current && ed.Value() == "package main\nvar Answerx = 42\n"
	})
	if paint := ansi.Strip(one.app.View().RenderContent()); !strings.Contains(paint, "Answerx = 42") {
		t.Fatalf("static-only source editing/syntax did not render:\n%s", paint)
	}
	_, cmd = one.app.Update(statusoverview.NavigateMsg{Action: "lsp:start-all"})
	runAppCommand(t, one.app, cmd)
	if manager.EditorEnabled() || manager.ServerReady() || manager.AnalysisPolicy().Trust != setting.AnalysisUndecided {
		t.Fatal("opening source or explicit Start supplied semantic execution authority")
	}
	_, header, _ := one.app.activeHeaderContext()
	if header != "Restricted mode" {
		t.Fatalf("editor header status = %q", header)
	}
	if footer := one.app.footerStatusSegments()[0].Text; footer != "Problems: off" {
		t.Fatalf("footer status = %q", footer)
	}
	// Open Problems through the footer control, as the user does.
	_, cmd = one.app.Update(shellfooter.ActionMsg{Action: "problems"})
	runAppCommand(t, one.app, cmd)
	// The pane offers the repair; the bottom-left footer names the state in
	// two words, and its menu keeps the full reason.
	if paint := ansi.Strip(one.app.View().RenderContent()); !strings.Contains(paint, "Trust folder") || strings.Contains(paint, "Language servers do not run") {
		t.Fatalf("rendered static state hides the repair or writes the reason into the pane:\n%s", paint)
	}
	if status := one.app.problemFooterStatus(); status.Text != "Restricted mode" || !status.Attention || status.Action != "language:trust" {
		t.Fatalf("footer status = %+v", status)
	}
	menu := one.app.problemChecksMenu()
	if menu == nil || len(menu.Sections) == 0 || len(menu.Sections[0].Items) == 0 || menu.Sections[0].Items[0].Label != "Language servers do not run in restricted mode." {
		t.Fatalf("footer menu lost the reason: %+v", menu)
	}
	one.app.hideWorkspacePanel()
	one.app.switchToAgentView(id)
	if one.app.composer.input.Value() != "preserve private composer" {
		t.Fatal("static-only navigation or settings consumed the composer")
	}
	one.app.composer.input.SetInput("ask for source diagnostics")
	runAppCommand(t, one.app, one.app.submitInput(id, one.app.composer.input.Value(), nil))
	var observed diagnosticResults
	remoteJourneyUntil(t, shells, func() bool {
		select {
		case observed = <-results:
		default:
		}
		return (observed.probe != "" || observed.panel != "") && strings.Contains(ansi.Strip(one.app.View().RenderContent()), "Static only probe refused.")
	})
	if !strings.Contains(observed.probe, "restricted mode") || !strings.Contains(observed.probe, "trust this folder") {
		t.Fatalf("direct session probe did not report the current Trust reason: %s", observed.probe)
	}
	var result control.Result
	if err := json.Unmarshal([]byte(observed.panel), &result); err != nil {
		t.Fatalf("agent did not receive Problems evidence beside the probe: %s (%v)", observed.panel, err)
	}
	panel := diagnosticPage(t, result, inspect.DefaultBytes)
	if !strings.Contains(string(panel.Source), "Language servers do not run") || panel.Total != 0 {
		t.Fatalf("Problems read did not preserve the retained restricted state: %s", panel.Source)
	}
	// Join the exact owner; no sleeps or empty-row proxy stand in for checking
	// provider construction after open, manual Start and a real session lsp call.
	manager.Close()
	server.mu.Lock()
	created := len(server.rootURIs)
	server.mu.Unlock()
	if created != 0 || len(manager.AllDiagnostics()) != 0 || manager.AnalysisPolicy().Trust != setting.AnalysisUndecided {
		t.Fatalf("Static only constructed %d providers or acquired semantic authority", created)
	}
	if ed.Value() != "package main\nvar Answerx = 42\n" {
		t.Fatal("session probe consumed private source work")
	}
}
