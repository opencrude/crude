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
	"sync"
	"sync/atomic"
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

// errSessionEnded reports a helper that closed before a save reached it.
var errSessionEnded = errors.New("administrator access ended. Save again to request it")

// SessionIdle ends administrator access that saved nothing for this long.
// Like the sudo timestamp, each protected save starts the time again.
const SessionIdle = 5 * time.Minute

// idleLimit is SessionIdle; tests shorten it.
var idleLimit = SessionIdle

const helperFlag = "--crude-save-once"

type permissionKey struct{}

// permission is a save's use of an approved session. A digest binds it to
// the exact save the user approved; an empty digest lets a later manual save
// use the session after the OS refuses the ordinary write.
type permission struct {
	session *Session
	digest  string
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

// Session is administrator access the user approved for one window. One
// elevated helper serves that window's manual saves of protected files until
// it is idle for SessionIdle or the window closes. It is never a saved
// preference and never serves another window.
type Session struct {
	mu     sync.Mutex // one save at a time
	conn   net.Conn
	digest string // the approved save
	idle   *time.Timer
	closed atomic.Bool
	end    sync.Once
	stop   func()
}

// Authorize waits for administrator access before taking any document or
// mutation locks. run starts exe with that access and returns when it stops.
// The helper connects back through a private pipe or socket.
func Authorize(ctx context.Context, digest string, run func(ctx context.Context, exe string, args []string) error) (*Session, error) {
	if !validDigest(digest) || elevation.Elevated() {
		return nil, errors.New("cannot request administrator access")
	}
	select {
	case promptSlot <- struct{}{}:
		defer func() { <-promptSlot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	l, cleanup, err := permissionListener()
	if err != nil {
		return nil, err
	}
	defer cleanup()
	// The helper outlives this request; only the prompt has a time limit.
	life, cancel := context.WithCancel(context.Background())
	wait, stopWait := context.WithTimeout(ctx, 90*time.Second)
	defer stopWait()
	stop := context.AfterFunc(wait, func() { _ = l.Close() })
	// No document bytes or filenames are passed on a command line.
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := run(life, exe, []string{helperFlag, l.Addr().String(), digest}); err != nil {
			_ = l.Close()
		}
	}()
	conn, err := l.Accept()
	stop()
	if err != nil || wait.Err() != nil {
		if conn != nil {
			_ = conn.Close()
		}
		cancel()
		<-done
		return nil, errors.New("administrator access was cancelled or is unavailable")
	}
	return newSession(conn, digest, func() {
		_ = conn.Close()
		cancel()
		<-done
	}), nil
}

// newSession serves saves over a connected helper until it is idle.
func newSession(conn net.Conn, digest string, stop func()) *Session {
	s := &Session{conn: conn, digest: digest, stop: stop}
	s.idle = time.AfterFunc(idleLimit, s.Close)
	return s
}

// Approved binds ctx to the exact save the user approved.
func (s *Session) Approved(ctx context.Context) context.Context {
	return context.WithValue(ctx, permissionKey{}, &permission{session: s, digest: s.digest})
}

// Context lets a later manual save use this session, but only after the OS
// refuses the ordinary write.
func (s *Session) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, permissionKey{}, &permission{session: s})
}

// Active reports whether the helper still serves saves. It never waits for
// a save in progress.
func (s *Session) Active() bool { return !s.closed.Load() }

// Close ends the access and the helper, also during a save. It is safe to
// call more than once.
func (s *Session) Close() {
	s.closed.Store(true)
	s.idle.Stop()
	s.end.Do(s.stop)
}

// The ordinary save owner has revalidated the owner, revision and disk.
// Check the full encoded operation again at both ends of the private pipe.
func (p *permission) commit(ctx context.Context, r Request) Result {
	result := Result{Request: r}
	data, err := r.MarshalMsg(nil)
	if err != nil || !r.Reason.Explicit() || p.digest != "" && fmt.Sprintf("%x", sha256.Sum256(data)) != p.digest {
		result.Err = document.ErrRevision
		return result
	}
	if ctx.Err() != nil {
		result.Err = ctx.Err()
		return result
	}
	return p.session.send(r, data)
}

