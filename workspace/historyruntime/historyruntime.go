// Package historyruntime runs Local History capture, leases and checked restore.
package historyruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"crude/types/setting"
	"crude/workspace/fileio"
	"crude/workspace/localhistory"
)

// Logger receives Local History worker failures.
type Logger interface {
	Warn(tag, msg string, pairs ...any)
}

// SnapshotCreated is a notification for a newly committed snapshot.
type SnapshotCreated struct{ Snapshot localhistory.SnapshotRecord }

// Status reports worker readiness and live capture or restore activity.
type Status struct {
	Ready     bool
	Capturing bool
	Restoring bool
	Error     string
}

type historyScopeState struct {
	sessionID  string
	messageID  string
	beforeID   string
	collisions map[string]bool
}

// maxPendingChanges bounds the reported files that wait for the worker. One
// that counts is enough for a snapshot, so the rest need no place.
const maxPendingChanges = 256

// Service owns capture lifetimes and activity arbitration over the borrowed store.
type Service struct {
	root string
	// changes and lost bring the project watcher's reports. Local History has
	// no watcher of its own: a second one for every folder costs memory and
	// can disagree with the first.
	changes chan string
	lost    chan struct{}

	store  *localhistory.Store
	logger Logger

	mu         sync.Mutex
	activityMu sync.RWMutex
	settings   setting.LocalHistory
	emit       func(any)
	cancel     context.CancelFunc
	done       chan struct{}
	generation uint64
	ready      bool
	capturing  bool
	// captureCtx is the running capture's context. A cancelled capture is
	// already stopping: Stop joins it, so it never refuses a switch.
	captureCtx context.Context
	lastErr    error
	active     map[string]*historyScopeState
	suppress   bool
	restoring  bool
	stopping   bool
	opWg       sync.WaitGroup

	// Agent work owns the store while it runs. Maintenance (reconciliation
	// and retention) waits for a quiet gap and yields as soon as work starts.
	scopeMu     sync.Mutex      // serializes continuation scope open/close
	working     int             // running message and continuation turns
	idleSince   time.Time       // when the last turn finished
	leases      map[string]int  // continuation turns per message scope
	reopened    map[string]bool // scopes a continuation opened after retention removed them
	maintenance context.CancelFunc
}

// maintenanceQuietPeriod is how long agents must stay idle before Local
// History reconciles and prunes. Agent turns often follow each other within
// seconds; maintenance must not take the store from them.
const maintenanceQuietPeriod = 30 * time.Second

// captureRest is how many times its own length a capture of outside changes
// waits before the next one.
const captureRest = 10

// New constructs an idle history service; Stop joins work before its store closes.
func New(root string, store *localhistory.Store, logger Logger) *Service {
	return &Service{
		root: root, store: store, logger: logger, active: make(map[string]*historyScopeState),
		changes: make(chan string, maxPendingChanges), lost: make(chan struct{}, 1),
		leases: make(map[string]int), reopened: make(map[string]bool),
	}
}

// FileChanged reports that a file changed on disk. It never waits.
func (s *Service) FileChanged(path string) {
	select {
	case s.changes <- path:
	default:
		s.FilesLost()
	}
}

// FilesLost reports that any file can have changed. It never waits.
func (s *Service) FilesLost() {
	select {
	case s.lost <- struct{}{}:
	default:
	}
}

// SetEventSink binds the optional workspace notification sink.
func (s *Service) SetEventSink(emit func(any)) { s.mu.Lock(); s.emit = emit; s.mu.Unlock() }

// UpdateSettings applies new local history settings and restarts the capture worker.
func (s *Service) UpdateSettings(settings setting.LocalHistory) {
	effective := setting.App{LocalHistory: settings}
	setting.ApplyAppDefaults(&effective)
	settings = effective.LocalHistory
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || (s.done != nil && s.lastErr == nil && reflect.DeepEqual(settings, s.settings)) {
		return
	}
	settings.ExtraIgnorePatterns = slices.Clone(settings.ExtraIgnorePatterns)
	s.settings = settings
	s.generation++
	if s.cancel != nil {
		s.cancel()
	}
	s.ready = false
	s.lastErr = nil
	if s.done == nil && settings.EnabledValue() && s.store != nil {
		s.done = make(chan struct{})
		go s.runSettings()
	}
}

