package livedoc

import (
	"context"
	"errors"
	"fmt"
	"os"

	"crude/workspace/gitrepo"
)

// HistoryMutationGuard returns the guard for this retained document owner, or
// nil when the caller's root has no live document service.
func (s *Service) HistoryMutationGuard() gitrepo.FileMutation {
	if s == nil {
		return nil
	}
	return s.WithHistoryMutation
}

// WithHistoryMutation uses the actual retained document owner. Dirty/conflicted
// documents fail closed rather than discarding accepted unsaved work. Clean
// documents reconcile while edits/saves remain excluded through the disk effect.
func (s *Service) WithHistoryMutation(ctx context.Context, paths []string, run func() error) error {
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
			if !PathUnder(path, d.snapshot.Path) {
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