// send writes one save to the helper and reads its one-byte reply. The
// session serves one save at a time; a broken pipe ends it.
func (s *Session) send(r Request, data []byte) Result {
	result := Result{Request: r, Err: errSessionEnded}
	s.mu.Lock()
	if s.closed.Load() {
		s.mu.Unlock()
		return result
	}
	s.idle.Stop()
	reply, sent, err := exchange(s.conn, data)
	if err == nil && !s.closed.Load() {
		s.idle.Reset(idleLimit)
	}
	s.mu.Unlock()
	if err != nil {
		s.Close()
		if sent {
			// The helper may have written the file. Never write it again
			// before the disk is reconciled.
			result.Err = ErrUncertain
		}
		return result
	}
	result.Err = ErrUncertain
	switch reply {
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

// exchange frames one request. sent reports that the helper may have
// received the whole save.
func exchange(conn net.Conn, data []byte) (reply byte, sent bool, err error) {
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(data)))
	if _, err := conn.Write(size[:]); err != nil {
		return 0, false, err
	}
	if _, err := conn.Write(data); err != nil {
		return 0, true, err
	}
	var answer [1]byte
	if _, err := io.ReadFull(conn, answer[:]); err != nil {
		return 0, true, err
	}
	_ = conn.SetDeadline(time.Time{})
	return answer[0], true, nil
}

const (
	refused byte = iota
	saved
	changed
	unknown
)

// RunHelper handles only the isolated OS-authorized process. It never opens
// an IDE profile, listens for clients or runs an input command.
func RunHelper(args []string) (int, bool) {
	if len(args) == 0 || args[0] != helperFlag {
		return 0, false
	}
	if len(args) != 3 || !validDigest(args[2]) || !elevation.Elevated() {
		return 1, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	conn, err := dialPermission(ctx, args[1])
	cancel()
	if err != nil {
		return 1, true
	}
	defer conn.Close()
	serveSaves(conn, args[2])
	return 0, true
}

// serveSaves answers the window's manual saves until it closes the pipe or
// sends nothing for longer than SessionIdle. Only the first save must match
// the approved digest; every save gets the same checks.
func serveSaves(conn net.Conn, digest string) {
	for {
		_ = conn.SetDeadline(time.Now().Add(idleLimit + time.Minute))
		status, ok := receiveSave(conn, digest)
		if !ok {
			return
		}
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
		if _, err := conn.Write([]byte{status}); err != nil {
			return
		}
		digest = ""
	}
}

// receiveSave reads and performs one framed save. ok is false when the pipe
// ends or breaks; the session then ends without a reply.
func receiveSave(conn net.Conn, digest string) (status byte, ok bool) {
	var size [4]byte
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		return refused, false
	}
	n := binary.BigEndian.Uint32(size[:])
	if n > document.MaxBytes+64*1024 {
		return refused, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	data := make([]byte, n)
	if _, err := io.ReadFull(conn, data); err != nil {
		return refused, false
	}
	if digest != "" && fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return refused, true
	}
	var r Request
	if rest, err := r.UnmarshalMsg(data); err != nil || len(rest) != 0 || !r.Reason.Explicit() || r.Reason == Recreate && r.ExpectedExist ||
		!filepath.IsAbs(r.Path) || filepath.Clean(r.Path) != r.Path || len(r.Data) > document.MaxBytes || !safeTarget(r) {
		return refused, true
	}
	if fileio.CheckDirectoryNoSymlinks(filepath.Dir(r.Path)) != nil {
		return refused, true
	}
	if status, handled := updateProtectedFile(ctx, r); handled {
		return status, true
	}
	service := New()
	defer service.Close()
	result := service.Save(ctx, r)
	switch {
	case result.Err == nil && (result.Committed || result.Unchanged):
		return saved, true
	case result.Committed:
		return unknown, true
	case errors.Is(result.Err, ErrConflict):
		return changed, true
	default:
		return refused, true
	}
}