// One worker owns the captures and any restart. Even while a snapshot or a
// synchronous notification blocks, only the latest settings need a new run.
func (s *Service) runSettings() {
	s.mu.Lock()
	for !s.stopping && s.settings.EnabledValue() {
		generation, settings := s.generation, s.settings
		ctx, cancel := context.WithCancel(context.Background())
		s.cancel = cancel
		s.mu.Unlock()
		s.run(ctx, generation, settings)
		cancel()
		s.mu.Lock()
		if generation == s.generation {
			break // The store failed; do not retry in a loop.
		}
	}
	close(s.done)
	s.done, s.cancel = nil, nil
	s.ready = false
	s.mu.Unlock()
}

// Stop cancels the worker and joins its owned capture and restore work.
func (s *Service) Stop() {
	s.mu.Lock()
	s.stopping = true
	s.ready = false
	cancel, done := s.cancel, s.done
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	s.opWg.Wait()
}

// Status returns a detached readiness snapshot without touching storage.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := Status{Ready: s.ready, Capturing: s.capturing, Restoring: s.restoring}
	if s.lastErr != nil {
		status.Error = s.lastErr.Error()
	}
	return status
}

// KeepBeforeDelete records a safety snapshot of the native path, so a deleted
// file or folder can be restored from Local History. It is a no-op when Local
// History is off. A failure means the caller must not delete.
func (s *Service) KeepBeforeDelete(ctx context.Context, path string) error {
	s.mu.Lock()
	settings := s.settings
	s.mu.Unlock()
	if !settings.EnabledValue() {
		return nil
	}
	if s.store == nil {
		return errors.New("could not keep a Local History safety copy; check storage permissions before deleting")
	}
	// A delete waits for this copy, so it takes the store from maintenance.
	s.mu.Lock()
	s.beginWorkLocked()
	s.mu.Unlock()
	defer s.endWork()
	return s.store.KeepBeforeDelete(ctx, path)
}

func historyOptions(settings setting.LocalHistory, kind, label, parent string) localhistory.SnapshotOptions {
	return localhistory.SnapshotOptions{
		Kind: kind, Label: label, ParentID: parent,
		DisableGitIgnore:    !settings.UseGitIgnoreValue(),
		ExtraIgnorePatterns: append([]string(nil), settings.ExtraIgnorePatterns...),
		MaxFileSize:         int64(settings.MaxFileSizeMB) * 1024 * 1024,
	}
}

