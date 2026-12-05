package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"crude/workspace/projectstore"

	"crude/types/conversation"
	"crude/workspace/gitrepo"
	"crude/workspace/localhistory"
)

// HistoryMutationGuard returns the guard for this retained document owner, or
// nil when the caller's root has no live document service.
func (s *DocumentService) HistoryMutationGuard() gitrepo.FileMutation {
	if s == nil {
		return nil
	}
	return s.WithHistoryMutation
}

// WithHistoryMutation uses the actual retained document owner. Dirty/conflicted
// documents fail closed rather than discarding accepted unsaved work. Clean
// documents reconcile while edits/saves remain excluded through the disk effect.
func (s *DocumentService) WithHistoryMutation(ctx context.Context, paths []string, run func() error) error {
	s.mu.Lock()
	var changed []string
	defer func() {
		s.mu.Unlock()
		for _, id := range changed {
			s.changed(id)
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed || s.stateErr != nil {
		return errors.New("document authority unavailable")
	}
	for _, d := range s.docs {
		for _, path := range paths {
			if !documentUnder(path, d.snapshot.Path) {
				continue
			}
			// Removing a saved file preserves its clean document as recovery
			// evidence. That removal conflict must not prevent Local History
			// from restoring it. Actual unsaved text and intents stay protected.
			_, diskErr := os.Lstat(d.snapshot.Path)
			missing := os.IsNotExist(diskErr)
			if d.snapshot.Dirty || d.snapshot.Conflict && !missing || d.diskIntent != nil || d.relocation != nil {
				return fmt.Errorf("retained document %s must be saved/reconciled before history mutation", d.snapshot.Path)
			}
			changed = append(changed, d.snapshot.ID)
			break
		}
	}
	err := run()
	for _, id := range changed {
		err = errors.Join(err, s.reconcileLocked(id))
		if d := s.docs[id]; d != nil && d.snapshot.Conflict {
			err = errors.Join(err, errors.New("disk effect requires document reconciliation; do not replay"))
		}
	}
	return err
}

type HistoryRestored struct {
	Result localhistory.RestoreResult
}

func openLocalHistory(projectDir, workspaceDir string) (*localhistory.Store, error) {
	if workspaceDir == "" {
		var err error
		workspaceDir, err = projectstore.Dir(projectDir)
		if err != nil {
			return nil, err
		}
	}
	return localhistory.Open(filepath.Join(workspaceDir, "local-history"), projectDir)
}

func (w *Workspace) CaptureHistory(ctx context.Context, opts localhistory.SnapshotOptions) (localhistory.Manifest, error) {
	if w == nil || w.LocalHistory == nil {
		return localhistory.Manifest{}, errors.New("workspace local history is unavailable")
	}
	return w.LocalHistory.Snapshot(ctx, opts)
}

func (w *Workspace) PreviewHistoryRestore(ctx context.Context, snapshotID string, opts localhistory.SnapshotOptions) (localhistory.RestorePlan, error) {
	if w == nil || w.LocalHistory == nil {
		return localhistory.RestorePlan{}, errors.New("workspace local history is unavailable")
	}
	return w.LocalHistory.PlanRestore(ctx, snapshotID, opts)
}

func (w *Workspace) ApplyHistoryRestore(ctx context.Context, planID string, selected []string) (localhistory.RestoreResult, error) {
	if w == nil || w.LocalHistory == nil {
		return localhistory.RestoreResult{}, errors.New("workspace local history is unavailable")
	}
	if w.historyTurnActive() {
		return localhistory.RestoreResult{}, errors.New("stop active agent turns before restoring workspace history")
	}
	var result localhistory.RestoreResult
	var err error
	if w.HistoryService != nil {
		result, err = w.HistoryService.ApplyRestore(ctx, planID, selected)
	} else {
		result, err = w.LocalHistory.ApplyRestore(ctx, planID, selected)
	}
	if err != nil {
		return localhistory.RestoreResult{}, err
	}
	if w.eventBus != nil {
		w.eventBus.Send(HistoryRestored{Result: result})
	}
	return result, nil
}

func (w *Workspace) ApplyHistoryRestoreChoices(ctx context.Context, planID string, choices []localhistory.RestoreChoice) (localhistory.RestoreResult, error) {
	if w == nil || w.LocalHistory == nil {
		return localhistory.RestoreResult{}, errors.New("workspace local history is unavailable")
	}
	if w.historyTurnActive() {
		return localhistory.RestoreResult{}, errors.New("stop active agent turns before restoring workspace history")
	}
	var result localhistory.RestoreResult
	var err error
	if w.HistoryService != nil {
		result, err = w.HistoryService.ApplyRestoreChoices(ctx, planID, choices)
	} else {
		result, err = w.LocalHistory.ApplyRestoreChoices(ctx, planID, choices)
	}
	if err == nil && w.eventBus != nil {
		w.eventBus.Send(HistoryRestored{Result: result})
	}
	return result, err
}

func (w *Workspace) historyTurnActive() bool {
	for _, frontend := range w.Sessions {
		if frontend != nil && frontend.backend != nil && frontend.backend.HasActiveTurns() {
			return true
		}
	}
	return false
}

func (w *Workspace) AppendHistoryRestoreEvent(result localhistory.RestoreResult) error {
	if w == nil {
		return nil
	}
	frontend := w.SessionsByID[result.SessionID]
	if frontend == nil {
		return fmt.Errorf("workspace history restore owner is unavailable")
	}
	display := fmt.Sprintf("Restored %d file(s) from Local History · safety snapshot %s", len(result.Paths), shortHistory(result.SafetySnapshotID))
	hidden := fmt.Sprintf("<workspace_history_event>\nRestored %d paths to snapshot %s. Restore plan: %s. Safety snapshot: %s.\n</workspace_history_event>", len(result.Paths), result.TargetSnapshotID, result.PlanID, result.SafetySnapshotID)
	status := conversation.Message{InternalID: "history-status-" + result.PlanID, Role: conversation.RoleStatus, Content: display, Time: time.Now(),
		LifecyclePhase: "history_restored", LifecycleOperationID: result.PlanID, HistoryPathCount: len(result.Paths),
		HistoryTargetSnapshot: result.TargetSnapshotID, HistorySafetySnapshot: result.SafetySnapshotID}
	agentState := frontend.AgentState
	childPersisted := false
	if frontend.backend != nil {
		if err := frontend.backend.AppendWorkspaceHistoryEventWithID("history-restore-"+result.PlanID, hidden, status); err != nil {
			return err
		}
		if child, err := frontend.backend.AppendSubAgentHistoryStatus(result.AgentID, status.InternalID, status); err != nil {
			return err
		} else if child {
			childPersisted = true
		}
	}
	if result.AgentID != "" && w.AgentMgr != nil {
		if node := w.AgentMgr.Node(result.AgentID); node != nil && node.State != nil {
			agentState = node.State
		} else if childPersisted {
			agentState = nil
		}
	}
	if agentState != nil && agentState.Messages != nil {
		statusID := status.InternalID
		found := false
		for _, message := range agentState.Messages.Messages() {
			if message.InternalID == statusID {
				found = true
				break
			}
		}
		if !found {
			agentState.Messages.AppendMessage(status)
		}
	}
	if w.HistoryService != nil {
		if err := w.HistoryService.MarkRestoreNotified(result.PlanID); err != nil {
			return err
		}
	}
	return nil
}

// deliverPendingHistoryNotifications installs the restore notifications the
// session lifecycle worker read. It runs on the serialized workspace owner, so
// it never queries the Local History store itself: retention can hold the
// store's only connection for seconds.
func (w *Workspace) deliverPendingHistoryNotifications(sessionID string, pending []localhistory.RestoreResult, readErr error) {
	err := readErr
	if err == nil {
		err = w.appendHistoryRestoreEvents(pending)
	}
	if err != nil {
		w.Logger.Warn("HISTORY", "notification_delivery_failed", "session_id", sessionID, "error", err.Error())
	}
}

func (w *Workspace) retryPendingHistoryNotifications(sessionID string) error {
	if w == nil || w.HistoryService == nil || sessionID == "" {
		return nil
	}
	results, err := w.HistoryService.PendingRestoreNotifications(sessionID)
	if err != nil {
		return err
	}
	return w.appendHistoryRestoreEvents(results)
}

func (w *Workspace) appendHistoryRestoreEvents(results []localhistory.RestoreResult) error {
	for _, result := range results {
		if err := w.AppendHistoryRestoreEvent(result); err != nil {
			return fmt.Errorf("deliver restore notification %s: %w", result.PlanID, err)
		}
	}
	return nil
}

func shortHistory(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
