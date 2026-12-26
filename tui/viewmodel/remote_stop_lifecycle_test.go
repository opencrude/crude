package viewmodel

import (
	"context"
	"encoding/xml"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/internal/providersim"
	"crude/tui/chatprojection"
	"crude/types/conversation"
	"crude/types/recovery"
	"crude/types/statuscenter"
	"crude/workspace"
)

func TestConnectedPromptAppearsWhenContinuingParkedRun(t *testing.T) {
	const prompt = "Continue with this new instruction."
	const answer = "Provider continued the conversation."
	gate := providersim.NewGate()
	server := providersim.New(t)
	var requests atomic.Int32
	server.Respond(func(providersim.Request) providersim.Turn {
		requests.Add(1)
		return providersim.Text(answer).WithGate(gate)
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	sender := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, sender)
	observer := newRemoteJourneyShell(t, runtime, root)
	defer gate.Release()
	shells := []remoteJourneyShell{sender, observer}
	sessionID := sender.app.ActiveSession.SessionID
	var backend *session.Session
	var interrupted atomic.Bool
	if err := runtime.Each(t.Context(), func(ws *workspace.Workspace) {
		backend = ws.BackendSession(sessionID)
		if backend != nil {
			backend.SetBeforeTurnHook(func(context.Context, string) error {
				if interrupted.CompareAndSwap(false, true) {
					panic("interrupt the first test turn before sending a provider request")
				}
				return nil
			})
		}
	}); err != nil || backend == nil {
		t.Fatalf("could not configure the real recovery owner: %v", err)
	}
	send := func(text string) {
		t.Helper()
		sender.app.composer.input.SetInput(text)
		sender.app.setFocusInput()
		_, cmd := sender.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, sender.app, cmd)
	}
	send("Start a task that will be interrupted.")
	remoteJourneyUntil(t, shells, func() bool {
		node := sender.app.ws.AgentMgr().Node(id)
		return node.State.RecoveryStatus().State == recovery.NeedsAttention &&
			!backend.HasActiveTurns() && observer.app.AgentView.ActiveID() == id
	})
	if requests.Load() != 0 {
		t.Fatal("the first run was not parked before its provider request")
	}
	observer.app.composer.input.SetInput("Private draft on the second shell.")
	send(prompt)
	if sender.app.composer.input.Value() != "" {
		t.Fatal("new input did not receive an admission receipt")
	}
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			frame := strings.Join(strings.Fields(ansi.Strip(shell.app.View().RenderContent())), " ")
			if strings.Contains(frame, answer) || strings.Count(frame, prompt) > 1 {
				t.Fatalf("unreleased provider output or duplicate prompt: %q", frame)
			}
			if !strings.Contains(frame, prompt) || !shell.app.ws.AgentActivity(id).Active {
				return false
			}
		}
		return requests.Load() == 1
	})
	if observer.app.composer.input.Value() != "Private draft on the second shell." {
		t.Fatal("another shell's prompt consumed the observer's draft")
	}
	gate.Release()
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			frame := strings.Join(strings.Fields(ansi.Strip(shell.app.View().RenderContent())), " ")
			start, end := strings.Index(frame, prompt), strings.Index(frame, answer)
			if start < 0 || end <= start || strings.Count(frame, prompt) != 1 {
				return false
			}
		}
		return requests.Load() == 1
	})
}