func (s *Service) run(ctx context.Context, generation uint64, settings setting.LocalHistory) {
	records, timelineErr := s.store.Timeline(1)
	if timelineErr != nil {
		s.setError(generation, timelineErr)
		return
	}
	kind, label := "baseline", "Workspace baseline"
	if len(records) > 0 {
		kind, label = "startup_reconcile", "Startup reconciliation"
	}
	baseline, _, err := s.captureIfChanged(ctx, historyOptions(settings, kind, label, ""))
	if err != nil {
		s.setError(generation, err)
		return
	}
	if ctx.Err() != nil {
		return
	}
	if err := s.store.RecoverInterruptedScopes(baseline.ID, time.Now()); err != nil {
		s.setError(generation, err)
		return
	}
	ignore, err := s.store.IgnoreFilter(historyOptions(settings, "", "", ""))
	if err != nil {
		s.setError(generation, err)
		return
	}
	s.mu.Lock()
	if s.stopping || generation != s.generation {
		s.mu.Unlock()
		return
	}
	s.ready = true
	emit := s.emit
	s.mu.Unlock()
	if emit != nil {
		emit(Status{Ready: true})
	}
	debounce := max(time.Duration(settings.DebounceMS)*time.Millisecond, 100*time.Millisecond)
	reconcile := max(time.Duration(settings.ReconcileIntervalSeconds)*time.Second, 5*time.Second)
	ticker := time.NewTicker(reconcile)
	defer ticker.Stop()
	pruneDue := true
	var timer *time.Timer
	var timerC <-chan time.Time
	var took time.Duration // the last capture of outside changes
	resetTimer := func() {
		// A capture reads the whole project. While files keep changing it
		// takes a small part of the time.
		wait := max(debounce, min(took*captureRest, reconcile))
		if timer == nil {
			timer = time.NewTimer(wait)
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(wait)
		}
		timerC = timer.C
	}
	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-s.lost:
			resetTimer()
		case path := <-s.changes:
			rel, relErr := filepath.Rel(s.root, path)
			if relErr != nil {
				continue
			}
			info, statErr := os.Lstat(path)
			if ignore(filepath.ToSlash(rel), statErr == nil && info.IsDir()) {
				continue
			}
			// SnapshotIfChanged reconciles the complete tree. A debounce
			// deadline is sufficient even for a burst of unique paths.
			resetTimer()
		case <-timerC:
			timerC = nil
			// While agents work, their turns record message scopes and
			// operation receipts. The next reconciliation covers any gap.
			if settings.CaptureExternalValue() && !s.agentsWorking() {
				began := time.Now()
				if _, changed, _ := s.captureIfChanged(ctx, historyOptions(settings, "external_change", "External workspace changes", "")); changed {
					pruneDue = true
				}
				took = time.Since(began)
			}
		case <-ticker.C:
			maintenanceCtx, ok := s.beginMaintenance(ctx)
			if !ok {
				continue
			}
			if settings.CaptureExternalValue() {
				if _, changed, _ := s.captureIfChanged(maintenanceCtx, historyOptions(settings, "reconcile", "Periodic reconciliation", "")); changed {
					pruneDue = true
				}
			}
			if pruneDue && maintenanceCtx.Err() == nil {
				pruneDue = s.prune(maintenanceCtx, settings) != nil
			}
			s.endMaintenance()
		}
	}
}

func (s *Service) captureIfChanged(ctx context.Context, opts localhistory.SnapshotOptions) (localhistory.Manifest, bool, error) {
	s.mu.Lock()
	if s.suppress {
		s.mu.Unlock()
		return localhistory.Manifest{}, false, nil
	}
	s.capturing, s.captureCtx = true, ctx
	s.mu.Unlock()
	manifest, changed, err := s.store.SnapshotIfChanged(ctx, opts)
	s.mu.Lock()
	s.capturing, s.captureCtx = false, nil
	if err != nil {
		// Maintenance that yields to agent work is not a failure.
		if ctx.Err() == nil {
			s.lastErr = err
		}
	} else {
		s.lastErr = nil
	}
	emit := s.emit
	s.mu.Unlock()
	if changed && emit != nil {
		emit(SnapshotCreated{Snapshot: localhistory.SnapshotRecord{ID: manifest.ID, ParentID: manifest.ParentID, CreatedAt: manifest.CreatedAt, Kind: manifest.Kind, Label: manifest.Label}})
	}
	return manifest, changed, err
}

func (s *Service) setError(generation uint64, err error) {
	s.mu.Lock()
	if s.stopping || generation != s.generation {
		s.mu.Unlock()
		return
	}
	s.lastErr = err
	emit := s.emit
	s.mu.Unlock()
	if emit != nil {
		emit(Status{Error: err.Error()})
	}
}

func (s *Service) prune(ctx context.Context, settings setting.LocalHistory) error {
	_, err := s.store.Prune(ctx, localhistory.RetentionPolicy{
		KeepHours: settings.RetentionKeepHours, KeepDaily: settings.RetentionKeepDaily,
		MaxSnapshots: settings.RetentionMaxSnapshots, BudgetBytes: int64(settings.StorageBudgetMB) * 1024 * 1024,
	})
	if err != nil && ctx.Err() == nil && s.logger != nil {
		s.logger.Warn("HISTORY", "retention_failed", "error", err.Error())
	}
	return err
}

