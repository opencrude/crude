package livedoc

import (
	"context"
	"errors"
	"path/filepath"
)

// WithClosedFolders runs a folder operation while holding the document lock.
// The supplied check rejects open or unresolved documents in the given folders.
func (s *Service) WithClosedFolders(ctx context.Context, run func(check func(...string) error) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed || s.stateErr != nil {
		return errors.New("the editor state is unavailable. Reopen the workspace and try again")
	}
	return run(func(paths ...string) error {
		for _, d := range s.docs {
			path := d.snapshot.Path
			if path == "" || len(d.owners) == 0 && !d.snapshot.Dirty && !d.snapshot.Conflict && d.diskIntent == nil && d.relocation == nil {
				continue
			}
			for _, folder := range paths {
				if folder == "" {
					continue
				}
				if rel, err := filepath.Rel(folder, path); err == nil && filepath.IsLocal(rel) {
					return errors.New("save or resolve changes, then close open files in these folders")
				}
			}
		}
		return nil
	})
}