func TestRemoteAppJourneyRepeatedStopSteeringCompactionAndResume(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var normal, extraction atomic.Int32
	var requestsMu sync.Mutex
	var selectedRequests []string
	t.Cleanup(func() {
		if t.Failed() {
			requestsMu.Lock()
			defer requestsMu.Unlock()
			t.Logf("provider selections (%d normal requests): %q", normal.Load(), selectedRequests)
		}
	})
	steeringGate := providersim.NewGate()
	holdGate := providersim.NewGate()
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if string(request.ToolChoice) == `"none"` {
			extraction.Add(1)
			text := "<<<intent>>>\nKeep the user's work and corrections.\n<<<work>>>\nAccepted transcript remains archived.\n<<<state>>>\nSafe checkpoint.\n<<<continuation>>>\nFollow new input without replaying effects."
			return simulatedAnswer(text)
		}
		normal.Add(1)
		latest := ""
		hasSteering := false
		for _, message := range slices.Backward(request.Messages) {

			if message.Role != "user" {
				continue
			}
			text, steering := stopJourneyHumanText(simulatedText(message.Parts))
			if strings.HasPrefix(text, "HOLD ") || strings.HasPrefix(text, "FOLLOW ") || text == "FAIL AUTH" {
				latest = text
				break
			}
			hasSteering = hasSteering || steering
		}
		// An accepted steering envelope remains historical model context on
		// later turns. It is not the current request and must not mask a newer
		// direct FOLLOW/FAIL AUTH input in this provider fixture.
		steering := hasSteering && latest == "HOLD for genuine steering"
		requestsMu.Lock()
		selectedRequests = append(selectedRequests, fmt.Sprintf("%s steering=%v", strings.Split(latest, "\n")[0], steering))
		requestsMu.Unlock()
		if latest == "FAIL AUTH" {
			return providersim.HTTPError(providersim.Auth).WithFaultMessage("test credential rejected")
		}
		if strings.HasPrefix(latest, "HOLD ") && !steering {
			gate := holdGate
			if latest == "HOLD for genuine steering" {
				gate = steeringGate
			}
			return simulatedAnswer("ACCEPTED BEFORE STOP").WithGateAfter(chatFirstTextEvents, gate)
		}
		if steering {
			return simulatedAnswer("HUMAN STEERING REACHED THE MODEL")
		}
		return simulatedAnswer("FOLLOW-UP COMPLETED")
	})
	configure := func(cfg *session.Config) {
		profile := cfg.Agents.Profiles["default"]
		category := profile.Categories[session.CategoryDefault]
		percentage := 50
		category.ModelContextWindow = 80_000
		category.ContextCompactionPercent = &percentage
		category.ModelMaxOutput = 2048
		profile.Categories[session.CategoryDefault] = category
		cfg.Agents.Profiles["default"] = profile
	}
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), configure)
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.AgentView.ActiveID() == id })
	send := func(shell remoteJourneyShell, text string) {
		t.Helper()
		if shell.app.issues.owner != nil {
			t.Fatalf("connected journey rejected a publication before Send: %+v", shell.app.issues.owner.screen.Issue())
		}
		shell.app.composer.input.SetInput(text)
		shell.app.setFocusInput()
		_, cmd := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, shell.app, cmd)
		if shell.app.composer.input.Value() != "" {
			t.Fatalf("connected Send did not accept %q; draft retained, pending admissions=%d", strings.Split(text, "\n")[0], len(shell.app.composer.admissions))
		}
	}
	send(one, "FOLLOW seed evidence\n"+strings.Repeat("retained source evidence\n", 4_000))
	remoteJourneyUntil(t, shells, func() bool {
		return normal.Load() == 1 && one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted
	})
	compacted := false
	for _, message := range one.app.ws.AgentMgr().Node(id).State.Messages.Messages() {
		compacted = compacted || message.LifecyclePhase == "compaction_completed" && message.LifecycleTrigger != "manual"
	}
	if !compacted {
		t.Fatal("dense journey did not commit automatic/background compaction")
	}
	for cycle := range 5 {
		owner, peer := shells[cycle%2], shells[(cycle+1)%2]
		text := fmt.Sprintf("HOLD %d", cycle)
		before := normal.Load()
		send(owner, text)
		remoteJourneyUntil(t, shells, func() bool { return normal.Load() > before && owner.app.ws.AgentMgr().Node(id).State.Streaming })
		peer.app.composer.input.SetInput("peer draft remains")
		stopRevision := owner.app.ws.AgentMgr().Node(id).State.Messages.Version()
		if !owner.app.cancelAgentTurn(id) {
			t.Fatal("active turn could not be stopped")
		}
		if got := owner.app.ws.AgentMgr().Node(id).State.Messages.Version(); got != stopRevision {
			t.Fatalf("Stop changed canonical replica conversation revision: %d -> %d", stopRevision, got)
		}
		// Repeated Stop is a no-op, never a second terminal generation.
		owner.app.cancelAgentTurn(id)
		remoteJourneyUntil(t, shells, func() bool {
			for _, shell := range shells {
				if shell.app.issues.owner != nil {
					t.Fatalf("Stop rejected a connected publication: %+v", shell.app.issues.owner.screen.Issue())
				}
				state := shell.app.ws.AgentMgr().Node(id).State
				if shell.app.ws.AgentTurnActive(id) || state.Cancelling || state.RecoveryStatus().CanRetry() || !strings.Contains(ansi.Strip(shell.app.View().RenderContent()), "Stopped") {
					return false
				}
			}
			return true
		})
		if peer.app.composer.input.Value() != "peer draft remains" {
			t.Fatal("Stop consumed another shell's draft")
		}
		send(owner, fmt.Sprintf("FOLLOW %d", cycle))
		remoteJourneyUntil(t, shells, func() bool {
			for _, shell := range shells {
				state := shell.app.ws.AgentMgr().Node(id).State
				if state.RecoveryStatus().State == recovery.NeedsAttention {
					t.Fatalf("cycle %d stranded in recovery: %+v", cycle, state.RecoveryStatus())
				}
				if shell.app.ws.AgentActivity(id).Status.Phase != statuscenter.AgentCompleted {
					return false
				}
				paint := ansi.Strip(shell.app.View().RenderContent())
				if strings.Contains(paint, "<turn_context>") || strings.Contains(paint, "<workspace_event") {
					t.Fatal("hidden provider context leaked into the transcript")
				}
			}
			return true
		})
	}
	if extraction.Load() == 0 {
		t.Fatal("dense journey never exercised automatic compaction")
	}
	if normal.Load() != 11 {
		t.Fatalf("repeated Stop/follow-up duplicated provider work: %d", normal.Load())
	}
	send(one, "HOLD for genuine steering")
	remoteJourneyUntil(t, shells, func() bool { return normal.Load() == 12 && one.app.ws.AgentMgr().Node(id).State.Streaming })
	send(two, "this correction must reach the model, not just the journal")
	remoteJourneyUntil(t, shells, func() bool { return one.app.ws.AgentMgr().Node(id).State.Messages.PendingSteeringCount() == 1 })
	steeringGate.Release()
	remoteJourneyUntil(t, shells, func() bool {
		return normal.Load() == 13 && one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted &&
			strings.Contains(ansi.Strip(one.app.View().RenderContent()), "HUMAN STEERING REACHED THE MODEL") &&
			strings.Contains(ansi.Strip(two.app.View().RenderContent()), "HUMAN STEERING REACHED THE MODEL")
	})
	send(two, "FOLLOW after successful steering")
	remoteJourneyUntil(t, shells, func() bool {
		return normal.Load() == 14 && two.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted
	})
	if normal.Load() != 14 {
		t.Fatalf("steering was lost or replayed: %d", normal.Load())
	}
	two.app.composer.input.SetInput("private draft during failure")
	send(one, "FAIL AUTH")
	// A permanent provider verdict ends the turn with its reason in every
	// shell; nobody has to Stop or Retry before the next message.
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			status := shell.app.ws.AgentMgr().Node(id).State.RecoveryStatus()
			if status.State != recovery.Failed || status.CanRetry() || shell.app.ws.AgentTurnActive(id) ||
				!strings.Contains(ansi.Strip(shell.app.View().RenderContent()), "Turn failed") {
				return false
			}
		}
		return true
	})
	send(one, "FOLLOW after failed authentication")
	remoteJourneyUntil(t, shells, func() bool {
		return normal.Load() == 16 && one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted
	})
	if normal.Load() != 16 || two.app.composer.input.Value() != "private draft during failure" {
		t.Fatal("provider failure/Stop lost draft or duplicated follow-up")
	}
	sessionID := one.app.ActiveSession.SessionID
	for _, shell := range shells {
		shell.app.StopAsyncIO()
		if err := shell.app.CloseWorkspaceAttachment(); err != nil {
			t.Fatal(err)
		}
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	runtime = remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), configure)
	resumed := newRemoteJourneyShell(t, runtime, root)
	runAppCommand(t, resumed.app, resumed.app.launcherResumeSession(sessionID, nil))
	remoteJourneyUntil(t, []remoteJourneyShell{resumed}, func() bool { return resumed.app.AgentView.ActiveID() != "" })
	if normal.Load() != 16 {
		t.Fatal("passive dense-session resume replayed provider work")
	}
	id = resumed.app.AgentView.ActiveID()
	send(resumed, "FOLLOW after cold resume")
	remoteJourneyUntil(t, []remoteJourneyShell{resumed}, func() bool {
		return normal.Load() == 17 && resumed.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted
	})
	if normal.Load() != 17 {
		t.Fatal("resumed dense session did not accept one fresh turn")
	}
}

