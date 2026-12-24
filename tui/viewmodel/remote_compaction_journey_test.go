package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/projectstore"

	"crude/types/conversation"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/core"
	"crude/internal/providersim"
	"crude/tui/ui"
	"crude/types/recovery"
	"crude/types/statuscenter"
)

// Restore the committed database of a turn that did not get to shut down.
// The first Stop must cancel only extraction. A second, separate Stop can
// discard the unfinished turn once the two shells see it again.
func TestRemoteAppJourneyStopCompactionOverInterruptedRun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var normal, extraction atomic.Int32
	turnGate, extractionGate := providersim.NewGate(), providersim.NewGate()
	server := providersim.New(t)
	server.Respond(func(req providersim.Request) providersim.Turn {
		if string(req.ToolChoice) == `"none"` {
			extraction.Add(1)
			return simulatedAnswer("Checkpoint must not be installed.").WithGate(extractionGate)
		}
		if normal.Add(1) == 1 {
			return simulatedAnswer("Accepted evidence before restart.").WithGateAfter(2, turnGate)
		}
		return simulatedAnswer("New turn completed.")
	})
	endpoint := server.BaseURL(providersim.Chat)
	runtime := remoteJourneyRuntime(t, endpoint)
	t.Cleanup(turnGate.Release)
	root := t.TempDir()
	first := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, first)
	send := func(shell remoteJourneyShell, text string) tea.Cmd {
		shell.app.composer.input.SetInput(text)
		shell.app.setFocusInput()
		_, cmd := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		return cmd
	}
	runAppCommand(t, first.app, send(first, "Keep this interrupted work.\n"+strings.Repeat("source evidence\n", 4_000)))
	remoteJourneyUntil(t, []remoteJourneyShell{first}, func() bool {
		return first.app.ws.AgentMgr().Node(id).State.Streaming
	})
	sessionID := first.app.ActiveSession.SessionID
	path, err := projectstore.SessionDBPath(root, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sessiondb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	crashImage := filepath.Join(t.TempDir(), "interrupted.db")
	_, snapshotErr := db.Exec(`VACUUM INTO ?`, crashImage)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if snapshotErr != nil {
		t.Fatal(snapshotErr)
	}
	first.app.StopAsyncIO()
	if err := first.app.CloseWorkspaceAttachment(); err != nil {
		t.Fatal(err)
	}
	turnGate.Release()
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(crashImage)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, image, 0600); err != nil {
		t.Fatal(err)
	}
	runtime = remoteJourneyRuntime(t, endpoint)
	t.Cleanup(extractionGate.Release)
	one := newRemoteJourneyShell(t, runtime, root)
	runAppCommand(t, one.app, one.app.launcherResumeSession(sessionID, nil))
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return one.app.AgentView.ActiveID() != "" })
	id = one.app.AgentView.ActiveID()
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.AgentView.ActiveID() == id })
	state := func(shell remoteJourneyShell) *agentstate.State { return shell.app.ws.AgentMgr().Node(id).State }
	incident := state(one).RecoveryStatus()
	if incident.State != recovery.Interrupted || normal.Load() != 1 {
		t.Fatalf("reopening did not expose a passive interrupted run: %+v", incident)
	}
	cmd := send(one, "/compact")
	if cmd == nil {
		t.Fatal("/compact was not accepted after restart")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	remoteJourneyUntil(t, shells, func() bool {
		return extraction.Load() == 1 && state(one).ActiveCompaction.OperationID != "" && state(two).ActiveCompaction.OperationID != ""
	})
	two.app.composer.input.SetInput("Keep my unsent draft.")
	// Esc takes the same Stop path as the menus, without touching peer drafts.
	one.app.setFocusInput()
	_, _ = one.app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	confirmStop(t, one.app, nil)
	select {
	case msg := <-done:
		_, cmd := one.app.Update(msg)
		runAppCommand(t, one.app, cmd)
	case <-time.After(5 * time.Second):
		t.Fatal("Stop targeted the interrupted turn instead of cancelling extraction")
	}
	remoteJourneyUntil(t, shells, func() bool {
		return state(one).ActiveCompaction.OperationID == "" && state(two).ActiveCompaction.OperationID == ""
	})
	for _, shell := range shells {
		requirePaintedCompactionTitle(t, shell.app, "Compaction cancelled (Manual - Errand) ")
		if status := state(shell).RecoveryStatus(); status.ID != incident.ID || !status.CanRetry() || state(shell).Cancelling {
			t.Fatalf("Stop changed the interrupted turn or left Stopping active: %+v", status)
		}
	}
	if !two.app.cancelAgentTurn(id) {
		t.Fatal("a separate Stop could not target the parked turn")
	}
	remoteJourneyUntil(t, shells, func() bool {
		return state(one).RecoveryStatus().State == recovery.Cancelled && state(two).RecoveryStatus().State == recovery.Cancelled &&
			!state(one).Cancelling && !state(two).Cancelling
	})
	if two.app.composer.input.Value() != "Keep my unsent draft." || normal.Load() != 1 {
		t.Fatal("Stop consumed a private draft or sent a provider request")
	}
	runAppCommand(t, one.app, send(one, "Start a new turn."))
	remoteJourneyUntil(t, shells, func() bool {
		return one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted &&
			strings.Contains(ansi.Strip(two.app.View().RenderContent()), "New turn completed.")
	})
}

