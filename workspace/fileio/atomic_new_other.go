//go:build !linux && !darwin && !windows

package fileio

import (
	"fmt"
	"os"
)

// Linking a staged regular file creates the destination without replacing a
// later writer. If unlinking the stage fails, the destination still committed.
func moveFileNoReplace(from, to string) error {
	if err := os.Link(from, to); err != nil {
		return err
	}
	if err := os.Remove(from); err != nil {
		return committedWriteError{err: fmt.Errorf("remove published stage %s: %w", from, err)}
	}
	return nil
}
