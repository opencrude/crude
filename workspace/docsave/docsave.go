// Package docsave owns save deadlines and checked byte commits, never live editor text.
package docsave

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"crude/workspace/fileio"
)

// ErrConflict means the expected disk state changed.
var ErrConflict = errors.New("document changed on disk")

// Request is an immutable buffer snapshot submitted to the one
// workspace disk authority.
type Request struct {
	BufferID      string
	Path          string
	Data          []byte
	Revision      uint64
	ExpectedHash  [sha256.Size]byte
	ExpectedExist bool
	Reason        Reason
}

// Reason distinguishes explicit and automatic saves.
type Reason string

// Save reasons describe the gesture or deadline that initiated the write.
const (
	Manual     Reason = "manual"
	Recreate   Reason = "recreate"
	AfterDelay Reason = "after_delay"
	FocusOut   Reason = "focus_out"
)

// Explicit reports a save requested by the user, never a timer or focus change.
func (r Reason) Explicit() bool { return r == Manual || r == Recreate }

// Result is the checked disk outcome, including uncertain commits.
type Result struct {
	Request   Request
	DiskHash  [sha256.Size]byte
	Unchanged bool
	Committed bool
	Err       error
}

// Service owns checked disk writes and borrows no live editor text.
type Service struct {
	*Scheduler
	mu     sync.Mutex
	closed bool
	active map[*Request]context.CancelFunc
	writes sync.WaitGroup
	slots  chan struct{}
}

// New creates an idle autosave and disk owner.
func New() *Service {
	return &Service{Scheduler: NewScheduler(nil), active: make(map[*Request]context.CancelFunc), slots: make(chan struct{}, 4)}
}

// Close cancels pending deadlines and joins in-flight disk commits.
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.Scheduler.Close()
	s.mu.Lock()
	s.closed = true
	for _, cancel := range s.active {
		cancel()
	}
	s.mu.Unlock()
	s.writes.Wait()
}

// Save commits the immutable snapshot if its disk preconditions still hold.
func (s *Service) Save(ctx context.Context, request Request) Result {
	result := Result{Request: request}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		result.Err = context.Canceled
		return result
	}
	ctx, cancel := context.WithCancel(ctx)
	s.active[&request] = cancel
	s.writes.Add(1)
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.active, &request)
		s.mu.Unlock()
		s.writes.Done()
	}()
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		result.Err = ctx.Err()
		return result
	}
	if request.Path == "" {
		result.Err = fmt.Errorf("save document: empty path")
		return result
	}
	path, err := filepath.Abs(request.Path)
	if err != nil {
		result.Err = fmt.Errorf("save document: resolve path: %w", err)
		return result
	}
	request.Path = path
	result.Request.Path = path
	parent := filepath.Dir(path)
	if err := fileio.CheckDirectoryNoSymlinks(parent); err != nil {
		result.Err = fmt.Errorf("save document: parent must be an existing non-symlink directory")
		return result
	}
	parentInfo, err := os.Stat(parent)
	if err != nil {
		result.Err = err
		return result
	}
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		result.Err = err
		return result
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		result.Err = err
		return result
	}

	current, mode, exists, err := readDocument(path)
	if err != nil {
		result.Err = err
		return result
	}
	if exists != request.ExpectedExist || exists && (request.Reason == Recreate || sha256.Sum256(current) != request.ExpectedHash) {
		result.Err = ErrConflict
		return result
	}
	if !exists && !request.Reason.Explicit() {
		result.Err = fmt.Errorf("automatic save requires an existing file")
		return result
	}
	if exists && bytes.Equal(current, request.Data) {
		result.DiskHash = sha256.Sum256(current)
		result.Unchanged = true
		return result
	}
	// The save the user approved goes straight to the helper.
	permit, _ := ctx.Value(permissionKey{}).(*permission)
	if permit != nil && permit.digest != "" {
		return permit.commit(ctx, request)
	}
	write := fileio.WriteAtomicChecked
	if !request.ExpectedExist {
		write = fileio.WriteAtomicNewChecked
	}
	if err := write(path, request.Data, mode, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fileio.CheckDirectoryNoSymlinks(parent); err != nil {
			return ErrConflict
		}
		parentNow, err := os.Stat(parent)
		if err != nil || !os.SameFile(parentInfo, parentNow) {
			return ErrConflict
		}
		latest, latestMode, latestExists, err := readDocument(path)
		if err != nil {
			return err
		}
		if latestExists != request.ExpectedExist || latestExists && (sha256.Sum256(latest) != request.ExpectedHash || latestMode != mode) {
			return ErrConflict
		}
		return nil
	}); err != nil {
		if fileio.WriteCommitted(err) {
			result.DiskHash = sha256.Sum256(request.Data)
			result.Committed = true
		} else if request.Reason.Explicit() && errors.Is(err, os.ErrPermission) {
			// Approved access in this window serves the refused save, as a
			// sudo timestamp does. Without it, a refused publication is safe
			// to offer for one explicit retry. Read failures, conflicts and
			// uncertain commits are not.
			if permit != nil {
				return permit.commit(ctx, request)
			}
			err = &PermissionError{Digest: requestDigest(request), cause: err}
		}
		if errors.Is(err, os.ErrExist) {
			err = ErrConflict
		}
		result.Err = err
		return result
	}
	newHash := sha256.Sum256(request.Data)
	result.DiskHash, result.Committed = newHash, true
	committed, committedMode, exists, err := readDocument(path)
	if err != nil || !exists || sha256.Sum256(committed) != newHash || committedMode != mode {
		if err != nil {
			result.Err = err
		} else {
			result.Err = ErrConflict
		}
		return result
	}
	return result
}

func readDocument(path string) ([]byte, os.FileMode, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fileio.MutationFileMode(0o644), false, nil
	}
	if err != nil {
		return nil, 0, false, fmt.Errorf("save document: stat: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, 0, true, fmt.Errorf("save document: %s is not a regular file", path)
	}
	if info.Mode().Perm()&0o222 == 0 {
		return nil, 0, true, fmt.Errorf("save document: %w", os.ErrPermission)
	}
	data, err := fileio.ReadFileSharedDelete(path)
	if err != nil {
		return nil, 0, true, fmt.Errorf("save document: read: %w", err)
	}
	return data, info.Mode().Perm(), true, nil
}