func (s *Service) agentsWorking() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.working > 0
}

// beginMaintenance admits reconciliation and retention only after agents have
// been idle for the quiet period. Starting agent work cancels the context.
func (s *Service) beginMaintenance(parent context.Context) (context.Context, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.working > 0 || s.restoring || time.Since(s.idleSince) < maintenanceQuietPeriod {
		return nil, false
	}
	ctx, cancel := context.WithCancel(parent)
	s.maintenance = cancel
	return ctx, true
}

func (s *Service) endMaintenance() {
	s.mu.Lock()
	s.yieldMaintenanceLocked()
	s.mu.Unlock()
}

func (s *Service) yieldMaintenanceLocked() {
	if s.maintenance != nil {
		s.maintenance()
		s.maintenance = nil
	}
}

func (s *Service) beginWorkLocked() {
	s.working++
	s.yieldMaintenanceLocked()
}

func (s *Service) endWork() {
	s.mu.Lock()
	s.working--
	s.idleSince = time.Now()
	s.mu.Unlock()
}

func scopeKey(sessionID, messageID string) string { return sessionID + "\x00" + messageID }

// BeginMessage captures the initial scope of a newly admitted message.
func (s *Service) BeginMessage(ctx context.Context, sessionID, messageID string) error {
	s.mu.Lock()
	settings := s.settings
	enabled := settings.EnabledValue()
	s.mu.Unlock()
	if !enabled {
		return localhistory.ErrDisabled
	}
	// Work takes the store from maintenance before its first query; a
	// retention pass must not delay the turn while it holds the store.
	s.activityMu.RLock()
	s.mu.Lock()
	s.beginWorkLocked()
	s.mu.Unlock()
	if _, exists, err := s.store.MessageScope(sessionID, messageID); err != nil || exists {
		s.endWork()
		s.activityMu.RUnlock()
		if err != nil {
			return err
		}
		return localhistory.ErrRecorded
	}
	if err := s.openScope(ctx, settings, sessionID, messageID); err != nil {
		s.endWork()
		s.activityMu.RUnlock()
		return err
	}
	return nil
}

// EndMessage finishes the active message scope unless a continuation still owns it.
func (s *Service) EndMessage(ctx context.Context, sessionID, messageID string) error {
	key := scopeKey(sessionID, messageID)
	s.mu.Lock()
	open := s.active[key] != nil
	s.mu.Unlock()
	if !open {
		return nil
	}
	defer s.activityMu.RUnlock()
	defer s.endWork()
	return s.closeScope(ctx, key)
}

func (s *Service) openScope(ctx context.Context, settings setting.LocalHistory, sessionID, messageID string) error {
	manifest, _, err := s.captureIfChanged(ctx, historyOptions(settings, "before_message", "Before message "+messageID, ""))
	if err != nil {
		return err
	}
	if err := s.store.BeginMessageScope(sessionID, messageID, manifest.ID, time.Now()); err != nil {
		return err
	}
	s.mu.Lock()
	s.active[scopeKey(sessionID, messageID)] = &historyScopeState{sessionID: sessionID, messageID: messageID, beforeID: manifest.ID, collisions: make(map[string]bool)}
	s.mu.Unlock()
	return nil
}

