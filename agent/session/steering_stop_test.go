package session

import (
	"context"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/tools"
)

// Stop can beat the inbox reader or interrupt a write after reservation. The
// note must be kept once under its original identity, without another turn.
func TestStoppedSteeringCannotWakeAnotherRun(t *testing.T) {
	for _, stage := range []string{"before_reservation", "first_write_failed", "write_failed", "receipt_failed", "mark_failed", "buffered"} {
		t.Run(stage, func(t *testing.T) {
			s, store, agent, peer := collaborationContractFixture(t)
			s.runtimeProfile = NewRuntimeProfile(testConfig())
			s.turnNumber = 1
			root := NewOrchestrator(agent.ID, s)
			root.RuntimeEpoch = agent.RuntimeEpoch
			sender := newMockEventSender()
			start := func() collaboration.Run {
				run, err := store.StartRun(t.Context(), collaboration.StartRunRequest{AgentID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch, Origin: collaboration.OriginHuman})
				if err != nil {
					t.Fatal(err)
				}
				return run
			}
			run := start()
			notes := []string{"use tui s", "hot"}
			for _, text := range notes {
				_, err := store.Publish(t.Context(), collaboration.PublishRequest{SenderID: "human", Origin: collaboration.OriginHuman, Kind: collaboration.EventHumanSteering, RecipientIDs: []string{agent.ID}, RunID: run.ID, Body: text, IdempotencyKey: text, References: []collaboration.Reference{{Kind: "history_message", ID: text}}})
				if err != nil {
					t.Fatal(err)
				}
			}
			if stage != "before_reservation" {
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				ch, done, flush := s.humanSteeringMessages(ctx, s.db, s.sessionID, agent.ID, run.ID, agent.RuntimeEpoch, "test-model", sender)
				if err := flush(t.Context()); err != nil || len(ch) != len(notes) {
					t.Fatalf("reserved %d notes: %v", len(ch), err)
				}
				switch stage {
				case "first_write_failed":
					if _, err := s.db.Exec(`CREATE TRIGGER reject_steering BEFORE INSERT ON immutable_message_identities WHEN NEW.internal_id='use tui s' BEGIN SELECT RAISE(ABORT,'first write failed'); END`); err != nil {
						t.Fatal(err)
					}
				case "write_failed":
					if _, err := s.db.Exec(`CREATE TRIGGER reject_steering BEFORE INSERT ON immutable_message_identities WHEN NEW.internal_id='hot' BEGIN SELECT RAISE(ABORT,'write failed'); END`); err != nil {
						t.Fatal(err)
					}
				case "mark_failed":
					if _, err := s.db.Exec(`CREATE TRIGGER reject_steering BEFORE UPDATE ON collaboration_admissions WHEN NEW.published_at<>0 BEGIN SELECT RAISE(ABORT,'mark failed'); END`); err != nil {
						t.Fatal(err)
					}
				case "receipt_failed":
					if _, err := s.db.Exec(`CREATE TRIGGER reject_steering BEFORE UPDATE ON collaboration_deliveries WHEN NEW.state='admitted' BEGIN SELECT RAISE(ABORT,'receipt failed'); END`); err != nil {
						t.Fatal(err)
					}
				}
				stop()
				<-done
			}
			if _, err := store.FinishRun(t.Context(), collaboration.FinishRunRequest{AgentID: agent.ID, RunID: run.ID, RuntimeEpoch: agent.RuntimeEpoch, ExpectedVersion: run.Version, State: collaboration.RunCancelled}); err != nil {
				t.Fatal(err)
			}
			if stage == "receipt_failed" || stage == "first_write_failed" || stage == "write_failed" || stage == "mark_failed" {
				root.fenceStoppedInbox(0)
				if err := s.admitPassiveCollaboration(root, sender); err == nil || root.passiveThrough.Load() == 0 {
					t.Fatal("lost the retry boundary during a storage failure")
				}
				if _, err := s.db.Exec(`DROP TRIGGER reject_steering`); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				root.fenceStoppedInbox(0)
				if err := s.admitPassiveCollaboration(root, sender); err != nil {
					t.Fatal(err)
				}
			}
			later := start()
			ctx := context.WithValue(t.Context(), tools.ExecutionIdentityKey{}, tools.ExecutionIdentity{AgentID: agent.ID, RunID: later.ID})
			for range 2 {
				got, err := s.waitForCollaborationDuration(ctx, store, nil, 25*time.Millisecond)
				if err != nil || got.Status != "timeout_no_match" {
					t.Errorf("later wait: %s: %v", got.Status, err)
				}
			}
			fresh, err := store.Publish(t.Context(), collaboration.PublishRequest{SenderID: peer.ID, Origin: collaboration.OriginPeer, Kind: collaboration.EventPeerNote, RecipientIDs: []string{agent.ID}, Body: "new work", IdempotencyKey: "fresh"})
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.waitForCollaborationDuration(ctx, store, nil, time.Second)
			if err != nil || got.Event == nil || got.Event.ID != fresh.Event.ID {
				t.Errorf("old note masked the next delivery: %v", err)
			}
			rows, err := sessiondb.LoadMessagesWithMeta(s.db)
			if err != nil || len(rows) != 2 {
				t.Fatalf("chat has %d notes, expected 2: %v", len(rows), err)
			}
			state, _, err := sessiondb.LoadContextState(s.db, s.sessionID, s.sessionID)
			if err != nil {
				t.Fatal(err)
			}
			var human []provider.ChatMessage
			for _, m := range state.Messages {
				if m.EffectiveOrigin() == provider.OriginHumanSteering {
					human = append(human, m)
				}
			}
			if len(human) != 2 {
				t.Fatalf("context has %d steering notes, expected 2", len(human))
			}
			for i, text := range notes {
				msg := human[i]
				if msg.InternalID != text || msg.EffectiveOrigin() != provider.OriginHumanSteering || msg.Collaboration == nil || msg.Collaboration.RunID != run.ID || rows[i].Msg.InternalID != text {
					t.Errorf("note %d lost identity or order: %s", i, msg.InternalID)
				}
				evt := waitEvent(t, sender, "collaboration_delivery_admitted")
				if evt.agentID != agent.ID || evt.data.(map[string]any)["history_message_id"] != text {
					t.Errorf("waiting row not settled in order: %+v", evt)
				}
			}
			if len(sender.ch) != 0 {
				t.Errorf("duplicate notifications: %d", len(sender.ch))
			}
		})
	}
}