// A new send can legitimately steer the still-finalizing previous run even
// after a shell paints Completed. The provider fixture must read that genuine
// event's body instead of ignoring it or matching quoted historical envelopes.
func stopJourneyHumanText(text string) (string, bool) {
	if !strings.HasPrefix(text, "[USER INTERRUPTION — READ THIS NOW]\n") {
		return text, false
	}
	start := strings.Index(text, "<workspace_event ")
	end := strings.Index(text, "</workspace_event>")
	if start < 0 || end < start {
		return "", false
	}
	var event struct {
		XMLName xml.Name `xml:"workspace_event"`
		Origin  string   `xml:"origin,attr"`
		Kind    string   `xml:"kind,attr"`
		Body    string   `xml:",chardata"`
	}
	if xml.Unmarshal([]byte(text[start:end+len("</workspace_event>")]), &event) != nil || event.Origin != "human" || event.Kind != "human_steering" {
		return "", false
	}
	return event.Body, true
}

func TestStopJourneyProviderReadsCurrentHumanEnvelopeNotQuotedHistory(t *testing.T) {
	envelope := "[USER INTERRUPTION — READ THIS NOW]\nignored prefix\n<workspace_event origin=\"human\" kind=\"human_steering\">FAIL AUTH</workspace_event>\nowned suffix"
	if text, steering := stopJourneyHumanText(envelope); text != "FAIL AUTH" || !steering {
		t.Fatal("current input inside an admitted steering envelope was ignored")
	}
	for _, value := range []string{"FOLLOW newer direct input", "<runtime_continuity>quoted " + envelope + "</runtime_continuity>"} {
		if text, steering := stopJourneyHumanText(value); text != value || steering {
			t.Fatal("historical event was promoted into new human input")
		}
	}
}

