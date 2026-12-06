package viewmodel

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/turnloop"
	"crude/internal/providersim"
	"crude/workspace/agentstate"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/types/reasoning"
	"crude/types/recovery"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
)

func TestRecoveryRetryDoesNotOverwriteResumedActivity(t *testing.T) {
	for _, width := range []int{80, 160} {
		for _, initial := range []recovery.State{recovery.Recovering, recovery.NeedsAttention, recovery.Interrupted} {
			t.Run(fmt.Sprintf("%d/%s", width, initial), func(t *testing.T) {
				app := newFullTestApp(t)
				wsOf(app).Logger = stubLogger{}
				app.width, app.height = width, 40
				app.AddOrchestrator("neighbor")
				app.AddOrchestrator("owner")
				app.maybeHydrateComposerDraft()
				const draft = "Keep this next instruction."
				app.composer.input.SetInput(draft)
				emit := func(typ string, data any) {
					_, _ = app.Update(AgentMsg{Type: typ, AgentID: "owner", Data: data})
				}
				status := recovery.Status{
					ID: "incident", AgentID: "owner", Generation: 1, State: initial,
					StartedAt: time.Now(), UpdatedAt: time.Now(), Summary: "Connection unavailable",
				}
				if initial == recovery.Recovering {
					status.RetryAt = time.Now().Add(time.Minute)
				}
				emit("recovery", status)
				app.paintShellFrame()
				if !app.canRetryAgentRecovery("owner") {
					t.Fatal("pending recovery has no retry action")
				}

				// This is the owner's acknowledgement after either an automatic
				// cooldown or an exact Retry now/Continue action. It retains the
				// incident but removes the old deadline while the attempt runs.
				status.State, status.RetryAt = recovery.Recovering, time.Time{}
				status.Summary, status.UpdatedAt = "Retrying unfinished run", time.Now()
				emit("recovery", status)
				app.paintShellFrame()
				if phase := app.ws.AgentActivity("owner").Status.Phase; phase != statuscenter.AgentPreparing {
					t.Fatalf("acknowledged retry still claims cooldown: %s", phase)
				}
				for _, event := range []struct {
					typ   string
					data  any
					phase statuscenter.AgentPhase
					text  string
				}{
					{"phase", map[string]any{"name": "waiting_provider", "provider": "Test Provider", "request_id": "new-request"}, statuscenter.AgentWaiting, "Waiting for Test Provider"},
					{"thinking", reasoning.Delta{Text: "Checking the resumed work", Kind: reasoning.Summary, BlockID: "resumed-thought"}, statuscenter.AgentThinking, "Checking the resumed work"},
					{"stream_token", "Accepted resumed response", statuscenter.AgentResponding, "Receiving response"},
					{"tool_call", map[string]any{"name": "read_async_output", "tool_id": "resumed-tool", "args": `{"handle":"owned-command"}`}, statuscenter.AgentTool, "Running read_async_output"},
				} {
					emit(event.typ, event.data)
					for frame := range 3 {
						// Inventory reconciliation used to overwrite the new
						// request's event-owned phase on the very next tick.
						if frame == 2 {
							app.switchToAgentView("neighbor")
							app.paintShellFrame()
							app.switchToAgentView("owner")
						}
						if frame > 0 {
							_, _ = app.Update(TickMsg(time.Now()))
						}
						app.paintShellFrame()
						snapshot, _ := app.ws.Status().Agent("owner")
						activity := app.ws.AgentActivity("owner")
						if snapshot.Phase != event.phase || activity.Status.Phase != event.phase || snapshot.NeedsAction {
							t.Fatalf("%s frame %d: resumed phase overwritten: snapshot=%+v activity=%+v", event.typ, frame, snapshot, activity.Status)
						}
						line := shellBufferRow(app, app.chat.rect.Y+app.chat.rect.H-1)
						if !strings.Contains(line, event.text) || strings.Contains(line, "Recovering") || strings.Contains(line, "/retry") {
							t.Fatalf("%s frame %d: stale recovery strip: %q", event.typ, frame, line)
						}
						var transcript strings.Builder
						for row := app.chat.rect.Y; row < app.chat.rect.Y+app.chat.rect.H-1; row++ {
							transcript.WriteString(rowText(app, row))
						}
						if strings.Contains(transcript.String(), "Recovering") || strings.Contains(transcript.String(), "(Retry now)") || !strings.Contains(transcript.String(), "Run resumed") {
							t.Fatalf("%s frame %d: stale incident above resumed work: %q", event.typ, frame, transcript.String())
						}
					}
				}
				if app.canRetryAgentRecovery("owner") {
					t.Fatal("active retry attempt still offers another Continue action")
				}
				for _, issue := range app.ws.Status().Issues() {
					if issue.ID == "agent:owner" && issue.ResolvedAt.IsZero() {
						t.Fatalf("acknowledged retry left a live needs-attention issue: %+v", issue)
					}
				}
				if app.composer.input.Value() != draft {
					t.Fatal("recovery consumed the draft")
				}
				status.State, status.UpdatedAt = recovery.Recovered, time.Now()
				emit("recovery", status)
				emit("done", map[string]any{"reason": "completed"})
				_, _ = app.Update(TickMsg(time.Now()))
				app.paintShellFrame()
				if app.ws.AgentActivity("owner").Status.Phase != statuscenter.AgentCompleted {
					t.Fatal("recovery completion did not settle the activity")
				}
			})
		}
	}
}

