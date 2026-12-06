package viewmodel

import (
	"context"
	"errors"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/text/textdiff"
	"crude/tui/editor"
)

type editorGitAnnotationMsg struct {
	generation uint64
	workspace  uint64
	path       string
	revision   uint64
	annotation gitrepo.FileAnnotation
	err        error
}

const (
	// editorGitIdleDelay is how long typing must pause before the gutter Git
	// projection is recomputed. Recomputing on every keystroke made the change
	// markers blink; recomputing on a fixed interval still churned them while
	// the user kept typing.
	editorGitIdleDelay = 400 * time.Millisecond
	// editorGitHoldLimit bounds how stale the projection may become during a
	// continuous typing burst, so a long paragraph still refreshes occasionally.
	editorGitHoldLimit = 2 * time.Second
)

// markGitDirty records one text change and coalesces the recompute: the
// whole burst collapses into a single refresh once typing pauses (or once the
// burst has held the projection stale for editorGitHoldLimit).
func (e *editorFeature) markGitDirty(now time.Time) {
	e.gitGen.Add(1)
	e.gitEditAt = now
	e.gitStale.Store(true)
	if e.gitSince.IsZero() {
		e.gitSince = now
	}
}

// markGitStaleNow requests a recompute that must not wait for a typing
// pause: saves, renames, source-control operations, tab switches, and disk
// changes are facts the user did not type.
func (e *editorFeature) markGitStaleNow() {
	e.gitStale.Store(true)
	e.gitEditAt = time.Time{}
	e.gitSince = time.Time{}
}

// gitDue reports whether the due-at-now projection refresh should start.
func (e *editorFeature) gitDue(now time.Time) bool {
	if !e.gitStale.Load() {
		return false
	}
	if e.gitEditAt.IsZero() {
		return true
	}
	if now.Sub(e.gitEditAt) >= editorGitIdleDelay {
		return true
	}
	return !e.gitSince.IsZero() && now.Sub(e.gitSince) >= editorGitHoldLimit
}

func (m *App) refreshEditorGitCmd() tea.Cmd {
	if m == nil || m.EditorState == nil || m.EditorState.Editor == nil || !m.EditorState.Editor.IsOpen() {
		return nil
	}
	path := m.EditorState.Editor.FilePath()
	if path == "" {
		return nil
	}
	m.ws.EnsureGit()
	content := m.EditorState.Editor.Value()
	revision := m.EditorState.Editor.Revision()
	gen := m.editor.gitGen.Add(1)
	workspaceGen := m.workspaces.switchGen.Load()
	service := m.ws.Git()
	if m.editor.gitCancel != nil {
		m.editor.gitCancel()
	}
	ctx, cancel := m.git.sourceControlContext()
	m.editor.gitCancel = cancel
	m.editor.gitStale.Store(false)
	m.editor.gitEditAt = time.Time{}
	m.editor.gitSince = time.Time{}
	return func() tea.Msg {
		defer cancel()
		ann, err := service.AnnotateFile(ctx, path, content)
		return editorGitAnnotationMsg{
			generation: gen,
			workspace:  workspaceGen,
			path:       path,
			revision:   revision,
			annotation: ann,
			err:        err,
		}
	}
}

func (m *App) applyEditorGitAnnotation(msg editorGitAnnotationMsg) {
	if m == nil || msg.generation != m.editor.gitGen.Load() {
		return
	}
	if msg.workspace != m.workspaces.switchGen.Load() {
		return
	}
	if m.EditorState == nil || m.EditorState.Editor == nil || !m.EditorState.Editor.IsOpen() {
		return
	}
	if m.EditorState.Editor.FilePath() != msg.path {
		return
	}
	m.editor.gitCancel = nil
	if msg.err != nil {
		// A transient failure (canceled or timed-out Git work) must not blank a
		// projection the user is looking at; the next refresh replaces it.
		// Deterministic failures (no repository, path outside it) genuinely
		// have no annotation, so they clear.
		if !errors.Is(msg.err, context.Canceled) && !errors.Is(msg.err, context.DeadlineExceeded) {
			m.EditorState.Editor.ClearGitAnnotation()
		}
		return
	}
	blame := make([]editor.GitBlameLine, len(msg.annotation.Blame))
	for i, line := range msg.annotation.Blame {
		blame[i] = editor.GitBlameLine{
			Line:        line.Line,
			Hash:        line.Hash,
			ShortHash:   line.ShortHash,
			Author:      line.Author,
			When:        line.When,
			Subject:     line.Subject,
			Uncommitted: line.Uncommitted,
		}
	}
	hunks := make([]textdiff.Hunk, len(msg.annotation.Hunks))
	for i, hunk := range msg.annotation.Hunks {
		hunks[i] = textdiff.Hunk{
			OldStart: hunk.OldStart,
			NewStart: hunk.NewStart,
			OldLines: append([]string(nil), hunk.OldLines...),
			NewLines: append([]string(nil), hunk.NewLines...),
		}
	}
	m.EditorState.Editor.SetGitAnnotation(msg.revision, msg.annotation.HeadContent, hunks, blame, msg.annotation.Conflicted)
}