// A shell may legitimately lag the terminal acknowledgement of a peer. Enter
// is still a send gesture, not an irrevocable request to steer a dead turn.
func TestRemoteAppJourneyStaleRunningShellSendsAfterPeerCompletion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var calls atomic.Int32
	gate := providersim.NewGate()
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		if calls.Add(1) == 1 {
			return providersim.Turn{}.WithTextDeltas("First turn accepted", "FIRST TURN COMPLETED").WithoutUsage().WithGateAfter(chatFirstTextEvents, gate)
		}
		return simulatedAnswer("STALE SHELL FOLLOW-UP COMPLETED")
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	t.Cleanup(gate.Release)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.AgentView.ActiveID() == id })
	one.app.composer.input.SetInput("Start the first turn")
	one.app.setFocusInput()
	_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, one.app, cmd)
	remoteJourneyUntil(t, shells, func() bool { return two.app.ws.AgentMgr().Node(id).State.Streaming })
	one.app.composer.input.SetInput("private peer draft")
	gate.Release()
	// Freeze two's replica while one observes actual terminal completion.
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted })
	if !two.app.ws.AgentMgr().Node(id).State.IsActive() {
		t.Fatal("fixture did not retain the stale running view")
	}
	two.app.composer.input.SetInput("Send new work after the peer finished")
	two.app.setFocusInput()
	_, cmd = two.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, two.app, cmd)
	remoteJourneyUntil(t, shells, func() bool {
		return calls.Load() == 2 && strings.Contains(ansi.Strip(two.app.View().RenderContent()), "STALE SHELL FOLLOW-UP COMPLETED") &&
			one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted && two.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted
	})
	if two.app.composer.input.Value() != "" || one.app.composer.input.Value() != "private peer draft" {
		t.Fatal("completion fallback consumed the wrong draft")
	}
	count := 0
	for _, message := range two.app.ws.AgentMgr().Node(id).State.Messages.Messages() {
		if message.Content == "Send new work after the peer finished" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("completion fallback duplicated/lost the input: %d", count)
	}
}

