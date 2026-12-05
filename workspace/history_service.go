package workspace

import (
	"context"
	"errors"
	"fmt"

	"crude/workspace/localhistory"

	"crude/agent/session"
)

func (w *Workspace) bindSessionHistory(backend *session.Session) {
	if backend == nil {
		return
	}
	if w.HistoryService == nil {
		openErr := w.localHistoryErr
		enabled := w.EffectiveAppSettings().LocalHistory.EnabledValue()
		backend.SetHistoryHooks(func(context.Context, string, string) error {
			if !enabled {
				return localhistory.ErrDisabled
			}
			if openErr != nil {
				return fmt.Errorf("local history is required but unavailable: %w", openErr)
			}
			return errors.New("local history is required but unavailable")
		}, nil)
		return
	}
	backend.SetHistoryHooks(w.HistoryService.BeginMessage, w.HistoryService.EndMessage)
	backend.SetHistoryContinuationHooks(w.HistoryService.BeginContinuation, w.HistoryService.EndContinuation)
	backend.SetHistoryMutationHook(w.HistoryService.RecordAgentMutation)
	backend.SetBeforeTurnHook(func(_ context.Context, sessionID string) error {
		return w.retryPendingHistoryNotifications(sessionID)
	})
}