// Exercise the actual completed-turn -> /compact -> Enter path. A fresh reducer
// has no terminal fence, so injecting compaction into an unused agent misses the
// failure that leaves real connected shells unable to queue their next prompt.
func TestRemoteAppJourneyCompactionQueuesFromBothShells(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var normal, extraction atomic.Int32
	var mu sync.Mutex
	var prompts []string
	gate := providersim.NewGate()
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		text := "INITIAL TURN COMPLETED"
		if string(request.ToolChoice) == `"none"` {
			extraction.Add(1)
			return simulatedAnswer("<<<intent>>>\nPreserve the accepted request.\n<<<work>>>\nEvidence retained.\n<<<state>>>\nClean.\n<<<continuation>>>\nContinue with the next human input.").WithGate(gate)
		} else {
			normal.Add(1)
			for _, message := range slices.Backward(request.Messages) {

				if message.Role == "user" && !strings.Contains(simulatedText(message.Parts), "<") {
					mu.Lock()
					prompts = append(prompts, simulatedText(message.Parts))
					mu.Unlock()
					if strings.HasPrefix(simulatedText(message.Parts), "queued prompt") {
						text = "ANSWER TO " + simulatedText(message.Parts)
					}
					break
				}
			}
		}
		return simulatedAnswer(text)
	})
	t.Cleanup(gate.Release)
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	// Release provider work before Runtime.Close joins admitted core jobs, even
	// when an assertion fails while extraction is deliberately held open.
	t.Cleanup(gate.Release)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.AgentView.ActiveID() == id })
	send := func(shell remoteJourneyShell, text string) {
		t.Helper()
		shell.app.composer.input.SetInput(text)
		shell.app.setFocusInput()
		_, cmd := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, shell.app, cmd)
	}
	send(one, "Keep the complete evidence.\n"+strings.Repeat("source evidence\n", 4_000))
	remoteJourneyUntil(t, shells, func() bool {
		return one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted &&
			two.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted
	})
	one.app.composer.input.SetInput("/compact")
	_, compactCmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if compactCmd == nil {
		t.Fatal("/compact did not schedule a command after the completed turn")
	}
	compactDone := make(chan tea.Msg, 1)
	go func() { compactDone <- compactCmd() }()
	remoteJourneyUntil(t, shells, func() bool { return extraction.Load() > 0 })
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			node := shell.app.ws.AgentMgr().Node(id)
			if node.State.ActiveCompaction.Phase == "" ||
				!strings.Contains(ansi.Strip(shell.app.View().RenderContent()), "Compacting context (Manual - Errand)") {
				return false
			}
		}
		return true
	})
	for _, shell := range shells {
		requirePaintedCompactionTitle(t, shell.app, "Compacting context (Manual - Errand) ")
	}
	two.app.composer.input.SetInput("peer private draft")
	send(one, "queued prompt one")
	remoteJourneyUntil(t, shells, func() bool {
		return pendingJourneyPrompt(one.app, id, "queued prompt one") && pendingJourneyPrompt(two.app, id, "queued prompt one")
	})
	if one.app.composer.input.Value() != "" || two.app.composer.input.Value() != "peer private draft" {
		t.Fatal("queued acknowledgement did not consume only its originating draft")
	}
	send(two, "queued prompt two")
	remoteJourneyUntil(t, shells, func() bool { return pendingJourneyPrompt(one.app, id, "queued prompt two") })
	if two.app.composer.input.Value() != "" || normal.Load() != 1 {
		t.Fatalf("input ran before extraction finished: draft=%q requests=%d", two.app.composer.input.Value(), normal.Load())
	}
	one.app.composer.input.SetInput("new private draft one")
	two.app.composer.input.SetInput("new private draft two")
	gate.Release()
	select {
	case result := <-compactDone:
		_, cmd := one.app.Update(result)
		runAppCommand(t, one.app, cmd)
	case <-time.After(8 * time.Second):
		t.Fatal("compaction did not finish")
	}
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			if !strings.Contains(ansi.Strip(shell.app.View().RenderContent()), "ANSWER TO queued prompt two") ||
				shell.app.ws.AgentActivity(id).Status.Phase != statuscenter.AgentCompleted {
				return false
			}
		}
		return true
	})
	if extraction.Load() != 1 || normal.Load() != 3 {
		t.Fatalf("provider calls: extraction=%d normal=%d", extraction.Load(), normal.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(prompts) != 3 || prompts[1] != "queued prompt one" || prompts[2] != "queued prompt two" {
		t.Fatalf("queued execution order=%q", prompts)
	}
	for i, shell := range shells {
		requirePaintedCompactionTitle(t, shell.app, "Compacted context (Manual - Errand) ")
		if shell.app.composer.input.Value() != fmt.Sprintf("new private draft %s", []string{"one", "two"}[i]) {
			t.Fatal("completion replaced a newer private draft")
		}
		for _, text := range []string{"queued prompt one", "queued prompt two"} {
			count := 0
			answers := 0
			for _, message := range shell.app.ws.AgentMgr().Node(id).State.Messages.Messages() {
				if message.Role == conversation.RoleAssistant && message.Content == "ANSWER TO "+text {
					answers++
				}
				if message.Role == conversation.RoleUser && message.Content == text {
					count++
					if message.PendingSteering {
						t.Fatal("executed prompt is still pending")
					}
				}
			}
			if count != 1 || answers != 1 {
				t.Fatalf("prompt %q appears %d times with %d answers", text, count, answers)
			}
		}
	}
}

func TestRemoteAppJourneyStopCompactionCancelsWholeQueueAndResumeIsPassive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var normal, extraction atomic.Int32
	prompts := []string{"queued alpha", "queued beta", "queued gamma"}
	gate := providersim.NewGate()
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		text := "TURN COMPLETED"
		if string(request.ToolChoice) == `"none"` {
			extraction.Add(1)
			return simulatedAnswer("Complete retained source.").WithGate(gate)
		} else if normal.Add(1) > 1 {
			for _, message := range request.Messages {
				for _, prompt := range prompts {
					if strings.Contains(simulatedText(message.Parts), prompt) {
						t.Errorf("cancelled prompt %q reached the model", prompt)
					}
				}
			}
			text = "FRESH TURN COMPLETED"
		}
		return simulatedAnswer(text)
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	t.Cleanup(gate.Release)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.AgentView.ActiveID() == id })
	one.app.composer.input.SetInput("Keep complete context.\n" + strings.Repeat("evidence\n", 7_000))
	_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, one.app, cmd)
	remoteJourneyUntil(t, shells, func() bool { return one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted })
	one.app.composer.input.SetInput("/compact")
	_, cmd = one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	compactDone := make(chan tea.Msg, 1)
	go func() { compactDone <- cmd() }()
	remoteJourneyUntil(t, shells, func() bool {
		return extraction.Load() != 0 && two.app.ws.AgentMgr().Node(id).State.ActiveCompaction.Phase != ""
	})
	for i, prompt := range prompts {
		shell := shells[i%len(shells)]
		shell.app.composer.input.SetInput(prompt)
		shell.app.setFocusInput()
		_, send := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, shell.app, send)
		remoteJourneyUntil(t, shells, func() bool {
			return pendingJourneyPrompt(one.app, id, prompt) && pendingJourneyPrompt(two.app, id, prompt)
		})
	}
	for _, shell := range shells {
		frame := ansi.Strip(shell.app.View().RenderContent())
		if got := strings.Count(frame, " · Waiting"); got != len(prompts) || strings.Contains(shell.app.composer.input.ContextHint(), "send a note") {
			t.Fatalf("before Stop: %d waiting prompts, help=%q", got, shell.app.composer.input.ContextHint())
		}
	}
	two.app.composer.input.SetInput("newer private draft")
	one.app.setFocusInput()
	_, _ = one.app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	confirmStop(t, one.app, nil)
	select {
	case msg := <-compactDone:
		_, cmd = one.app.Update(msg)
		runAppCommand(t, one.app, cmd)
	case <-time.After(8 * time.Second):
		t.Fatal("Stop did not cancel the extraction request")
	}
	remoteJourneyUntil(t, shells, func() bool {
		return one.app.ws.AgentMgr().Node(id).State.ActiveCompaction.Phase == "" && two.app.ws.AgentMgr().Node(id).State.ActiveCompaction.Phase == ""
	})
	checkCancelled := func(app *App) {
		t.Helper()
		state := app.ws.AgentMgr().Node(app.AgentView.ActiveID()).State
		frame := ansi.Strip(app.View().RenderContent())
		if got := state.Messages.PendingSteeringCount(); got != 0 || state.Cancelling || state.CanStop() ||
			strings.Contains(frame, " · Waiting") || strings.Contains(frame, "sends when the current work finishes") || strings.Contains(frame, "Enter send note") {
			t.Fatalf("Stop left %d prompts waiting, stopping=%v, can stop=%v", got, state.Cancelling, state.CanStop())
		}
		for _, prompt := range prompts {
			if strings.Count(frame, prompt+" · Cancelled") != 1 {
				t.Fatalf("expected one cancelled copy of %q in chat", prompt)
			}
		}
	}
	for _, shell := range shells {
		checkCancelled(shell.app)
	}
	if normal.Load() != 1 || two.app.composer.input.Value() != "newer private draft" {
		t.Fatal("Stop started queued work or consumed the private draft")
	}
	liveRow := requirePaintedCompactionTitle(t, two.app, "Compaction cancelled (Manual - Errand) ")
	resumed := coldResumeCompactionJourney(t, runtime, shells, root, server.BaseURL(providersim.Chat))
	resumedID := resumed.app.AgentView.ActiveID()
	checkCancelled(resumed.app)
	if normal.Load() != 1 || extraction.Load() != 1 {
		t.Fatal("cold resume replayed provider work")
	}
	if resumedRow := requirePaintedCompactionTitle(t, resumed.app, "Compaction cancelled (Manual - Errand) "); resumedRow != liveRow {
		t.Fatalf("cold resume changed cancelled row: live=%q resumed=%q", liveRow, resumedRow)
	}
	resumed.app.composer.input.SetInput("Start fresh.")
	resumed.app.setFocusInput()
	_, send := resumed.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, resumed.app, send)
	remoteJourneyUntil(t, []remoteJourneyShell{resumed}, func() bool {
		return resumed.app.ws.AgentActivity(resumedID).Status.Phase == statuscenter.AgentCompleted &&
			strings.Contains(ansi.Strip(resumed.app.View().RenderContent()), "FRESH TURN COMPLETED")
	})
	if normal.Load() != 2 || extraction.Load() != 1 {
		t.Fatalf("fresh send: %d turns, %d extractions", normal.Load(), extraction.Load())
	}
}

