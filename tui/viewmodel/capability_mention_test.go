package viewmodel

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/internal/providersim"
	"crude/tui/rendering"
	"crude/tui/screens/activitybar"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/workspace"
)

func TestConnectedCapabilityMentionsUseExactTargets(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "review")
	if err := os.Mkdir(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const marker = "USE THE EXACT LOCAL SKILL INSTRUCTIONS"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: review\ndescription: Check the recorded evidence.\n---\n"+marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var network atomic.Int32
	mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		network.Add(1)
		http.Error(w, "Do not connect during a mention", http.StatusBadRequest)
	}))
	defer mcp.Close()
	sim := providersim.New(t)
	requests := make(chan providersim.Request, 8)
	gate := providersim.NewGate()
	defer gate.Release()
	sim.Respond(func(r providersim.Request) providersim.Turn {
		requests <- r
		reply := simulatedAnswer("Mention request accepted")
		if r.Index == 2 {
			return reply.WithGate(gate)
		}
		return reply
	})
	const skillID, serverID = "a-review-skill", "z-review-server"
	runtime := remoteJourneyRuntime(t, sim.BaseURL(providersim.Chat), func(ws *workspace.Workspace) {
		settings := ws.AppDefaults()
		settings.Capabilities.Skills[skillID] = captypes.SkillConfig{
			ID: skillID, Path: skillDir, Scope: captypes.ScopeApplication, Mode: "manual",
		}
		settings.Capabilities.Connections[serverID] = captypes.ConnectionConfig{
			ID: serverID, Name: "review", Transport: "http", URL: mcp.URL, Scope: captypes.ScopeApplication,
		}
		ws.SetAppDefaults(settings)
	})
	shell := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, shell)
	app := shell.app
	app.setFocusInput()
	key := func(code rune, text string) {
		t.Helper()
		_, command := app.Update(tea.KeyPressMsg{Code: code, Text: text})
		runAppCommand(t, app, command)
	}
	typeQuery := func() {
		t.Helper()
		for _, r := range "@review" {
			key(r, string(r))
		}
	}
	typeQuery()
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.composer.input.MentionActive() && strings.Contains(app.View().RenderContent(), "Check the recorded evidence")
	})
	key(tea.KeyTab, "")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return len(app.composer.input.ReferenceTargets()) == 1
	})
	typeQuery()
	_ = app.View()
	clicked := false
	for y := range app.height {
		line := rowText(app, y)
		if !strings.Contains(line, "review") || !strings.HasSuffix(strings.TrimSpace(line), "MCP") {
			continue
		}
		x := rendering.VisibleWidth(line[:strings.Index(line, "review")])
		_, press := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		_, release := app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
		runAppCommand(t, app, press)
		runAppCommand(t, app, release)
		clicked = true
		break
	}
	if !clicked {
		t.Fatal("configured MCP server did not paint in the mixed list")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return len(app.composer.input.ReferenceTargets()) == 2
	})
	if len(requests) != 0 || network.Load() != 0 {
		t.Fatal("picking a mention sent the draft or connected an MCP server")
	}
	draft := app.composer.input.Value()
	if draft != "[review · Skill] [review · MCP] " {
		t.Fatalf("the draft does not distinguish the two targets: %q", draft)
	}
	refs := make([]sessiondb.Reference, 0, 2)
	for _, span := range app.composer.input.ReferenceTargets() {
		ref, ok := app.RefStore().Reference(span.ReferenceID)
		if !ok {
			t.Fatal("chip has no durable reference")
		}
		refs = append(refs, ref)
	}
	for i, want := range []string{skillID, serverID} {
		target, err := refs[i].CapabilityMention()
		if err != nil || target.ID != want || strings.Contains(refs[i].Content, marker) || strings.Contains(refs[i].Content, mcp.URL) {
			t.Fatalf("reference stored the wrong target or private contents: %+v (%v)", target, err)
		}
	}
	key(tea.KeyEnter, "")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return len(requests) == 1 && strings.Contains(app.View().RenderContent(), "Mention request accepted")
	})
	req := <-requests
	if !strings.Contains(string(req.Raw), marker) || !strings.Contains(string(req.Raw), "mcp_server_mention") ||
		!strings.Contains(string(req.Raw), serverID) || network.Load() != 0 {
		t.Fatal("provider context did not contain both exact selections, or a server connected without a call")
	}
	if app.composer.input.Value() != "" {
		t.Fatal("accepted draft was not cleared by its receipt")
	}
	second := newRemoteJourneyShell(t, runtime, root)
	remoteJourneyUntil(t, []remoteJourneyShell{second}, func() bool {
		return second.app.AgentView.ActiveID() == id && strings.Contains(second.app.View().RenderContent(), "[review · MCP]")
	})
	if restored, ok := second.app.RefStore().Reference(refs[1].ID); !ok || restored != refs[1] {
		t.Fatal("reattach did not restore the typed reference")
	}
	app = second.app
	clickTranscriptAttachment(t, app, refs[1].DisplayName())
	if !app.overlayHost.IsOpen(ui.OverlayWorkspaceSettings) || network.Load() != 0 {
		t.Fatal("opening the sent chip did not reveal passive Settings")
	}
	app.overlayHost.Close(ui.OverlayWorkspaceSettings)
	runAppCommand(t, app, app.openPromptHistory())
	history := app.composer.history.Entries()
	if len(history) == 0 || len(history[0].Attachments) != 2 {
		t.Fatal("prompt history lost the selected capabilities")
	}
	app.overlayHost.Close(ui.OverlayPromptHistory)
	runAppCommand(t, app, app.recallPrompt(app.composer.input.RecallPrompt(history[0])))
	recalled := app.composer.input.PromptReferences()
	if len(recalled) != 2 || recalled[1].Content != refs[1].Content {
		t.Fatal("recall did not restore the same capability bindings")
	}
	for _, enabled := range []bool{false, true} {
		op, err := app.ws.PrepareSessionCapabilityToggle(app.ActiveSession.SessionID, serverID, enabled)
		if err != nil {
			t.Fatal(err)
		}
		result := op.Run()
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		app.ws.ApplySessionSettingsResult(result)
		if !enabled {
			app.setFocusInput()
			before := app.composer.input.Value()
			key(tea.KeyEnter, "")
			if app.composer.input.Value() != before || len(requests) != 0 {
				t.Fatal("a rejected, turned-off mention lost the draft or reached the provider")
			}
		}
	}
	app.composer.input.SetReferenceDraft("Start the turn before sending a note.", nil)
	app.setFocusInput()
	key(tea.KeyEnter, "")
	remoteJourneyUntil(t, []remoteJourneyShell{second}, func() bool {
		return len(requests) == 1 && app.ws.AgentTurnActive(id)
	})
	initial := <-requests
	app.composer.input.SetReferenceDraft("In this note use ", nil)
	for _, r := range "@z-review-server" {
		key(r, string(r))
	}
	_ = app.View()
	key(tea.KeyTab, "")
	remoteJourneyUntil(t, []remoteJourneyShell{second}, func() bool { return len(app.composer.input.ReferenceTargets()) == 1 })
	key(tea.KeyEnter, "")
	gate.Release()
	remoteJourneyUntil(t, []remoteJourneyShell{second}, func() bool { return len(requests) == 1 })
	note := <-requests
	if !strings.Contains(string(note.Raw), "In this note use") ||
		strings.Count(string(note.Raw), "mcp_server_mention id") != strings.Count(string(initial.Raw), "mcp_server_mention id")+1 ||
		network.Load() != 0 {
		t.Fatal("steering did not add its exact server reference once without connecting")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{second}, func() bool {
		return !app.ws.AgentTurnActive(id)
	})
	app.composer.input.SetReferenceDraft("Copy ", nil)
	app.composer.input.InsertReference(refs[1])
	fragment := app.composer.input.Value()
	app.composer.input.SetClipboardCopy(func(string) tea.Cmd { return nil })
	app.composer.input.SetSelection(0, len([]rune(fragment)))
	_, copyCmd := app.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	runAppCommand(t, app, copyCmd)
	_ = remoteJourneyCreate(t, second)
	app.setFocusInput()
	_, pasteCmd := app.Update(tea.PasteMsg{Content: fragment})
	runAppCommand(t, app, pasteCmd)
	imported := app.composer.input.PromptReferences()
	if len(imported) != 1 || imported[0].ID == refs[1].ID || imported[0].SessionID != app.ActiveSession.SessionID ||
		imported[0].Kind != refs[1].Kind || imported[0].Content != refs[1].Content || len(requests) != 0 {
		t.Fatal("copy and paste did not import the exact reference to the receiving agent")
	}
	if _, ok := activitybar.ViewFromID("skills"); ok {
		t.Fatal("a retired rail destination can still open")
	}
	if _, ok := activitybar.ViewFromID("mcp"); ok {
		t.Fatal("a retired rail destination can still open")
	}
}