func (s *Service) closeScope(ctx context.Context, key string) error {
	s.mu.Lock()
	scope := s.active[key]
	settings := s.settings
	s.mu.Unlock()
	if scope == nil {
		return nil
	}
	manifest, _, err := s.captureIfChanged(ctx, historyOptions(settings, "after_message", "After message "+scope.messageID, scope.beforeID))
	if err != nil {
		return err
	}
	changed, err := s.store.DiffSnapshotPaths(scope.beforeID, manifest.ID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if len(s.active) > 1 {
		for _, path := range changed {
			scope.collisions[path] = true
			for otherKey, other := range s.active {
				if otherKey != key {
					other.collisions[path] = true
				}
			}
		}
	}
	collisions := mapKeys(scope.collisions)
	s.mu.Unlock()
	if err := s.store.CloseMessageScope(scope.sessionID, scope.messageID, manifest.ID, changed, collisions, time.Now()); err != nil {
		return err
	}
	s.mu.Lock()
	if s.active[key] == scope {
		delete(s.active, key)
	}
	s.mu.Unlock()
	return nil
}

// BeginContinuation leases an accepted message's scope for a continuing or
// delegated turn. Retention never runs while the lease is held. When
// retention removed the scope before the continuation started, the turn opens
// a fresh scope for the same message, so its edits stay recorded and
// undoable instead of failing.
func (s *Service) BeginContinuation(ctx context.Context, sessionID, messageID string) error {
	s.activityMu.RLock()
	key := scopeKey(sessionID, messageID)
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		s.activityMu.RUnlock()
		return errors.New("local history service is stopping")
	}
	s.beginWorkLocked()
	s.leases[key]++
	settings := s.settings
	s.mu.Unlock()
	if err := s.ensureContinuationScope(ctx, settings, key, sessionID, messageID); err != nil {
		s.releaseLease(key)
		s.endWork()
		s.activityMu.RUnlock()
		return err
	}
	return nil
}

func (s *Service) ensureContinuationScope(ctx context.Context, settings setting.LocalHistory, key, sessionID, messageID string) error {
	if !settings.EnabledValue() {
		return nil
	}
	s.scopeMu.Lock()
	defer s.scopeMu.Unlock()
	s.mu.Lock()
	open := s.active[key] != nil
	s.mu.Unlock()
	if open {
		return nil
	}
	accepts, err := s.store.MessageScopeAcceptsOperations(sessionID, messageID)
	if err != nil || accepts {
		return err
	}
	if _, exists, err := s.store.MessageScope(sessionID, messageID); err != nil {
		return err
	} else if exists {
		// An interrupted scope is finalized by startup recovery; never
		// replace its identity.
		return nil
	}
	if err := s.openScope(ctx, settings, sessionID, messageID); err != nil {
		return err
	}
	s.mu.Lock()
	s.reopened[key] = true
	s.mu.Unlock()
	return nil
}

// releaseLease drops one continuation lease and reports whether the last
// lease of a scope opened by a continuation ended.
func (s *Service) releaseLease(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leases[key]--
	if s.leases[key] > 0 {
		return false
	}
	delete(s.leases, key)
	reopened := s.reopened[key]
	delete(s.reopened, key)
	return reopened
}

// EndContinuation releases one continuation lease and closes any scope it reopened.
func (s *Service) EndContinuation(ctx context.Context, sessionID, messageID string) error {
	defer s.activityMu.RUnlock()
	defer s.endWork()
	key := scopeKey(sessionID, messageID)
	s.scopeMu.Lock()
	defer s.scopeMu.Unlock()
	if !s.releaseLease(key) {
		return nil
	}
	return s.closeScope(ctx, key)
}

// RecordAgentMutation persists the direct tool's exact operation receipt before
// the tool mutates the workspace. Failure aborts the tool rather than allowing
// an unrewindable write.
func (s *Service) RecordAgentMutation(ctx context.Context, mutation localhistory.AgentMutation) error {
	if mutation.SessionID == "" || mutation.MessageID == "" || mutation.AgentID == "" || mutation.Receipt.OperationID == "" || mutation.Receipt.OperationName == "" {
		return errors.New("local history agent mutation is incomplete")
	}
	if mutation.Committed != nil {
		return s.store.CompleteAgentOperation(mutation.Receipt.OperationID, *mutation.Committed)
	}
	s.mu.Lock()
	enabled := s.settings.EnabledValue()
	s.mu.Unlock()
	if !enabled {
		return localhistory.ErrDisabled
	}
	operation := localhistory.AgentOperation{
		ID: mutation.Receipt.OperationID, SessionID: mutation.SessionID, MessageID: mutation.MessageID,
		AgentID: mutation.AgentID, RunID: mutation.RunID, Source: mutation.Receipt.OperationName,
		Paths: make([]localhistory.OperationPath, 0, len(mutation.Receipt.Paths)),
	}
	for index, receiptPath := range mutation.Receipt.Paths {
		preserveLeaf := false
		if mutation.Receipt.OperationName == "move_file" && index == len(mutation.Receipt.Paths)-1 && index > 0 {
			source := mutation.Receipt.Paths[index-1].Path
			preserveLeaf = source != receiptPath.Path && strings.EqualFold(source, receiptPath.Path)
		}
		rel, err := s.operationRelativePath(receiptPath.Path, preserveLeaf)
		if err != nil {
			return err
		}
		before, err := operationState(receiptPath.Before)
		if err != nil {
			return err
		}
		after, err := operationState(receiptPath.After)
		if err != nil {
			return err
		}
		operation.Paths = append(operation.Paths, localhistory.OperationPath{Path: rel, Before: before, After: after})
	}
	return s.store.RecordAgentOperation(ctx, operation)
}