func coldResumeCompactionJourney(t *testing.T, runtime *core.Runtime, shells []remoteJourneyShell, root, endpoint string) remoteJourneyShell {
	t.Helper()
	sessionID := shells[0].app.ActiveSession.SessionID
	for _, shell := range shells {
		shell.app.StopAsyncIO()
		if err := shell.app.CloseWorkspaceAttachment(); err != nil {
			t.Fatal(err)
		}
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	resumed := newRemoteJourneyShell(t, remoteJourneyRuntime(t, endpoint), root)
	runAppCommand(t, resumed.app, resumed.app.launcherResumeSession(sessionID, nil))
	remoteJourneyUntil(t, []remoteJourneyShell{resumed}, func() bool { return resumed.app.AgentView.ActiveID() != "" })
	return resumed
}

func TestRemoteAppJourneyCompactionRefreshesHeaderWithoutAnotherTurn(t *testing.T) {
	var normal atomic.Int32
	gate := providersim.NewGate()
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if string(request.ToolChoice) == `"none"` {
			return simulatedAnswer("<<<intent>>>\nKeep the request.\n<<<work>>>\nRetain the evidence.\n<<<state>>>\nReady.\n<<<continuation>>>\nWait for input.").WithGate(gate)
		}
		if normal.Add(1) == 1 {
			return providersim.Text("INITIAL TURN COMPLETED").WithUsage(providersim.Usage{Input: 140_000, Output: 20, Cached: 70_000})
		}
		return providersim.Text("FOLLOW-UP COMPLETED").WithUsage(providersim.Usage{Input: 61_000, Output: 10, Cached: 12_200})
	})
	endpoint := server.BaseURL(providersim.Chat)
	runtime := remoteJourneyRuntime(t, endpoint)
	t.Cleanup(gate.Release)
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.AgentView.ActiveID() == id })
	send := func(shell remoteJourneyShell, text string) tea.Cmd {
		shell.app.composer.input.SetInput(text)
		shell.app.setFocusInput()
		_, cmd := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		return cmd
	}
	allAt := func(phase statuscenter.AgentPhase) bool {
		for _, shell := range shells {
			if shell.app.ws.AgentActivity(id).Status.Phase != phase {
				return false
			}
		}
		return true
	}
	header := func(shell remoteJourneyShell) string {
		_ = shell.app.View()
		return shellBufferRow(shell.app, shell.app.frameTopRow())
	}
	assertHeader := func(shell remoteJourneyShell, want, absent string) string {
		t.Helper()
		got := header(shell)
		if !strings.Contains(got, want) || absent != "" && strings.Contains(got, absent) {
			t.Fatalf("header = %q; want %q and not %q", got, want, absent)
		}
		return got
	}
	runAppCommand(t, one.app, send(one, "Keep this evidence.\n"+strings.Repeat("source evidence\n", 4_000)))
	remoteJourneyUntil(t, shells, func() bool { return allAt(statuscenter.AgentCompleted) })
	const oldContext = "↑140.0k/200.0k 70%"
	for _, shell := range shells {
		assertHeader(shell, oldContext, "↑~")
	}

	cmd := send(one, "/compact")
	if cmd == nil {
		t.Fatal("/compact did not reach the core")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	remoteJourneyUntil(t, shells, func() bool {
		return one.app.ws.AgentMgr().Node(id).State.ActiveCompaction.Phase == "compaction_extracting" &&
			two.app.ws.AgentMgr().Node(id).State.ActiveCompaction.Phase == "compaction_extracting"
	})
	for _, shell := range shells {
		assertHeader(shell, oldContext, "↑~")
	}
	gate.Release()
	select {
	case result := <-done:
		_, cmd := one.app.Update(result)
		runAppCommand(t, one.app, cmd)
	case <-time.After(8 * time.Second):
		t.Fatal("compaction did not finish")
	}
	remoteJourneyUntil(t, shells, func() bool { return allAt(statuscenter.AgentCompactionResult) })
	var afterTokens int
	for _, row := range one.app.ws.AgentMgr().Node(id).State.Messages.Messages() {
		if row.LifecyclePhase == "compaction_completed" {
			afterTokens = row.LifecycleAfterTokens
		}
	}
	if afterTokens < 1000 || afterTokens >= 140_000 {
		t.Fatalf("fixture did not produce the expected reduction: %d tokens", afterTokens)
	}
	estimate := fmt.Sprintf("↑~%.1fk/200.0k", float64(afterTokens)/1000)
	for _, shell := range shells {
		assertHeader(shell, estimate, oldContext)
		if got := lastRequestCache(shell.app, id); got != "50.0%" {
			t.Fatalf("compaction replaced the last normal request's cache reading: %q", got)
		}
	}
	if normal.Load() != 1 {
		t.Fatal("the header update used another normal request")
	}
	resumed := coldResumeCompactionJourney(t, runtime, shells, root, endpoint)
	assertHeader(resumed, estimate, oldContext)
	if normal.Load() != 1 {
		t.Fatal("reopening replayed provider work")
	}
	runAppCommand(t, resumed.app, send(resumed, "Continue."))
	remoteJourneyUntil(t, []remoteJourneyShell{resumed}, func() bool { return resumed.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted })
	assertHeader(resumed, "↑61.0k/200.0k 30%", estimate)
}