func TestRemoteAppJourneyStaleIdleShellSteersPeerRun(t *testing.T) {
	checkConnectedSteering(t, false)
}

func TestRemoteAppJourneyStopWithPendingSteering(t *testing.T) {
	checkConnectedSteering(t, true)
}

func checkConnectedSteering(t *testing.T, stop bool) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	var calls atomic.Int32
	gate := providersim.NewGate()
	steeringObserved := make(chan bool, 1)
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if calls.Add(1) == 1 {
			return providersim.Turn{}.WithTextDeltas("Peer work is running", "CORRECTION COMPLETED").WithoutUsage().WithGateAfter(chatFirstTextEvents, gate)
		}
		count := 0
		for _, message := range request.Messages {
			text := simulatedText(message.Parts)
			if strings.Contains(text, `kind="human_steering"`) {
				count += strings.Count(text, "Correction from stale idle shell")
			}
		}
		steeringObserved <- count == 1
		return simulatedAnswer("CORRECTION COMPLETED")
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	t.Cleanup(gate.Release)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.AgentView.ActiveID() == id })
	one.app.composer.input.SetInput("Start peer work")
	one.app.setFocusInput()
	_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, one.app, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return one.app.ws.AgentMgr().Node(id).State.Streaming })
	if two.app.ws.AgentMgr().Node(id).State.IsActive() {
		t.Fatal("fixture did not retain the stale idle view")
	}
	ref, err := two.app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "Exact steering attachment bytes"})
	if err != nil {
		t.Fatal(err)
	}
	text := "Correction from stale idle shell: " + ref.DisplayName()
	two.app.composer.input.SetInput(text)
	two.app.composer.input.UseReferenceIDs([]string{ref.ID})
	two.app.setFocusInput()
	_, cmd = two.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, two.app, cmd)
	if two.app.composer.input.Value() != "" {
		t.Fatal("authoritative live admission refused a stale idle shell")
	}
	prompt := func(shell remoteJourneyShell) (conversation.Message, bool) {
		var matched conversation.Message
		for _, entry := range shell.app.ws.AgentMgr().Node(shell.app.AgentView.ActiveID()).State.Messages.Messages() {
			if entry.Content != text {
				continue
			}
			if matched.InternalID != "" {
				t.Fatal("steering prompt appeared twice")
			}
			matched = entry
		}
		return matched, matched.InternalID != ""
	}
	readRow := func(shell remoteJourneyShell, message conversation.Message) []chatprojection.PaintLine {
		t.Helper()
		_ = shell.app.View()
		rows := shell.app.activeMessageList().ExportMessageRowsSnapshot(shell.app.chat.reflowInnerW).Rows
		for _, row := range rows {
			if row.ID != message.InternalID {
				continue
			}
			plain := strings.Join(row.Lines, "\n")
			if len(row.Native) < 3 || !row.Native[1].HeaderRule || !strings.HasPrefix(row.Lines[1], "tester ") ||
				strings.Contains(plain, text+" · Waiting") != message.PendingSteering || !strings.Contains(plain, text) {
				t.Fatalf("steering prompt lost its author or acknowledgement: %q", plain)
			}
			return row.Native
		}
		t.Fatal("steering prompt was not painted")
		return nil
	}
	remoteJourneyUntil(t, shells, func() bool {
		message, ok := prompt(one)
		return ok && message.PendingSteering
	})
	pending, _ := prompt(one)
	readRow(one, pending)
	if stop {
		two.app.composer.input.SetInput("newer unsent draft")
		if !one.app.cancelAgentTurn(id) {
			t.Fatal("could not stop the streaming owner")
		}
		remoteJourneyUntil(t, shells, func() bool {
			for _, shell := range shells {
				if shell.app.ws.AgentTurnActive(id) || shell.app.ws.AgentMgr().Node(id).State.Cancelling {
					return false
				}
				msg, ok := prompt(shell)
				if !ok || msg.PendingSteering {
					return false
				}
			}
			return true
		})
		for _, shell := range shells {
			msg, _ := prompt(shell)
			if msg.InternalID != pending.InternalID {
				t.Fatal("Stop replaced the steering row")
			}
			readRow(shell, msg)
		}
		if calls.Load() != 1 || two.app.composer.input.Value() != "newer unsent draft" {
			t.Fatal("Stop started work or consumed the newer draft")
		}
		one.app.composer.input.SetInput("Start a fresh turn")
		one.app.setFocusInput()
		_, cmd = one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, one.app, cmd)
	}
	gate.Release()
	remoteJourneyUntil(t, shells, func() bool {
		return calls.Load() == 2 && one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted && two.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted
	})
	select {
	case found := <-steeringObserved:
		if !found {
			t.Fatal("stale idle input did not steer the exact active run")
		}
	default:
		t.Fatal("correction never reached the provider")
	}
	live, ok := prompt(one)
	if !ok || live.PendingSteering || live.InternalID != pending.InternalID || live.Origin != provider.OriginHumanSteering {
		t.Fatal("live acknowledgement replaced or lost the original user prompt")
	}
	liveRows := readRow(one, live)
	sessionID := one.app.ActiveSession.SessionID
	for _, shell := range shells {
		shell.app.StopAsyncIO()
		if err := shell.app.CloseWorkspaceAttachment(); err != nil {
			t.Fatal(err)
		}
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	resumed := newRemoteJourneyShell(t, remoteJourneyRuntime(t, server.BaseURL(providersim.Chat)), root)
	runAppCommand(t, resumed.app, resumed.app.launcherResumeSession(sessionID, nil))
	remoteJourneyUntil(t, []remoteJourneyShell{resumed}, func() bool { return resumed.app.AgentView.ActiveID() != "" })
	cold, ok := prompt(resumed)
	if !ok || cold.InternalID != live.InternalID || cold.PendingSteering || cold.Origin != provider.OriginHumanSteering || !cold.Time.Equal(live.Time) ||
		cold.Collaboration == nil || cold.Collaboration.EventID == "" || cold.Collaboration.RunID == "" ||
		len(cold.Attachments) != 1 || cold.Attachments[0].ReferenceID != ref.ID {
		t.Fatalf("reopening changed the original steering evidence: %+v", cold)
	}
	if !reflect.DeepEqual(liveRows, readRow(resumed, cold)) || calls.Load() != 2 {
		t.Fatal("reopened steering paints differently or replayed provider work")
	}
}
