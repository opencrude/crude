package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/sessiondb"
)

func collaborationAdmissionReceipts(db *sql.DB, sessionID, agentID string) ([]sessiondb.CollaborationAdmission, []collaboration.AdmissionReceipt, error) {
	pending, err := sessiondb.PendingCollaborationAdmissions(db, agentID)
	if err != nil {
		return nil, nil, fmt.Errorf("load durable collaboration receipts: %w", err)
	}
	receipts := make([]collaboration.AdmissionReceipt, 0, len(pending))
	for _, admission := range pending {
		if admission.AgentID != agentID || admission.SessionID != sessionID {
			return nil, nil, errors.New("collaboration receipt has a foreign owner")
		}
		receipts = append(receipts, collaboration.AdmissionReceipt{
			DeliveryID: admission.DeliveryID, EventID: admission.EventID,
			RuntimeEpoch: admission.RuntimeEpoch, DeliveryVersion: admission.DeliveryVersion,
			ContextCommitID: admission.ContextCommitID,
		})
	}
	return pending, receipts, nil
}

// Recovered children are review surfaces, not executable jobs. Acquiring their
// exact locks lets the workspace settle orphaned state without starting a model.
func (s *Session) recoverChildCollaborators(ctx context.Context, parentID string) error {
	runner := s.SubAgentRunner()
	store := s.CollaborationStore()
	if runner == nil || store == nil {
		return nil
	}
	for _, child := range runner.Manager().CompletedResults() {
		existing, err := store.Agent(ctx, string(child.AgentID))
		if errors.Is(err, collaboration.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if existing.ParentID != parentID {
			return errors.New("recovered child belongs to another parent")
		}
		unsettled, err := store.HasUnsettledAdmission(ctx, existing.ID)
		if err != nil {
			return err
		}
		if existing.CurrentRunID == "" && !unsettled {
			continue
		}
		path := s.completedSubAgentDBPath(child.SessionID)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("child recovery requires the existing regular evidence database %q: %v", path, err)
		}
		db, err := sessiondb.OpenAndMigrate(path)
		if err != nil {
			return fmt.Errorf("open child recovery evidence: %w", err)
		}
		pending, receipts, err := collaborationAdmissionReceipts(db, child.SessionID, string(child.AgentID))
		if err == nil {
			var registered collaboration.Agent
			registered, err = store.RegisterAgent(ctx, collaboration.AgentRegistration{
				ID: existing.ID, Name: existing.Name, SessionID: existing.SessionID,
				ParentID: existing.ParentID, Category: existing.Category, State: existing.State,
				OwnerInstance: s.collaborationInstance, Admissions: receipts,
			})
			if err == nil {
				for _, admission := range pending {
					if err = sessiondb.MarkCollaborationAdmissionPublished(db, admission.DeliveryID, admission.ContextCommitID); err != nil {
						break
					}
				}
				if err == nil && registered.State == collaboration.AgentAvailable {
					var parked bool
					_, parked, err = sessiondb.LoadRecoveryCheckpoint(db, child.SessionID, existing.ID)
					if err == nil && !parked {
						err = s.drainChildSteering(store, db, child.SessionID, existing.ID, registered.RuntimeEpoch, nil)
					}
				}
				detachErr := store.DetachAgent(ctx, existing.ID, s.collaborationInstance, registered.RuntimeEpoch)
				if err == nil {
					err = detachErr
				}
			}
		}
		closeErr := db.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func (o *Orchestrator) fenceStoppedInbox(generation uint64) {
	// Children publish before leaving the active set. Snapshot before taking
	// the journal cut: an outcome racing Stop must land on at least one side.
	// Bound the set to still-live attempts, not the lifetime of the session.
	if runner := o.subAgentRunner(); runner != nil {
		active := runner.Manager().ActiveHandles()
		o.turnMu.Lock()
		stopped := make(map[string]string)
		for _, child := range active {
			runID, _ := child.RunIdentity()
			id := string(child.Spec.ID)
			if runID != "" && string(child.Spec.ParentID) == o.ID &&
				(child.Spec.ParentTurn == generation || o.stoppedChildren[runID] == id) {
				stopped[runID] = id
			}
		}
		o.stoppedChildren = stopped
		o.turnMu.Unlock()
	}
	if store := o.session.CollaborationStore(); store != nil {
		sequence, err := store.LatestSequence(context.Background())
		if err != nil {
			o.passiveThrough.Store(-1)
			if o.session.logger != nil {
				o.session.logger.Warn("COLLAB", "stop_boundary_deferred", "agent_id", o.ID, "error", err.Error())
			}
			return
		}
		o.passiveThrough.Store(sequence)
	}
}

// stoppedOutcome recognizes only work owned by a stopped attempt. A later
// command can reuse the same handle, and a child can start another run.
func (o *Orchestrator) stoppedOutcome(event collaboration.Event) (bool, error) {
	if event.RunID == "" {
		return false, nil
	}
	switch event.Kind {
	case collaboration.EventCommandOutcome:
		if event.SenderID == o.ID && event.Origin == collaboration.OriginRuntime {
			run, err := o.session.CollaborationStore().Run(context.Background(), event.RunID)
			// A parked attempt remains interrupted even after its incident is
			// stopped. An unknown owner is evidence, not a reason to run or
			// to retry a missing identity ahead of all later input forever.
			if errors.Is(err, collaboration.ErrNotFound) {
				return true, nil
			}
			return run.AgentID != o.ID || run.State == collaboration.RunCancelled || run.State == collaboration.RunInterrupted, err
		}
	case collaboration.EventRunOutcome, collaboration.EventReportPublished:
		o.turnMu.Lock()
		defer o.turnMu.Unlock()
		return o.stoppedChildren[event.RunID] == event.SenderID, nil
	}
	return false, nil
}

func (s *Session) admitPassiveCollaboration(o *Orchestrator, sender EventSender) error {
	release, available := s.beginIdleWork()
	if !available {
		return errors.New("session is reserved for core shutdown")
	}
	defer release()
	// A fresh user send can reserve the next slot before the idle poll. Both
	// workers must finish the same prefix before publishing the next input.
	o.passiveMu.Lock()
	defer o.passiveMu.Unlock()
	through := o.passiveThrough.Load()
	if through == 0 {
		return nil
	}
	store := s.CollaborationStore()
	if store == nil {
		return errors.New("passive collaboration runtime is unavailable")
	}
	if through < 0 {
		sequence, err := store.LatestSequence(context.Background())
		if err != nil {
			return err
		}
		if !o.passiveThrough.CompareAndSwap(through, sequence) || sequence == 0 {
			return nil
		}
		through = sequence
	}
	request := collaboration.ReserveRequest{RecipientID: o.ID, RuntimeEpoch: o.RuntimeEpoch, ThroughSequence: through, Limit: 20}
	s.recoveryMu.Lock()
	_, parked := s.pendingRecoveries[o.ID]
	s.recoveryMu.Unlock()
	if parked {
		// Continue still owns unfinished attachment preparation.
		request.ExcludeKinds = []collaboration.EventKind{collaboration.EventHumanSteering}
	}
	if err := s.drainPassiveInbox(store, s.db, s.sessionID, request, sender, o); err != nil {
		return err
	}
	o.passiveThrough.CompareAndSwap(through, 0)
	return nil
}

// A child has no idle turn loop. Its terminal publisher (or exclusive cold
// recovery owner) settles steering only, in the child's own database.
func (s *Session) drainChildSteering(store *collaboration.Store, db *sql.DB, sessionID, agentID string, epoch uint64, sender EventSender) error {
	through, err := store.LatestSequence(context.Background())
	if err != nil || through == 0 {
		return err
	}
	return s.drainPassiveInbox(store, db, sessionID, collaboration.ReserveRequest{RecipientID: agentID, RuntimeEpoch: epoch, ThroughSequence: through, OnlyKinds: []collaboration.EventKind{collaboration.EventHumanSteering}, Limit: 1}, sender, nil)
}

func (s *Session) drainPassiveInbox(store *collaboration.Store, db *sql.DB, sessionID string, request collaboration.ReserveRequest, sender EventSender, root *Orchestrator) error {
	for {
		// Retry a committed receipt alone. Only an uncommitted reservation may
		// be prepared again, with its original event, version and history ID.
		if err := s.reconcileCollaborationAdmissions(db, request.RecipientID); err != nil {
			return err
		}
		deliveries, err := store.ReservePassive(context.Background(), request)
		if err != nil || len(deliveries) == 0 {
			return err
		}
		if deliveries[0].Event.Kind == collaboration.EventHumanSteering {
			_, preserve := s.newHumanSteeringRuntimeMessage(store, db, sessionID, request.RecipientID, "", request.RuntimeEpoch, "", sender, deliveries[0])
			if err := preserve("target run ended before admission"); err != nil {
				return err
			}
		} else if err := s.commitPassiveDeliveries(root, sender, deliveries); err != nil {
			return err
		}
	}
}

func (s *Session) commitPassiveDeliveries(o *Orchestrator, sender EventSender, deliveries []collaboration.PendingDelivery) error {
	s.msgsMu.Lock()
	revision := s.contextRevision
	s.msgsMu.Unlock()
	// Only this admission suffix belongs here. Including current context lets
	// an audit history reference select an unrelated immutable human message.
	messages := make([]provider.ChatMessage, 0, len(deliveries))
	for _, delivery := range deliveries {
		messages = append(messages, collaborationMessage(delivery))
	}
	if _, err := s.commitCollaborationAdmissions(s.db, s.sessionID, s.sessionID, o.ID, "", o.RuntimeEpoch, revision, collaborationDeltas(deliveries, messages, o.ID), deliveries); err != nil {
		s.releaseCollaborationReservations(o.ID, o.RuntimeEpoch, deliveries, "passive admission failed")
		return err
	}
	for _, delivery := range deliveries {
		sender.SendAgentEventWithID("collaboration_message", delivery.Event, o.ID)
	}
	return nil
}