// Read the terminal cell buffer, not the activity strip or a serialized
// transcript. Only the ordinary tool title has a rail and one-cell marker.
func paintedCompactionTitle(app *App, title string) string {
	for y := app.chat.rect.Y; y < app.chat.rect.Y+app.chat.rect.H-1; y++ {
		before, after, found := strings.Cut(shellBufferRow(app, y), title)
		if !found {
			continue
		}
		prefix := strings.Fields(before)
		if len(prefix) >= 2 && prefix[len(prefix)-2] == "│" {
			marker := prefix[len(prefix)-1]
			if marker == "●" || marker == "○" || marker == "×" {
				return "│ " + marker + " " + strings.TrimRight(title+after, " │┃")
			}
		}
	}
	return ""
}

func requirePaintedCompactionTitle(t *testing.T, app *App, title string) string {
	t.Helper()
	paint := ansi.Strip(app.View().RenderContent())
	row := paintedCompactionTitle(app, title)
	if row == "" || strings.Contains(row, "requested with /compact") {
		t.Fatalf("want an ordinary tool title for %q, got %q:\n%s", title, row, paint)
	}
	return row
}

func pendingJourneyPrompt(app *App, id, text string) bool {
	for _, message := range app.ws.AgentMgr().Node(id).State.Messages.Messages() {
		if message.Role == conversation.RoleUser && message.Content == text && message.PendingSteering {
			return strings.Contains(ansi.Strip(app.View().RenderContent()), text)
		}
	}
	return false
}