func TestRecoveryActivityHonorsExplicitStopWhileIncidentIsPending(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("owner")
	_ = app.handleAgentEvent(AgentEventMsg{Type: "recovery", AgentID: "owner", Data: recovery.Status{
		ID: "incident", AgentID: "owner", Generation: 1, State: recovery.Recovering,
		RetryAt: time.Now().Add(time.Minute),
	}})
	app.ws.AgentMgr().Node("owner").State.BeginCancellation()
	app.syncAgentStatusInventory()
	_ = app.handleAgentEvent(AgentEventMsg{Type: "recovery", AgentID: "owner", Data: recovery.Status{
		ID: "incident", AgentID: "owner", Generation: 1, State: recovery.NeedsAttention,
		Summary: "This queued event must not undo Stop", UpdatedAt: time.Now(),
	}})
	snapshot, _ := app.ws.Status().Agent("owner")
	if snapshot.Phase != statuscenter.AgentCancelling || snapshot.NeedsAction {
		t.Fatalf("rejected queued recovery changed live status: %+v", snapshot)
	}
	for _, issue := range app.ws.Status().Issues() {
		if issue.ID == "agent:owner" && issue.ResolvedAt.IsZero() {
			t.Fatalf("rejected queued recovery raised an attention issue: %+v", issue)
		}
	}
	app.paintShellFrame()
	view := app.ws.AgentActivity("owner")
	if view.Status.Phase != statuscenter.AgentCancelling || view.Active {
		t.Fatalf("pending incident hid Stop: %+v", view)
	}
	if got := shellBufferRow(app, app.chat.rect.Y+app.chat.rect.H-1); !strings.Contains(got, "Stopping") || strings.Contains(got, "Recovering") {
		t.Fatalf("Stop still painted recovery: %q", got)
	}
}

type recoveryJourneySender struct {
	events chan AgentMsg
}

func (s *recoveryJourneySender) SendAgentEvent(typ string, data any) {
	s.SendAgentEventWithID(typ, data, "")
}

func (s *recoveryJourneySender) SendAgentEventWithID(typ string, data any, id string) {
	s.events <- AgentMsg{Type: typ, Data: data, AgentID: id}
}

