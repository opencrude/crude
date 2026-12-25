package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"crude/app/internal/corefiles"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/internal/buildinfo"
	"crude/internal/retry"
	"crude/types/usertext"
	"crude/workspace/fileio"

	"github.com/gofrs/flock"
)

const expectedCoreOwnerEnv = "CRUDE_EXPECT_CORE_OWNER"

// A retiring owner can still be flushing saved data after its endpoint closes.
// This budget is separate from negotiation and starting a fresh core.
const (
	coreOwnerWait = 90 * time.Second
	coreReadyWait = 15 * time.Second
	// coreStartWait is for a core that starts now. On a busy computer the new
	// process alone can need many seconds before it runs.
	coreStartWait = 60 * time.Second
)

// Only the owned helper's decoded Accepted=false branch emits this status.
// Go runtime panics exit 2; that status must remain an uncertain one-attempt
// outcome, not evidence that a lifecycle request had no effect.
const coreHandoverRefusedExit = 75

// coreOwner is the current local endpoint owner's external installation record,
// not a protocol decoder. Only the exact owning executable speaks to its core.
type coreOwner struct {
	Generation string `json:"generation"`
	Executable string `json:"executable"`
	Digest     string `json:"digest"`
	Cohort     string `json:"cohort"`
	Schema     string `json:"schema"`
}

func coreOwnerPath(home string) string {
	return filepath.Join(DataDir(home), "corewire", "owner.json")
}

// The lifetime lock outlives all listeners and runtime data owners. Unlike an
// endpoint probe it proves crash-left ownership without confusing shutdown's
// listener-close/data-flush interval with absence.
func lockCoreLifetime(home string) (*flock.Flock, error) {
	path, err := prepareCoreLifetimeLock(home)
	if err != nil {
		return nil, err
	}
	return tryCoreLifetimeLock(path)
}

func prepareCoreLifetimeLock(home string) (string, error) {
	dir := filepath.Dir(coreOwnerPath(home))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := corefiles.SecurePath(dir, true); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "lifetime.lock")
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		// Another starter may win. Either winner is private before its lock
		// inode becomes visible, and the published inode is never replaced.
		if err := publishCorePrivateFile(path, nil); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	return path, nil
}

func tryCoreLifetimeLock(path string) (*flock.Flock, error) {
	if err := corefiles.ValidatePath(filepath.Dir(path), true); err != nil {
		return nil, err
	}
	if err := corefiles.ValidatePath(path, false); err != nil {
		return nil, err
	}
	lock := flock.New(path)
	locked, err := lock.TryLock()
	if err != nil || !locked {
		_ = lock.Close()
		if err == nil {
			err = errCoreOwned
		}
		return nil, err
	}
	return lock, nil
}

// Only call while holding the lifetime lock and after claiming the listener (or
// proving local carrier absence). No owner from this contract can still write.
func clearSettledCoreOwner(home string) error {
	owner, err := readCoreOwner(home)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return removeCoreOwner(home, owner.Generation)
}

func prepareCoreStart(ctx context.Context, home string) error {
	return confirmCoreStart(ctx, home, nil)
}

func confirmCoreStart(ctx context.Context, home string, waiting func()) error {
	probe := func() error {
		err := probeCoreEndpoint(ctx, home)
		switch {
		case err == nil:
			return errCoreOwned
		case coreAbsent(err):
			return ctx.Err()
		default:
			return err
		}
	}
	// A concurrently starting owner may already be ready. If its endpoint
	// answers, return to strict admission rather than waiting for its lock.
	lock, err := waitCoreLifetime(ctx, home, probe, waiting)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := probe(); err != nil {
		return err
	}
	return clearSettledCoreOwner(home)
}