// The reported failure: /compact typed while the agent works was refused with
// a notice that was easy to miss. Now the shell shows that the request was
// accepted, and the compaction runs as soon as the turn allows it.
func TestRemoteAppJourneyCompactDuringActiveTurnIsAccepted(t *testing.T) {
	t.Run("after_final_step", func(t *testing.T) { runRemoteRequestedCompaction(t, false) })
	t.Run("between_steps", func(t *testing.T) { runRemoteRequestedCompaction(t, true) })
}

func runRemoteRequestedCompaction(t *testing.T, betweenSteps bool) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var normal, extraction atomic.Int32
	held := make(chan struct{}, 1)
	gate := providersim.NewGate()
	compactGate := providersim.NewGate()
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if string(request.ToolChoice) == `"none"` {
			extraction.Add(1)
			return simulatedAnswer("<<<intent>>>\nKeep the request.\n<<<work>>>\nEvidence retained.\n<<<state>>>\nClean.\n<<<continuation>>>\nNone.").WithGate(compactGate)
		}
		if normal.Add(1) == 1 {
			held <- struct{}{}
			if betweenSteps {
				return providersim.CallTools(providersim.ToolCall{Name: "list_directory", Arguments: `{"path":"."}`}).WithGate(gate)
			}
			return simulatedAnswer("TURN FINISHED").WithGate(gate)
		}
		return simulatedAnswer("TURN FINISHED")
	})
	t.Cleanup(gate.Release)
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	shell := newRemoteJourneyShell(t, runtime, root)
	t.Cleanup(gate.Release)
	t.Cleanup(compactGate.Release)
	id := remoteJourneyCreate(t, shell)
	shells := []remoteJourneyShell{shell}
	shell.app.composer.input.SetInput("Keep the complete evidence.\n" + strings.Repeat("source evidence\n", 4_000))
	shell.app.setFocusInput()
	_, cmd := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, shell.app, cmd)
	select {
	case <-held:
	case <-time.After(8 * time.Second):
		t.Fatal("the turn did not reach its model request")
	}
	remoteJourneyUntil(t, shells, func() bool { return shell.app.ws.AgentTurnActive(id) })

	requestCompact := func(want string) {
		t.Helper()
		shell.app.composer.input.SetInput("/compact")
		_, compactCmd := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if compactCmd == nil {
			t.Fatal("/compact during an active turn did not reach the session")
		}
		_, next := shell.app.Update(compactCmd())
		runAppCommand(t, shell.app, next)
		paint := ansi.Strip(shell.app.View().RenderContent())
		if !strings.Contains(paint, want) || strings.Contains(paint, "Stop the active turn") {
			t.Fatalf("expected /compact notice %q:\n%s", want, paint)
		}
	}
	requestCompact("Compaction will start after the current step.")
	requestCompact("Compaction is already requested.")
	// A temporary footer is not the queue. A second shell that attaches
	// after acceptance must see the same waiting row, not a local echo.
	peer := newRemoteJourneyShell(t, runtime, root)
	shells = append(shells, peer)
	peer.app.Update(tea.WindowSizeMsg{Width: 50, Height: 22})
	remoteJourneyUntil(t, shells, func() bool {
		for _, s := range shells {
			s.app.View()
			if s.app.AgentView.ActiveID() != id || !paintedCompactionChatContains(s.app, "/compact · Waiting") {
				return false
			}
		}
		return true
	})
	for _, s := range shells {
		if s.app.ws.AgentMgr().Node(id).State.ActiveCompaction.OperationID != "" {
			t.Fatal("waiting request displaced the active turn before its step finished")
		}
		for _, frame := range []int{0, ui.ActivityBlinkPhaseMillis} {
			s.app.SpinFrame = frame
			s.app.paintShellFrame()
			if !paintedCompactionChatContains(s.app, ui.ActivityDot(frame)+" /compact · Waiting") {
				t.Fatalf("waiting row did not blink at %d: %s", frame, ansi.Strip(s.app.View().RenderContent()))
			}
		}
	}
	if extraction.Load() != 0 {
		t.Fatal("compaction overlapped the model request in flight")
	}
	gate.Release()
	remoteJourneyUntil(t, shells, func() bool {
		return extraction.Load() == 1 && strings.Contains(ansi.Strip(shell.app.View().RenderContent()), "Compacting context (Manual - Errand)") &&
			peer.app.ws.AgentMgr().Node(id).State.ActiveCompaction.Phase == "compaction_extracting"
	})
	requirePaintedCompactionTitle(t, shell.app, "Compacting context (Manual - Errand) ")
	// The turn has taken the request, but the provider has not answered yet.
	// A repeat here used to schedule another extraction of the new checkpoint.
	requestCompact("Context compaction is already running.")
	for _, s := range shells {
		s.app.View()
		if paintedCompactionChatContains(s.app, "/compact · Waiting") {
			t.Fatal("the queued command remained alongside the running operation")
		}
	}
	compactGate.Release()
	wantPhase, wantTrigger, wantNormal := statuscenter.AgentCompactionResult, "manual", int32(1)
	if betweenSteps {
		wantPhase, wantTrigger, wantNormal = statuscenter.AgentCompleted, "requested", 2
	}
	remoteJourneyUntil(t, shells, func() bool {
		return extraction.Load() == 1 && shell.app.ws.AgentActivity(id).Status.Phase == wantPhase &&
			strings.Contains(ansi.Strip(shell.app.View().RenderContent()), "Compacted context")
	})
	liveRow := requirePaintedCompactionTitle(t, shell.app, "Compacted context (Manual - Errand) ")
	for _, message := range shell.app.ws.AgentMgr().Node(id).State.Messages.Messages() {
		if message.LifecyclePhase == "compaction_completed" && message.LifecycleTrigger == wantTrigger {
			wantTrigger = ""
			break
		}
	}
	if wantTrigger != "" {
		t.Fatalf("fixture never completed the %s compaction", wantTrigger)
	}
	for _, notice := range shell.app.ws.Status().Notifications(false) {
		if notice.Severity == statuscenter.SeverityError && strings.Contains(strings.ToLower(notice.Summary), "compact") {
			t.Fatalf("accepted compaction reported an error: %+v", notice)
		}
	}
	if normal.Load() != wantNormal {
		t.Fatalf("model requests=%d, want %d in the original turn", normal.Load(), wantNormal)
	}
	resumed := coldResumeCompactionJourney(t, runtime, shells, root, server.BaseURL(providersim.Chat))
	if resumedRow := requirePaintedCompactionTitle(t, resumed.app, "Compacted context (Manual - Errand) "); resumedRow != liveRow {
		t.Fatalf("cold resume changed requested row: live=%q resumed=%q", liveRow, resumedRow)
	}
	if normal.Load() != wantNormal || extraction.Load() != 1 {
		t.Fatal("cold resume replayed provider work")
	}
}

