package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"crude/types/conversation"
)

// idleAdmission covers autonomous operations which can run without a turn.
// It never waits for work: an operation either owns a reservation, or a stop
// owns exclusion. Reservations do not hold the mutex while calling owners.
type idleAdmission struct {
	mu     sync.Mutex
	fenced bool
	active int
}

func (s *Session) beginIdleWork() (func(), bool) {
	s.idle.mu.Lock()
	defer s.idle.mu.Unlock()
	if s.idle.fenced || s.closing.Load() != 0 {
		return nil, false
	}
	s.idle.active++
	var once sync.Once
	return func() { once.Do(func() { s.idle.mu.Lock(); s.idle.active--; s.idle.mu.Unlock() }) }, true
}

// BeginIdleLease reserves existing admission owners without cancelling work or
// changing persisted state. The workspace actor must exclude session creation.
// Lock order: autonomous exclusion, history admission, turn gate, memory owner.
// No caller holds the runtime registry mutex while acquiring these leases.
func (s *Session) BeginIdleLease(ctx context.Context) (func(), error) {
	return s.beginIdleLease(ctx, false)
}

// BeginIncognito reserves an empty conversation until its cleanup marker and
// privacy settings have been installed. A settings change is not a turn.
func (s *Session) BeginIncognito(ctx context.Context) (func(), error) {
	release, err := s.beginIdleLease(ctx, true)
	if err != nil {
		return nil, err
	}
	if s.HasMessages() {
		release()
		return nil, errors.New("start a new session before you turn on Incognito")
	}
	return release, nil
}

// SetIncognito applies a temporary privacy floor under the empty-session lease.
// Never replace saved choices: switching off must resume live inheritance.
func (s *Session) SetIncognito(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.incognito = enabled
	s.memoryJobs.apply(s.memoryEnabledLocked())
	s.applyTurnLogsLocked()
	s.settingsRevision++
}

func (s *Session) memoryEnabledLocked() bool {
	return !s.incognito && (s.memoryOverride == nil || *s.memoryOverride)
}

func (s *Session) applyTurnLogsLocked() {
	enabled := s.workspaceCfg.TurnLogsEnabled
	if s.turnLogsOverride != nil {
		enabled = *s.turnLogsOverride
	}
	s.cfg.TurnLogsEnabled = !s.incognito && enabled
	s.logger.SetTurnEnabled(s.cfg.TurnLogsEnabled)
}

// An explicit close can cancel and join optional memory workers. Idle core
// handover must leave them alone, so it still waits for them to finish.
func (s *Session) beginIdleLease(ctx context.Context, closeMemory bool) (func(), error) {
	busy := func(a Activity) bool {
		if closeMemory {
			a.MemoryJobs = 0
		}
		return a.Any()
	}
	s.idle.mu.Lock()
	if s.idle.fenced {
		s.idle.mu.Unlock()
		return nil, errors.New("session is already reserved for shutdown")
	}
	if s.idle.active != 0 {
		s.idle.mu.Unlock()
		return nil, conversation.IdleSettling("autonomous collaboration, control or child admission is in progress")
	}
	s.idle.fenced = true
	s.idle.mu.Unlock()
	var releases []func()
	releases = append(releases, func() { s.idle.mu.Lock(); s.idle.fenced = false; s.idle.mu.Unlock() })
	release := func() {
		for _, release := range slices.Backward(releases) {
			release()
		}
	}
	failed := func(err error) (func(), error) { release(); return nil, err }
	if activity := s.Activity(); busy(activity) {
		return failed(fmt.Errorf("active work: %d turns, %d children, %d commands, %d compactions, %d memory jobs", activity.Turns, activity.Children, activity.AsyncCommands, activity.Compaction, activity.MemoryJobs))
	}
	if !s.goalAllowsIdleHandover() {
		return failed(errors.New("active goal can continue autonomously; pause or finish the goal"))
	}
	for _, loop := range s.Loops() {
		if !loop.Paused {
			return failed(errors.New("an active loop can start work; pause or clear it"))
		}
	}
	history, err := s.BeginHistoryRestoreLease(ctx)
	if err != nil {
		return failed(err)
	}
	releases = append(releases, history)
	if !s.turnGate.TryLock() {
		return failed(conversation.IdleSettling("turn or compaction is still finishing"))
	}
	releases = append(releases, s.turnGate.Unlock)
	// Recheck the exact unexpired permit under final turn/history exclusion.
	// A sampled Ready is not permission to abandon a subsequently expired goal.
	if !s.goalAllowsIdleHandover() {
		return failed(errors.New("active goal no longer owns an unexpired ready handover"))
	}
	if len(s.QueuedInputs()) != 0 {
		return failed(errors.New("queued input awaits admission"))
	}
	s.memoryJobs.mu.Lock()
	if (!closeMemory && s.memoryJobs.active != 0) || s.memoryJobs.fenced {
		s.memoryJobs.mu.Unlock()
		return failed(errors.New("background memory jobs are still running"))
	}
	s.memoryJobs.fenced = true
	s.memoryJobs.mu.Unlock()
	releases = append(releases, func() { s.memoryJobs.mu.Lock(); s.memoryJobs.fenced = false; s.memoryJobs.mu.Unlock() })
	if activity := s.Activity(); busy(activity) {
		return failed(fmt.Errorf("active work: %d turns, %d children, %d commands, %d compactions, %d memory jobs", activity.Turns, activity.Children, activity.AsyncCommands, activity.Compaction, activity.MemoryJobs))
	}
	if err := ctx.Err(); err != nil {
		return failed(err)
	}
	var once sync.Once
	return func() { once.Do(release) }, nil
}