func TestRecoveryRealComposerRetryClickAndAutomaticContinuation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, failure := range []int{http.StatusUnauthorized, http.StatusServiceUnavailable, http.StatusRequestTimeout, http.StatusOK} {
		t.Run(http.StatusText(failure), func(t *testing.T) {
			var requests atomic.Int32
			gate := providersim.NewGate()
			defer gate.Release()
			server := providersim.New(t)
			server.Respond(func(providersim.Request) providersim.Turn {
				if requests.Add(1) != 1 {
					return simulatedAnswer("Accepted resumed response").WithGateAfter(chatFirstTextEvents, gate)
				}
				const interrupted = "stream error: stream disconnected before completion: stream closed before response.completed"
				switch failure {
				case http.StatusOK:
					return simulatedAnswer("Accepted original fragment").WithStreamError(chatFirstTextEvents, providersim.InvalidRequest).WithFaultMessage(interrupted)
				case http.StatusRequestTimeout:
					return providersim.HTTPError(providersim.RequestTimeout).WithFaultMessage(interrupted)
				case http.StatusUnauthorized:
					return providersim.HTTPError(providersim.Auth).WithFaultMessage("provider unavailable for this attempt")
				default:
					return providersim.HTTPError(providersim.Overload).WithFaultMessage("provider unavailable for this attempt")
				}
			})
			app := newFullTestApp(t)
			wsOf(app).Logger = stubLogger{}
			wsOf(app).RootPath, wsOf(app).WorkspaceDir = t.TempDir(), t.TempDir()
			wsOf(app).SessionsByID = make(map[string]*workspace.Session)
			wsOf(app).SessionsByAgent = make(map[string]*workspace.Session)
			wsOf(app).SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
			cfg := testAccountConfig()
			account := cfg.Accounts["test"]
			template := account.Connection
			template.ProviderURL, template.Dialer = server.BaseURL(providersim.Chat), &provider.DialSettings{MaxAttempts: 1}
			account.Connection = template
			cfg.Accounts["test"] = account
			cfg.Agents.Enabled = false
			owner, err := wsOf(app).CreateSession(cfg, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			// CloseAgent releases the orchestrator, not its session's log/database.
			// Join the backend before TempDir's Windows cleanup removes those files.
			defer wsOf(app).CloseAllSessions()
			sender := &recoveryJourneySender{events: make(chan AgentMsg, 512)}
			orch, err := wsOf(app).StartOrchestrator(owner.SessionID, sender)
			if err != nil {
				t.Fatal(err)
			}
			defer app.ws.CloseAgent(orch.ID)
			app.AddOrchestrator(orch.ID)
			app.maybeHydrateComposerDraft()
			app.composer.input.SetInput("Continue this exact task once the connection is restored.")
			_, submit := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			if submit == nil {
				t.Fatal("Enter did not schedule durable admission")
			}
			const draft = "A different instruction that must stay unsent."
			app.composer.input.SetInput(draft)
			app.composer.input.SetCursorFlat(7)
			runAppCommand(t, app, submit)
			waitFor := func(typ string) AgentMsg {
				t.Helper()
				timeout := time.NewTimer(8 * time.Second)
				defer timeout.Stop()
				for {
					select {
					case event := <-sender.events:
						if event.AgentID == "" {
							event.AgentID = orch.ID
						}
						_, _ = app.Update(event)
						if event.Type == typ {
							return event
						}
					case <-timeout.C:
						t.Fatalf("missing owner event %s; requests=%d", typ, requests.Load())
						return AgentMsg{}
					}
				}
			}
			incident := waitFor("recovery").Data.(recovery.Status)
			app.paintShellFrame()
			if failure == http.StatusUnauthorized {
				// A permanent provider verdict ends the turn with its reason (as in
				// Codex and Claude Code); the draft stays and nothing offers Retry.
				if incident.State != recovery.Failed || !strings.Contains(incident.Detail, "401") {
					t.Fatalf("authentication failure did not end the turn with its reason: %+v", incident)
				}
				deadline := time.Now().Add(2 * time.Second)
				for app.ws.AgentActivity(orch.ID).Status.Phase != statuscenter.AgentFailed && time.Now().Before(deadline) {
					select {
					case event := <-sender.events:
						if event.AgentID == "" {
							event.AgentID = orch.ID
						}
						_, _ = app.Update(event)
					case <-time.After(10 * time.Millisecond):
					}
				}
				_, _ = app.Update(TickMsg(time.Now()))
				app.paintShellFrame()
				var transcript strings.Builder
				for row := app.chat.rect.Y; row < app.chat.rect.Y+app.chat.rect.H; row++ {
					transcript.WriteString(rowText(app, row))
					transcript.WriteString("\n")
				}
				painted := transcript.String()
				if !strings.Contains(painted, "Turn failed") || !strings.Contains(painted, "Provider authentication failed") ||
					strings.Contains(painted, "401") || strings.Contains(painted, "Retry now") || strings.Contains(painted, "/retry") {
					t.Fatalf("failed turn was not reported plainly:\n%s", painted)
				}
				if app.canRetryAgentRecovery(orch.ID) || app.composer.input.Value() != draft || app.composer.input.CursorFlat() != 7 || requests.Load() != 1 {
					t.Fatalf("failed turn retried or consumed the draft: retry=%v draft=%q requests=%d", app.canRetryAgentRecovery(orch.ID), app.composer.input.Value(), requests.Load())
				}
				return
			} else if incident.State != recovery.Recovering || incident.RetryAt.IsZero() {
				t.Fatalf("transport exhaustion has no automatic cooldown: %+v", incident)
			} else {
				var transcript strings.Builder
				for row := app.chat.rect.Y; row < app.chat.rect.Y+app.chat.rect.H-1; row++ {
					transcript.WriteString(rowText(app, row))
				}
				if !strings.Contains(transcript.String(), "retry in ") || !strings.Contains(transcript.String(), "(Retry now)") || strings.Contains(transcript.String(), "Needs attention") {
					t.Fatalf("real automatic deadline was not painted: %s", transcript.String())
				}
			}
			waitFor("stream_token")
			_, _ = app.Update(TickMsg(time.Now()))
			app.paintShellFrame()
			snapshot, _ := app.ws.Status().Agent(orch.ID)
			view := app.ws.AgentActivity(orch.ID)
			line := shellBufferRow(app, app.chat.rect.Y+app.chat.rect.H-1)
			if snapshot.Phase != statuscenter.AgentResponding || view.Status.Phase != statuscenter.AgentResponding || !strings.Contains(line, "Receiving response") {
				t.Fatalf("real resumed output still shows recovery: snapshot=%+v activity=%+v strip=%q", snapshot, view.Status, line)
			}
			resumed := false
			for row := app.chat.rect.Y; row < app.chat.rect.Y+app.chat.rect.H-1; row++ {
				text := rowText(app, row)
				resumed = resumed || strings.Contains(text, "Run resumed")
				if strings.Contains(text, "Recovering") || strings.Contains(text, "(Retry now)") {
					t.Fatalf("real owner acknowledgement left a stale recovery row: %q", text)
				}
			}
			if !resumed {
				t.Fatal("real retry lost its retained resumed boundary")
			}
			if app.canRetryAgentRecovery(orch.ID) || app.composer.input.Value() != draft || app.composer.input.CursorFlat() != 7 || requests.Load() != 2 {
				t.Fatalf("retry duplicated work or consumed draft: retry=%v draft=%q requests=%d", app.canRetryAgentRecovery(orch.ID), app.composer.input.Value(), requests.Load())
			}
			gate.Release()
			waitFor("done")
			_, _ = app.Update(TickMsg(time.Now()))
			app.paintShellFrame()
			if view := app.ws.AgentActivity(orch.ID); view.Active || view.Status.Phase != statuscenter.AgentCompleted || view.Recovery.State != recovery.Recovered {
				t.Fatalf("real completion did not settle recovery: %+v", view)
			}
			var transcript strings.Builder
			for row := app.chat.rect.Y; row < app.chat.rect.Y+app.chat.rect.H; row++ {
				transcript.WriteString(rowText(app, row))
				transcript.WriteByte('\n')
			}
			if !strings.Contains(transcript.String(), "Run recovered") || strings.Contains(transcript.String(), "(Retry now)") || strings.Contains(transcript.String(), "retry in") {
				t.Fatalf("settled real recovery retained stale action/countdown: %s", transcript.String())
			}
		})
	}
}