func TestRemoteAppJourneyAutomaticCompactionTitleSurvivesColdResume(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var normal, extraction atomic.Int32
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if string(request.ToolChoice) == `"none"` {
			extraction.Add(1)
			return simulatedAnswer("<<<intent>>>\nKeep source evidence.\n<<<work>>>\nEvidence retained.\n<<<state>>>\nCheckpoint ready.\n<<<continuation>>>\nFinish the request.")
		}
		normal.Add(1)
		return simulatedAnswer("Evidence reviewed.")
	})
	endpoint := server.BaseURL(providersim.Chat)
	runtime := remoteJourneyRuntimeConfig(t, endpoint, func(cfg *session.Config) {
		profile := cfg.Agents.Profiles["default"]
		category := profile.Categories[session.CategoryDefault]
		percentage := 50
		category.ModelContextWindow, category.ModelMaxOutput = 80_000, 2_048
		category.ContextCompactionPercent = &percentage
		profile.Categories[session.CategoryDefault] = category
		cfg.Agents.Profiles["default"] = profile
	})
	root := t.TempDir()
	shell := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, shell)
	shells := []remoteJourneyShell{shell}
	runAppCommand(t, shell.app, shell.app.submitPreparedInput(id, provider.UserInput{
		Text:        "Review the evidence.\n" + strings.Repeat("retained source evidence\n", 4_000),
		DisplayText: "Review the retained source evidence.",
	}, shell.app.composer.input.DraftRevision()))
	remoteJourneyUntil(t, shells, func() bool {
		return normal.Load() == 1 && shell.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted
	})
	liveRow := requirePaintedCompactionTitle(t, shell.app, "Compacted context (Auto - Errand) ")
	audit := func(app *App) string {
		t.Helper()
		for _, row := range app.ws.AgentMgr().Node(app.AgentView.ActiveID()).State.Messages.Messages() {
			if row.LifecyclePhase == "compaction_completed" {
				if !strings.Contains(row.Content, "Setting: 50%") || !strings.Contains(row.Content, "Summary:") || strings.Contains(row.Content, "retained source evidence") {
					t.Fatalf("missing or unsafe compaction detail: %.500s", row.Content)
				}
				return row.Content
			}
		}
		t.Fatal("no completed compaction")
		return ""
	}
	liveDetail := audit(shell.app)
	if extraction.Load() == 0 {
		t.Fatal("automatic compaction did not reach the provider")
	}
	extractions := extraction.Load()
	resumed := coldResumeCompactionJourney(t, runtime, shells, root, endpoint)
	if resumedRow := requirePaintedCompactionTitle(t, resumed.app, "Compacted context (Auto - Errand) "); resumedRow != liveRow {
		t.Fatalf("cold resume changed automatic row: live=%q resumed=%q", liveRow, resumedRow)
	}
	if audit(resumed.app) != liveDetail {
		t.Fatal("cold resume changed the reason or token breakdown")
	}
	if normal.Load() != 1 || extraction.Load() != extractions {
		t.Fatal("cold resume replayed provider work")
	}
}

// lastRequestCache reads the same facts the Agents page paints.
func lastRequestCache(app *App, agentID string) string {
	for _, line := range app.agentUsageFacts(agentID) {
		if line.Label == "Last request cache" {
			return line.Value
		}
	}
	return ""
}
