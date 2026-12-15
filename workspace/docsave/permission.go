package docsave

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"crude/internal/elevation"
	"crude/workspace/document"
	"crude/workspace/fileio"
)

// PermissionError identifies the exact uncommitted manual save the OS denied.
type PermissionError struct {
	Digest string
	cause  error
}

func (e *PermissionError) Error() string { return e.cause.Error() }
func (e *PermissionError) Unwrap() error { return e.cause }

// ErrUncertain keeps the durable disk intent when the helper loses its reply.
var ErrUncertain = errors.New("check the file before saving again")

const helperFlag = "--crude-save-once"

type permissionKey struct{}
type permission struct {
	net.Conn
	digest string
}

func requestDigest(r Request) string {
	data, err := r.MarshalMsg(nil)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func validDigest(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// Do not stack system prompts from different windows on the same core.
var promptSlot = make(chan struct{}, 1)

// Authorize waits for the OS prompt before taking any document or mutation
// locks. The capability is local to this call; it is not a saved preference.
func Authorize(ctx context.Context, digest string) (context.Context, func(), error) {
	if !validDigest(digest) || elevation.Elevated() {
		return ctx, nil, errors.New("cannot request administrator access")
	}
	select {
	case promptSlot <- struct{}{}:
		defer func() { <-promptSlot }()
	case <-ctx.Done():
		return ctx, nil, ctx.Err()
	}
	exe, err := os.Executable()
	if err != nil {
		return ctx, nil, err
	}
	l, cleanup, err := permissionListener()
	if err != nil {
		return ctx, nil, err
	}
	defer cleanup()
	wait, cancel := context.WithTimeout(ctx, 90*time.Second)
	stop := context.AfterFunc(wait, func() { _ = l.Close() })
	// The OS launch does not return until the user accepts or declines.
	// No document bytes or filenames are passed on a command line.
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := launchHelper(wait, exe, l.Addr().String(), digest)
		if err != nil {
			_ = l.Close()
		}
	}()
	conn, err := l.Accept()
	stop()
	closeHelper := func() {
		if conn != nil {
			_ = conn.Close()
		}
		cancel()
		<-done
	}
	if err != nil || wait.Err() != nil {
		closeHelper()
		return ctx, nil, errors.New("administrator access was cancelled or is unavailable")
	}
	return context.WithValue(wait, permissionKey{}, &permission{conn, digest}), closeHelper, nil
}

// The ordinary save owner has revalidated the owner, revision and disk.
// Check the full encoded operation again at both ends of the private pipe.
func (p *permission) commit(ctx context.Context, r Request) Result {
	result := Result{Request: r}
	data, err := r.MarshalMsg(nil)
	if err != nil || r.Reason != Manual || fmt.Sprintf("%x", sha256.Sum256(data)) != p.digest {
		result.Err = document.ErrRevision
		return result
	}
	if ctx.Err() != nil {
		result.Err = ctx.Err()
		return result
	}
	_ = p.SetDeadline(time.Now().Add(15 * time.Second))
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(data)))
	if _, err := p.Write(size[:]); err != nil {
		result.Err = err
		return result
	}
	var reply [1]byte
	result.Err = ErrUncertain
	if _, err := p.Write(data); err != nil {
		return result
	}
	if _, err := io.ReadFull(p, reply[:]); err != nil {
		return result
	}
	switch reply[0] {
	case saved:
		current, _, exists, err := readDocument(r.Path)
		if err != nil || !exists || sha256.Sum256(current) != sha256.Sum256(r.Data) {
			return result
		}
		result.Committed, result.DiskHash, result.Err = true, sha256.Sum256(r.Data), nil
	case changed:
		result.Err = ErrConflict
	case refused:
		result.Err = errors.New("cannot save without changing file access. Check the file permissions")
	}
	return result
}

const (
	refused byte = iota
	saved
	changed
	unknown
)

// RunHelper handles only the isolated, one-shot OS-authorized process. It
// never opens an IDE profile, listens for clients or runs an input command.
func RunHelper(args []string) (int, bool) {
	if len(args) == 0 || args[0] != helperFlag {
		return 0, false
	}
	if len(args) != 3 || !validDigest(args[2]) || !elevation.Elevated() {
		return 1, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := dialPermission(ctx, args[1])
	if err != nil {
		return 1, true
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	status := receiveSave(ctx, conn, args[2])
	_, _ = conn.Write([]byte{status})
	return 0, true
}

func receiveSave(ctx context.Context, src io.Reader, digest string) byte {
	var size [4]byte
	if _, err := io.ReadFull(src, size[:]); err != nil {
		return refused
	}
	n := binary.BigEndian.Uint32(size[:])
	if n > document.MaxBytes+64*1024 {
		return refused
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(src, data); err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return refused
	}
	var r Request
	if rest, err := r.UnmarshalMsg(data); err != nil || len(rest) != 0 || r.Reason != Manual ||
		!filepath.IsAbs(r.Path) || filepath.Clean(r.Path) != r.Path || len(r.Data) > document.MaxBytes || !safeTarget(r) {
		return refused
	}
	if fileio.CheckDirectoryNoSymlinks(filepath.Dir(r.Path)) != nil {
		return refused
	}
	if status, handled := updateProtectedFile(ctx, r); handled {
		return status
	}
	service := New()
	defer service.Close()
	result := service.Save(ctx, r)
	switch {
	case result.Err == nil && (result.Committed || result.Unchanged):
		return saved
	case result.Committed:
		return unknown
	case errors.Is(result.Err, ErrConflict):
		return changed
	default:
		return refused
	}
}