func (s *Service) operationRelativePath(path string, preserveLeaf bool) (string, error) {
	if path == "" {
		return "", errors.New("local history operation path is empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	root := s.root
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if preserveLeaf {
		parent, err := resolveOperationParent(filepath.Dir(abs))
		if err != nil {
			return "", fmt.Errorf("resolve operation parent: %w", err)
		}
		abs = filepath.Join(parent, filepath.Base(abs))
	} else if canonical, canonicalErr := canonicalExistingPath(abs); canonicalErr == nil {
		abs, err = filepath.EvalSymlinks(canonical)
		if err != nil {
			return "", err
		}
	} else {
		parent, err := resolveOperationParent(filepath.Dir(abs))
		if err != nil {
			return "", fmt.Errorf("resolve operation parent: %w", err)
		}
		abs = filepath.Join(parent, filepath.Base(abs))
	}
	rel, err := filepath.Rel(root, abs)
	if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel), nil
	}
	return filepath.ToSlash(filepath.Clean(abs)), nil
}

func canonicalExistingPath(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path, nil
	}
	canonicalParent, err := canonicalExistingPath(parent)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(canonicalParent)
	if err != nil {
		return "", err
	}
	base := filepath.Base(path)
	for _, entry := range entries {
		if entry.Name() != base && !strings.EqualFold(entry.Name(), base) {
			continue
		}
		candidate := filepath.Join(canonicalParent, entry.Name())
		candidateInfo, err := os.Lstat(candidate)
		if err == nil && os.SameFile(info, candidateInfo) {
			return candidate, nil
		}
	}
	return path, nil
}