// waitCoreLifetime never transfers cleanup authority before acquiring the
// validated lock. A startup probe can stop waiting, but it cannot grant it.
func waitCoreLifetime(ctx context.Context, home string, whileOwned func() error, waiting func()) (*flock.Flock, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := prepareCoreLifetimeLock(home)
	if err != nil {
		return nil, err
	}
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lock, err := tryCoreLifetimeLock(path)
		if !errors.Is(err, errCoreOwned) {
			return lock, err
		}
		if whileOwned != nil {
			if err := whileOwned(); err != nil {
				return nil, err
			}
		}
		if waiting != nil {
			waiting()
		}
		if err := retry.Wait(ctx, retry.Exponential(attempt, 25*time.Millisecond, 250*time.Millisecond)); err != nil {
			return nil, err
		}
	}
}

// A busy pipe is not absence. Do not spend the lifetime-wait budget on a
// single transport probe or hold an acquired lock while waiting that long.
func probeCoreEndpoint(ctx context.Context, home string) error {
	probe, cancel := context.WithTimeout(ctx, coreReadyWait)
	defer cancel()
	conn, err := corewire.DialLocal(probe, DataDir(home))
	if err == nil {
		_ = conn.Close()
	}
	return err
}

// CoreHandoverError never implies that the owner is absent or may be killed.
type CoreHandoverError struct{ Cause error }

func (e *CoreHandoverError) Error() string {
	return fmt.Sprintf("cannot safely hand over the existing core: %v; finish or close the named work and retry --core-stop, or select a separate profile with %s", e.Cause, buildinfo.HomeEnv)
}
func (e *CoreHandoverError) Unwrap() error { return e.Cause }

func installCoreOwner(home string) (coreOwner, error) {
	var owner coreOwner
	// Direct --core invocations also retain an immutable helper, independent of
	// the original installation being rebuilt or removed.
	image, err := corefiles.StageRunningImage(home)
	if err != nil {
		return owner, err
	}
	var nonce [32]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return owner, err
	}
	owner = coreOwner{Generation: hex.EncodeToString(nonce[:]), Executable: image, Digest: buildinfo.ExecutableDigest(), Cohort: buildinfo.ProtocolBuild, Schema: coreprotocol.Schema}
	path := coreOwnerPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return owner, err
	}
	if err := corefiles.SecurePath(filepath.Dir(path), true); err != nil {
		return owner, err
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return owner, fmt.Errorf("previous endpoint owner has not settled: %s", path)
	}
	if err := publishCoreOwner(path, owner); err != nil {
		return owner, err
	}
	return owner, nil
}

func publishCoreOwner(path string, owner coreOwner) error {
	data, err := json.Marshal(owner)
	if err != nil {
		return err
	}
	return publishCorePrivateFile(path, data)
}

func publishCorePrivateFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".private-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, writeErr := f.Write(data)
	err = errors.Join(writeErr, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	if err := corefiles.SecurePath(f.Name(), false); err != nil {
		return err
	}
	// No replacement: a prior lock inode or descriptor is never displaced.
	return os.Link(f.Name(), path)
}

func openCoreOwner(path string) (*os.File, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return fileio.OpenRootRegular(context.Background(), root, filepath.Base(path))
}

func readCoreOwner(home string) (coreOwner, error) {
	var owner coreOwner
	path := coreOwnerPath(home)
	if err := corefiles.ValidatePath(filepath.Dir(path), true); err != nil {
		return owner, err
	}
	if err := corefiles.ValidatePath(path, false); err != nil {
		return owner, err
	}
	before, err := os.Lstat(path)
	if err != nil {
		return owner, err
	}
	f, err := openCoreOwner(path)
	if err != nil {
		return owner, err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return owner, errors.New("endpoint owner changed while reading")
	}
	decoder := json.NewDecoder(io.LimitReader(f, 16<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&owner); err != nil {
		return owner, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return owner, errors.New("invalid endpoint owner record")
	}
	after, err := os.Lstat(path)
	if err != nil {
		return owner, err
	}
	if !after.Mode().IsRegular() || !os.SameFile(opened, after) {
		return owner, errors.New("endpoint owner changed while reading")
	}
	if !corefiles.ValidDigest(owner.Generation) || !corefiles.ValidDigest(owner.Digest) || owner.Cohort == "" || owner.Schema == "" || !filepath.IsAbs(owner.Executable) {
		return owner, errors.New("incomplete endpoint owner record")
	}
	if !corefiles.OwnsImage(home, owner.Executable) {
		return owner, errors.New("endpoint owner executable is not a retained core image")
	}
	return owner, nil
}

func removeCoreOwner(home, generation string) error {
	owner, err := readCoreOwner(home)
	if err != nil {
		return err
	}
	if owner.Generation != generation {
		return errors.New("endpoint owner changed before release")
	}
	return os.Remove(coreOwnerPath(home))
}

func coreProfileEnv(home, generation string) []string {
	env := make([]string, 0, len(os.Environ())+2)
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if strings.EqualFold(key, buildinfo.HomeEnv) || strings.EqualFold(key, expectedCoreOwnerEnv) {
			continue
		}
		env = append(env, value)
	}
	return append(env, buildinfo.HomeEnv+"="+home, expectedCoreOwnerEnv+"="+generation)
}

