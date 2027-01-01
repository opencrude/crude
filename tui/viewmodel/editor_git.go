package viewmodel

import (
	"context"
	"errors"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/text/textdiff"
	"crude/tui/editor"
)

type editorGitAnnotationMsg struct {
	generation uint64
	workspace  uint64
	path       string
	revision   uint64
	skipped    bool
	annotation editorGitProjection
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
	options := m.editor.blameOptions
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
		var ann gitrepo.FileAnnotation
		var err error
		if options == (gitrepo.BlameOptions{}) {
			ann, err = service.AnnotateFile(ctx, path, content)
		} else if port, ok := service.(shellport.GitBlameOptions); ok {
			ann, err = port.AnnotateFileWithOptions(ctx, path, content, options)
		} else {
			err = errors.New("update the core to use blame options")
		}
		return editorGitAnnotationMsg{
			generation: gen,
			workspace:  workspaceGen,
			path:       path,
			revision:   revision,
			skipped:    ann.IgnoreRevsFileSkipped, annotation: prepareEditorGit(ann),
			err: err,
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
	m.editor.blameSkipped = ""
	if msg.skipped {
		m.editor.blameSkipped = msg.path
	}
	if msg.err != nil {
		// A transient failure (canceled or timed-out Git work) must not blank a
		// projection the user is looking at; the next refresh replaces it.
		// Deterministic failures (no repository, path outside it) genuinely
		// have no annotation, so they clear.
		if !errors.Is(msg.err, context.Canceled) && !errors.Is(msg.err, context.DeadlineExceeded) {
			m.EditorState.Editor.Primary().ClearGitAnnotation()
		}
		return
	}
	a := msg.annotation
	m.EditorState.Editor.SetGitAnnotation(msg.revision, a.HeadContent, a.Hunks, a.Blame, a.Conflicted)
}

type editorGitProjection struct {
	HeadContent string
	Hunks       []textdiff.Hunk
	Blame       []editor.GitBlameLine
	Conflicted  bool
}

// prepareEditorGit converts the immutable annotation on the Git worker. Only
// publication and the live mapping into the edited document need the UI.
func prepareEditorGit(ann gitrepo.FileAnnotation) editorGitProjection {
	var oldest, newest time.Time
	// Normalize colors across this file, not just the visible rows. Do this
	// off Update so scrolling never changes a commit's shade.
	for _, b := range ann.Blame {
		if b.Uncommitted || b.When.IsZero() {
			continue
		}
		if oldest.IsZero() || b.When.Before(oldest) {
			oldest = b.When
		}
		if b.When.After(newest) {
			newest = b.When
		}
	}
	blame := make([]editor.GitBlameLine, len(ann.Blame))
	for i, line := range ann.Blame {
		var recency float32
		if !line.When.IsZero() && !line.Uncommitted && newest.After(oldest) {
			recency = float32(line.When.Sub(oldest)) / float32(newest.Sub(oldest))
		}
		blame[i] = editor.GitBlameLine{
			Email:       line.Email,
			Recency:     recency,
			Line:        line.Line,
			Hash:        line.Hash,
			ShortHash:   line.ShortHash,
			Author:      line.Author,
			When:        line.When,
			Subject:     line.Subject,
			Uncommitted: line.Uncommitted,
		}
	}
	return editorGitProjection{HeadContent: ann.HeadContent, Hunks: ann.Hunks, Blame: blame, Conflicted: ann.Conflicted}
}