func resolveOperationParent(parent string) (string, error) {
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(parent)
		if err == nil {
			for _, m := range slices.Backward(missing) {
				resolved = filepath.Join(resolved, m)
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		base := filepath.Base(parent)
		next := filepath.Dir(parent)
		if next == parent {
			return "", err
		}
		missing = append(missing, base)
		parent = next
	}
}

func operationState(state fileio.MutationState) (*localhistory.OperationState, error) {
	switch state.Kind {
	case fileio.MutationAbsent:
		return nil, nil
	case fileio.MutationRegular:
		return &localhistory.OperationState{Type: localhistory.EntryFile, Mode: uint32(state.Mode), Data: append([]byte(nil), state.Bytes...)}, nil
	case fileio.MutationDirectory:
		return &localhistory.OperationState{Type: localhistory.EntryDirectory, Mode: uint32(state.Mode)}, nil
	default:
		return nil, fmt.Errorf("unsupported mutation state %q", state.Kind)
	}
}

func mapKeys(values map[string]bool) []string {
	out := make([]string, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// LatestUndoable returns the newest completed reversible message scope.
func (s *Service) LatestUndoable(sessionID string) (localhistory.MessageScope, bool, error) {
	return s.store.LatestUndoableScope(sessionID)
}

// UndoableScopes lists reversible scopes in the given session.
func (s *Service) UndoableScopes(sessionID string) ([]localhistory.MessageScope, error) {
	return s.store.UndoableScopes(sessionID, 100)
}

// AgentUndoableScopes lists reversible operations belonging to the exact session agent.
func (s *Service) AgentUndoableScopes(sessionID, agentID string) ([]localhistory.MessageScope, error) {
	return s.store.AgentUndoableScopes(sessionID, agentID, 100)
}

// PendingRestoreNotifications lists durable restore results not yet delivered to this session.
func (s *Service) PendingRestoreNotifications(sessionID string) ([]localhistory.RestoreResult, error) {
	return s.store.PendingRestoreNotifications(sessionID)
}

// MarkRestoreNotified records delivery of the retained restore result.
func (s *Service) MarkRestoreNotified(planID string) error {
	return s.store.MarkRestoreNotified(planID)
}

// MessageScope reads the retained scope for an exact message in a session.
func (s *Service) MessageScope(sessionID, messageID string) (localhistory.MessageScope, bool, error) {
	return s.store.MessageScope(sessionID, messageID)
}

// PlanMessageRestore builds a checked restore plan for an exact message scope.
func (s *Service) PlanMessageRestore(ctx context.Context, sessionID, messageID string) (localhistory.RestorePlan, error) {
	s.mu.Lock()
	settings := s.settings
	s.mu.Unlock()
	return s.store.PlanMessageRestore(ctx, sessionID, messageID, historyOptions(settings, "", "", ""))
}

// PlanAgentRestore builds a checked restore plan for one agent’s changes in a message scope.
func (s *Service) PlanAgentRestore(ctx context.Context, sessionID, messageID, agentID string) (localhistory.RestorePlan, error) {
	s.mu.Lock()
	settings := s.settings
	s.mu.Unlock()
	return s.store.PlanAgentRestore(ctx, sessionID, messageID, agentID, historyOptions(settings, "", "", ""))
}

// ApplyRestore applies the selected paths in an existing checked restore plan.
func (s *Service) ApplyRestore(ctx context.Context, planID string, selected []string) (localhistory.RestoreResult, error) {
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return localhistory.RestoreResult{}, err
	}
	defer unlock()
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return localhistory.RestoreResult{}, errors.New("local history service is stopping")
	}
	if s.restoring {
		s.mu.Unlock()
		return localhistory.RestoreResult{}, errors.New("local history restore already in progress")
	}
	if len(s.active) > 0 {
		s.mu.Unlock()
		return localhistory.RestoreResult{}, errors.New("local history message scope is still active")
	}
	s.opWg.Add(1)
	s.restoring = true
	s.suppress = true
	s.yieldMaintenanceLocked()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.suppress = false
		s.restoring = false
		s.mu.Unlock()
		s.opWg.Done()
	}()
	return s.store.ApplyRestore(ctx, planID, selected)
}

// ApplyRestoreChoices applies the reviewed choices under the same restore lifecycle.
func (s *Service) ApplyRestoreChoices(ctx context.Context, planID string, choices []localhistory.RestoreChoice) (localhistory.RestoreResult, error) {
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return localhistory.RestoreResult{}, err
	}
	defer unlock()
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return localhistory.RestoreResult{}, errors.New("local history service is stopping")
	}
	if s.restoring {
		s.mu.Unlock()
		return localhistory.RestoreResult{}, errors.New("local history restore already in progress")
	}
	if len(s.active) > 0 {
		s.mu.Unlock()
		return localhistory.RestoreResult{}, errors.New("local history message scope is still active")
	}
	s.opWg.Add(1)
	s.restoring = true
	s.suppress = true
	s.yieldMaintenanceLocked()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.suppress = false
		s.restoring = false
		s.mu.Unlock()
		s.opWg.Done()
	}()
	return s.store.ApplyRestoreChoices(ctx, planID, choices)
}

// Busy reports work a project switch would interrupt: a restore, an open
// message scope or a live capture. A capture whose context was cancelled, for
// example because Local History was turned off, is not work to protect;
// Stop waits for it to return.
func (s *Service) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	liveCapture := s.capturing && (s.captureCtx == nil || s.captureCtx.Err() == nil)
	return s.restoring || liveCapture || len(s.active) > 0
}