// A fresh human turn can be reserved while a failed passive receipt is
// waiting for storage. Old steering must not win the first page of a wait.
func TestWaitSkipsOtherRunsSteeringBeforeThePageLimit(t *testing.T) {
	s, store, agent, _ := collaborationContractFixture(t)
	start := func(id string) collaboration.Run {
		run, err := store.StartRun(t.Context(), collaboration.StartRunRequest{ID: id, AgentID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch, Origin: collaboration.OriginHuman})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	note := func(run collaboration.Run) string {
		res, err := store.Publish(t.Context(), collaboration.PublishRequest{SenderID: "human", Origin: collaboration.OriginHuman, Kind: collaboration.EventHumanSteering, RecipientIDs: []string{agent.ID}, RunID: run.ID, Body: "same", IdempotencyKey: run.ID})
		if err != nil {
			t.Fatal(err)
		}
		return res.Event.ID
	}
	old := start("old-run")
	note(old)
	if _, err := store.FinishRun(t.Context(), collaboration.FinishRunRequest{AgentID: agent.ID, RunID: old.ID, RuntimeEpoch: agent.RuntimeEpoch, ExpectedVersion: old.Version, State: collaboration.RunCancelled}); err != nil {
		t.Fatal(err)
	}
	current := start("new-run")
	ctx := context.WithValue(t.Context(), tools.ExecutionIdentityKey{}, tools.ExecutionIdentity{AgentID: agent.ID, RunID: current.ID})
	wake := s.humanInputWake(ctx, agent.ID)
	select {
	case <-wake:
		t.Fatal("a cancelled run promoted the next command")
	case <-time.After(humanInputGrace + 100*time.Millisecond):
	}
	want := note(current)
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("current steering did not wake the command")
	}
	got, err := s.waitForCollaborationDuration(ctx, store, nil, time.Second)
	if err != nil || got.Event == nil || got.Event.ID != want {
		t.Fatalf("current note hidden by a different run: %+v %v", got.Event, err)
	}
	page, err := store.Page(t.Context(), collaboration.PageQuery{RecipientID: agent.ID, Unadmitted: true})
	if err != nil || len(page.Events) != 2 {
		t.Fatalf("a wait consumed an obligation: %v", err)
	}
}

