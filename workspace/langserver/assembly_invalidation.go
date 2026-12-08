package langserver

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"crude/types/insight"
	"crude/workspace/fileio"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
)

const (
	assemblyWatchIdle = 150 * time.Millisecond
	assemblyWatchHold = time.Second
)

// invalidateAssemblyForWatch is the passive watch input to discovery. Source
// contents do not change name-based detection, but topology and ignore rules do.
// No filesystem operations run on the caller or under the manager lock.
func (m *Manager) invalidateAssemblyForWatch(ctx context.Context, path string, changeType int) {
	m.invalidateAssemblyForObservation(ctx, path, changeType, false)
}

func (m *Manager) invalidateAssemblyForObservation(ctx context.Context, path string, changeType int, reconciled bool) {
	name := filepath.Base(path)
	if runtime.GOOS == "windows" {
		name = strings.ToLower(name)
	}
	if changeType != 1 && changeType != 3 && name != ".gitignore" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil || m.closed || !m.assemblyActive || !pathWithin(m.workspaceRoot, path) {
		return
	}
	if m.excludedAssemblyParentLocked(path) {
		return
	}
	if name == ".gitignore" {
		m.assemblyIgnoreRules = nil
	}
	m.invalidateAssemblyDiscoveryLocked()
	if !m.projectWatchUnreliable {
		if reconciled {
			// The observation was accepted under the lock. The comparison worker
			// exits before the debounce fires. The manager now owns this refresh
			// and fences it by root, settings, and invalidation generation.
			ctx = context.Background()
		}
		m.scheduleAssemblyInvalidationLocked(ctx)
	}
}

// excludedAssemblyParentLocked reuses the last complete ignore listing.
// This only avoids project discovery; server watches still receive events
// for their dependencies, including ignored generated inputs.
func (m *Manager) excludedAssemblyParentLocked(path string) bool {
	relative, err := filepath.Rel(m.workspaceRoot, path)
	if err != nil {
		return false
	}
	parts := strings.Split(filepath.ToSlash(relative), "/")
	parent := m.workspaceRoot
	var patterns []gitignore.Pattern
	for i, part := range parts[:len(parts)-1] {
		if rules, ok := m.assemblyIgnoreRules[parent]; ok {
			patterns = rules
		}
		if fileio.SkipDependencyDir(parent, part) || len(patterns) != 0 && gitignore.NewMatcher(patterns).Match(parts[:i+1], true) {
			return true
		}
		parent = filepath.Join(parent, part)
	}
	return false
}

// Fence the old scan immediately, not when the debounce timer fires. Otherwise
// it could reinstall pre-event evidence in the quiet interval.
func (m *Manager) invalidateAssemblyDiscoveryLocked() {
	m.discovery = nil
	if m.assemblyCancel != nil {
		m.assemblyCancel()
	}
	m.assemblyRequested++
	if m.assemblyActive && m.assembly.State != insight.AssemblyScanning {
		m.assembly.State, m.assembly.Message = insight.AssemblyScanning, "Crude is looking at the project files."
		m.bumpVersionLocked()
	}
}

func (m *Manager) scheduleAssemblyInvalidationLocked(ctx context.Context) {
	if m.closed || !m.assemblyActive {
		return
	}
	if m.assemblyInvalidationStarted.IsZero() {
		m.assemblyInvalidationStarted = time.Now()
	}
	delay := min(assemblyWatchIdle, time.Until(m.assemblyInvalidationStarted.Add(assemblyWatchHold)))
	if m.assemblyInvalidationTimer != nil {
		m.assemblyInvalidationTimer.Stop()
	}
	m.assemblyInvalidationEpoch++
	epoch := m.assemblyInvalidationEpoch
	root, settingsGeneration := m.workspaceRoot, m.settingsGeneration
	m.assemblyInvalidationTimer = time.AfterFunc(max(delay, 0), func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed || epoch != m.assemblyInvalidationEpoch {
			return
		}
		m.assemblyInvalidationTimer = nil
		m.assemblyInvalidationStarted = time.Time{}
		if ctx.Err() == nil && !m.projectWatchUnreliable && root == m.workspaceRoot && settingsGeneration == m.settingsGeneration {
			m.requestAssemblyLocked()
		}
	})
}

func (m *Manager) cancelAssemblyInvalidationLocked() {
	m.assemblyInvalidationEpoch++
	if m.assemblyInvalidationTimer != nil {
		m.assemblyInvalidationTimer.Stop()
		m.assemblyInvalidationTimer = nil
	}
	m.assemblyInvalidationStarted = time.Time{}
}