func (s *recoveryJourneySender) SendAgentEventEnvelope(event turnloop.AgentEvent) {
	s.SendAgentEventWithID(event.Type, event.Data, event.AgentID)
}

// Sending a new message is the user's answer to a parked failure: Enter on a
// parked main agent goes to ordinary admission (where the session settles the
// incident), not to a refusal or a note for the stopped run. This test app has
// no session backend, so admission itself reports that the message was not
// sent; the old paths produced different text. A child's parked task still
// belongs to its parent and keeps the draft.
func TestParkedRecoveryEnterSendsNewMessage(t *testing.T) {
	notices := func(app *App) string {
		var text strings.Builder
		for _, record := range app.ws.Status().Notifications(true) {
			text.WriteString(record.Summary)
			text.WriteString(" ")
			text.WriteString(record.Detail)
			text.WriteString("\n")
		}
		return text.String()
	}
	// Without a session backend a needs-attention node reads as a live turn;
	// the session test covers a parked needs-attention owner end to end.
	for _, state := range []recovery.State{recovery.Interrupted} {
		t.Run(string(state), func(t *testing.T) {
			app := newFullTestApp(t)
			app.AddOrchestrator("owner")
			_ = app.handleAgentEvent(AgentEventMsg{Type: "recovery", AgentID: "owner", Data: recovery.Status{
				ID: "incident", AgentID: "owner", Generation: 1, State: state, UpdatedAt: time.Now(),
			}})
			app.composer.input.SetInput("please go on")
			_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			got := notices(app)
			if !strings.Contains(got, "Could not send the message. Open the session before you send a message.") ||
				strings.Contains(got, "Retry now") || strings.Contains(got, "send the note") || app.composer.input.Value() != "please go on" {
				t.Fatalf("Enter did not go to message admission: %q", got)
			}
		})
	}
	t.Run("child", func(t *testing.T) {
		app := newFullTestApp(t)
		app.AddOrchestrator("root")
		app.ws.AgentMgr().AddSubAgent("child", "root", "Child", "model", "researcher", agentstate.New("child", nil, nil))
		app.switchToAgentView("child")
		_ = app.handleAgentEvent(AgentEventMsg{Type: "recovery", AgentID: "child", Data: recovery.Status{
			ID: "incident", AgentID: "child", Generation: 1, State: recovery.Interrupted, UpdatedAt: time.Now(),
		}})
		app.composer.input.SetInput("child draft")
		_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if app.composer.input.Value() != "child draft" || !strings.Contains(notices(app), "Retry now or Stop") {
			t.Fatalf("child send was not refused with its draft kept: draft=%q notices=%q", app.composer.input.Value(), notices(app))
		}
	})
}