var errOwnerReleased = errors.New("the previous core no longer has an owner record")
var errOwnerReplaced = errors.New("another core took ownership during shutdown")

func handoverCoreWaiting(ctx context.Context, home string, waiting func()) error {
	owner, err := readCoreOwner(home)
	if err != nil {
		// Without the record this window cannot identify the core. A window
		// that an update restart opened connects again (restartedForUpdate).
		if errors.Is(err, os.ErrNotExist) {
			err = errors.Join(errOwnerReleased, err)
		}
		return &CoreHandoverError{err}
	}
	// The mismatch was observed on the previous dial. A compatible owner
	// may already have taken over before we even read the record.
	if owner.Cohort == buildinfo.ProtocolBuild && owner.Schema == coreprotocol.Schema {
		return nil
	}
	return handoverPreviousOwner(ctx, home, owner, waiting)
}

func handoverPreviousOwner(ctx context.Context, home string, owner coreOwner, waiting func()) error {
	err := stopOwnedCore(ctx, home, owner, waiting)
	// Another window can win the race to start the successor. Ordinary
	// startup goes back through the endpoint probe and strict Hello, never
	// through a second stop. Scheduled handovers cannot adopt a replacement.
	if errors.Is(err, errOwnerReplaced) || err != nil && predecessorGone(ctx, home, err) {
		return nil
	}
	return err
}

// predecessorGone reports that the verified helper ran but found no core to
// stop: the older core ended between this window's dial and its helper, as
// when an update restart stops it. Only a helper that ran and then proven
// absence count. A refusal means the core is alive, a failed image check is
// not about the core, and a busy or denied endpoint is not absence.
func predecessorGone(ctx context.Context, home string, err error) bool {
	if _, ran := errors.AsType[*coreHelperFailure](err); !ran {
		return false
	}
	if _, refused := errors.AsType[*coreHandoverRefusal](err); refused {
		return false
	}
	return coreAbsent(probeCoreEndpoint(ctx, home))
}

// coreHelperFailure is a stop helper that ran and failed without a decoded
// refusal. Its outcome is uncertain unless the endpoint is gone.
type coreHelperFailure struct{ cause error }

func (e *coreHelperFailure) Error() string { return e.cause.Error() }
func (e *coreHelperFailure) Unwrap() error { return e.cause }

// Scheduled operations retain a specific predecessor. Its generation and image
// are rechecked before selecting the helper, so a replacement is never stopped.
func handoverOwnedCore(ctx context.Context, home string, owner coreOwner) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Closing a shell can leave an exact, already-fenced resource release in its
	// joined lane. Retry only the helper's explicit refused/no-effect exit, never
	// an unknown reply or accepted shutdown. Each attempt rechecks the same owner.
	for attempt := 1; ; attempt++ {
		err := stopOwnedCore(ctx, home, owner, nil)
		var refused *coreHandoverRefusal
		if !errors.As(err, &refused) || attempt >= 8 {
			return err
		}
		if err := retry.Wait(ctx, retry.Exponential(attempt, 25*time.Millisecond, 250*time.Millisecond)); err != nil {
			return &CoreHandoverError{err}
		}
	}
}