func TestPassiveSteeringTakeoverKeepsRecoveryAndChildOwnership(t *testing.T) {
	for _, child := range []bool{false, true} {
		name := "root"
		if child {
			name = "child"
		}
		t.Run(name, func(t *testing.T) {
			s, store, agent, other := collaborationContractFixture(t)
			s.runtimeProfile = NewRuntimeProfile(testConfig())
			s.turnNumber = 1
			ctx := t.Context()
			db, contextID := s.db, s.sessionID
			if child {
				agent = other
				db = sessiondb.OpenAndMigrateAt(t.TempDir())
				t.Cleanup(func() { _ = db.Close() })
				if err := sessiondb.CreateSessionRow(db, agent.SessionID); err != nil {
					t.Fatal(err)
				}
				contextID = agent.ID
			}
			run, err := store.StartRun(ctx, collaboration.StartRunRequest{AgentID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch, Origin: collaboration.OriginHuman})
			if err != nil {
				t.Fatal(err)
			}
			result, err := store.Publish(ctx, collaboration.PublishRequest{SenderID: "human", Origin: collaboration.OriginHuman, Kind: collaboration.EventHumanSteering, RecipientIDs: []string{agent.ID}, RunID: run.ID, IdempotencyKey: "orphan", Body: "keep this note"})
			if err != nil {
				t.Fatal(err)
			}
			if unsettled, err := store.HasUnsettledAdmission(ctx, agent.ID); err != nil || !unsettled {
				t.Fatalf("missed pending input before reservation: %v", err)
			}
			if batch, err := store.ReservePending(ctx, collaboration.ReserveRequest{RecipientID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch}); err != nil || len(batch) != 1 {
				t.Fatalf("reservation: %v %v", batch, err)
			}
			if err := store.DetachAgent(ctx, agent.ID, "contract-owner", agent.RuntimeEpoch); err != nil {
				t.Fatal(err)
			}
			next, err := store.RegisterAgent(ctx, collaboration.AgentRegistration{ID: agent.ID, ParentID: agent.ParentID, SessionID: agent.SessionID, Name: agent.Name, Category: agent.Category, OwnerInstance: "cold-owner"})
			if err != nil || next.RuntimeEpoch == agent.RuntimeEpoch {
				t.Fatalf("takeover failed: %v", err)
			}
			sender := newMockEventSender()
			root := NewOrchestrator(agent.ID, s)
			root.RuntimeEpoch = next.RuntimeEpoch
			if !child {
				s.pendingRecoveries = map[string]sessiondb.RecoveryCheckpoint{agent.ID: {}}
				root.fenceStoppedInbox(0)
				if err := s.admitPassiveCollaboration(root, sender); err != nil {
					t.Fatal(err)
				}
				if len(sender.ch) != 0 {
					t.Fatal("passive takeover stole an unfinished recovery")
				}
				delete(s.pendingRecoveries, agent.ID)
			}
			for range 2 {
				if child {
					err = s.drainChildSteering(store, db, agent.SessionID, agent.ID, next.RuntimeEpoch, sender)
				} else {
					root.fenceStoppedInbox(0)
					err = s.admitPassiveCollaboration(root, sender)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			state, found, err := sessiondb.LoadContextState(db, agent.SessionID, contextID)
			if err != nil || !found || len(state.Messages) == 0 || state.Messages[0].InternalID != result.Event.ID || state.Messages[0].Collaboration.RunID != run.ID || len(sender.ch) != 1 {
				t.Fatalf("takeover lost or repeated the note: %v messages=%d receipts=%d", err, len(state.Messages), len(sender.ch))
			}
			if child && len(s.activeContext) != 0 {
				t.Fatal("child evidence entered the parent's conversation")
			}
			if unsettled, err := store.HasUnsettledAdmission(ctx, agent.ID); err != nil || unsettled {
				t.Fatalf("takeover did not settle the delivery: %v", err)
			}
		})
	}
}