type coreHandoverRefusal struct {
	owner  coreOwner
	reason error
}

func (e *coreHandoverRefusal) Error() string { return e.reason.Error() }
func (e *coreHandoverRefusal) Unwrap() error { return e.reason }

// Window, file and program names can contain terminal control characters.
func coreMessage(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
}

func stopOwnedCore(ctx context.Context, home string, owner coreOwner, waiting func()) error {
	request, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	current, err := readCoreOwner(home)
	if err != nil {
		return &CoreHandoverError{err}
	}
	if current != owner {
		return &CoreHandoverError{errors.New("endpoint owner changed before the scheduled handover")}
	}
	if err := corefiles.ValidatePath(corefiles.ImageDir(home), true); err != nil {
		return &CoreHandoverError{err}
	}
	if err := corefiles.ValidatePath(owner.Executable, false); err != nil {
		return &CoreHandoverError{err}
	}
	if err := corefiles.VerifyImage(owner.Executable, owner.Digest); err != nil {
		return &CoreHandoverError{err}
	}
	if err := request.Err(); err != nil {
		return &CoreHandoverError{err}
	}
	// Only this retained helper is stopped on context cancellation, never the
	// core process. No force, shell parsing, PID lookup, or foreign wire reader.
	cmd := exec.CommandContext(request, owner.Executable, "--core-stop")
	cmd.Env = coreProfileEnv(home, owner.Generation)
	cmd.Dir = home
	cmd.WaitDelay = time.Second
	output := &coreHelperOutput{}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Run(); err != nil {
		cause := fmt.Errorf("matching owner helper failed: %w: %s", errors.Join(err, request.Err()), strings.TrimSpace(string(output.data)))
		var exit *exec.ExitError
		if request.Err() == nil && errors.As(err, &exit) && exit.ExitCode() == coreHandoverRefusedExit {
			// This exit is reserved for a decoded refusal. Only the helper's
			// message belongs on the terminal, not the exec diagnostic.
			text := usertext.Sentence(coreMessage(string(output.data)))
			if text == "" {
				text = "Crude could not close. Check the running version for unfinished work."
			}
			return &CoreHandoverError{&coreHandoverRefusal{owner, usertext.InputError(text)}}
		}
		if request.Err() == nil && exit != nil {
			return &CoreHandoverError{&coreHelperFailure{cause}}
		}
		return &CoreHandoverError{cause}
	}
	// A zero exit is an accepted stop, not proof the owner has finished
	// shutting down. Never treat a missing record as proof of release.
	settle, cancelSettle := context.WithTimeout(ctx, coreOwnerWait)
	defer cancelSettle()
	if err := settleCoreLifetime(settle, home, owner.Generation, waiting); err != nil {
		return fmt.Errorf("could not confirm the previous core stopped. See %s: %w", CoreLogPath(home), err)
	}
	return nil
}

// settleCoreLifetime joins an accepted stop without adopting another owner.
func settleCoreLifetime(ctx context.Context, home, previous string, waiting func()) error {
	// The lifetime file is reused. A later owner can acquire it between
	// probes and hold it for days. Only a verified new generation, never a
	// missing or unreadable record, proves that this is a different owner.
	lock, err := waitCoreLifetime(ctx, home, func() error {
		if previous != "" {
			if current, err := readCoreOwner(home); err == nil && current.Generation != previous {
				return errOwnerReplaced
			}
		}
		return nil
	}, waiting)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if _, err := readCoreOwner(home); !errors.Is(err, os.ErrNotExist) {
		return errors.New("core owner replaced or not settled")
	}
	return nil
}

// os/exec serializes writes when Stdout and Stderr are the same comparable
// writer. Retain bounded diagnostics even if an invalid helper is unexpectedly
// verbose; never buffer a subprocess's unbounded output.
type coreHelperOutput struct{ data []byte }

func (b *coreHelperOutput) Write(p []byte) (int, error) {
	n := len(p)
	b.data = append(b.data, p[:min(len(p), (8<<10)-len(b.data))]...)
	return n, nil
}
