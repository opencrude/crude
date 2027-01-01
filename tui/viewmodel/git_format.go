package viewmodel

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/workspace"
	"crude/workspace/gitrepo"
)

// A formatter never stages its own output. If it changes the proposed files,
// the person reviews the new bytes in Changes before a new commit request.
type gitFormatResult struct {
	job     *formatJob
	current func() bool
	result  workspace.FormatProjectResult
	next    func() tea.Cmd
	err     error
}

func (m *App) formatBeforeCommit() bool {
	if m.ws == nil {
		return false
	}
	v := m.ws.LoadAppSettings().Git.FormatBeforeCommit
	return v != nil && *v
}

func (m *App) formatGitFiles(target gitRefTarget, request gitpanel.CommitRequest, next func() tea.Cmd) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	current := func() bool { return m.gitRefTargetCurrent(target) }
	if next != nil {
		commit := next
		next = func() tea.Cmd {
			now, ok := m.git.panel.CommitRequest()
			if !ok || !sameFormatRequest(now, request) {
				m.gitRefused("Could not commit", gitrepo.ErrReviewStale)
				return nil
			}
			return commit()
		}
		now, ok := m.git.panel.CommitRequest()
		if !ok || !sameFormatRequest(now, request) {
			m.gitRefused("Could not format files", gitrepo.ErrReviewStale)
			return nil
		}
	}
	return m.formatGitSelection([]gitGroupRow{{root: target.root, commitPaths: request.Paths}}, current, next)
}

// Collect the selected paths in one transaction. If a single checkout needs
// edits, stop before committing any of the reviewed indexes.
func (m *App) formatGitSelection(rows []gitGroupRow, current func() bool, next func() tea.Cmd) tea.Cmd {
	if !current() {
		return nil
	}
	if !m.ws.AnalysisSettings().Trusted() {
		return m.openWorkspaceTrustPrompt()
	}
	if m.git.panel.Writing() || m.editor.projectFormatting != nil || m.git.panel.RemoteBusy() != "" {
		m.gitRefused("Could not format files", errors.New("wait for the current action to finish"))
		return nil
	}
	port, err := gitPort[shellport.SelectedFormatter](m.ws)
	if err != nil {
		m.gitRefused("Could not format files", err)
		return nil
	}
	workspaceRoot := m.ws.RootPath()
	job := &formatJob{generation: m.workspaces.switchGen.Load(), git: true}
	m.editor.projectFormatting = job
	m.git.panel.SetBusy("Formatting")
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		msg := gitFormatResult{job: job, current: current, next: next}
		var paths []string
		for _, row := range rows {
			if len(row.commitPaths) == 0 {
				msg.err = errors.New("select the files to commit first")
				return msg
			}
			for _, name := range row.commitPaths {
				if !filepath.IsLocal(filepath.FromSlash(name)) || strings.ContainsAny(name, `\:`) {
					msg.err = errors.New("choose a file in this repository")
					return msg
				}
				rel, err := filepath.Rel(workspaceRoot, filepath.Join(row.root, filepath.FromSlash(name)))
				if err != nil || !filepath.IsLocal(rel) {
					msg.err = errors.New("open this repository as a workspace to format its files")
					return msg
				}
				paths = append(paths, filepath.ToSlash(rel))
			}
		}
		msg.result, msg.err = port.FormatSelectedFiles(ctx, paths)
		return msg
	})
}

func (m *App) applyGitFormat(msg gitFormatResult) tea.Cmd {
	if !m.finishFormat(msg.job) {
		return nil
	}
	if m.git.panel != nil {
		m.git.panel.SetBusy("")
	}
	if !m.gitAnswer(msg.current(), "Could not format files", msg.err) {
		return nil
	}
	if msg.result.Changed > 0 {
		m.Feedback.NotifyInfo("Formatted " + gitCountNoun(msg.result.Changed, "file") + ". Review and stage your changes.")
		return m.refreshSourceControl()
	}
	if msg.result.SkippedOpen > 0 {
		m.Feedback.NotifyInfo("Open files were not formatted. Use Format Document in the editor.")
	}
	if msg.next == nil {
		if msg.result.SkippedUnreadable > 0 {
			m.Feedback.NotifyInfo("Crude skipped files that it could not read as text.")
		} else if msg.result.SkippedOpen == 0 {
			m.Feedback.NotifyInfo("No formatting changes.")
		}
		return nil
	}
	if !m.ws.AnalysisSettings().Trusted() {
		return m.openWorkspaceTrustPrompt()
	}
	return msg.next()
}

func sameFormatRequest(a, b gitpanel.CommitRequest) bool {
	return a.Head == b.Head && a.Message == b.Message && a.Amend == b.Amend &&
		slices.Equal(a.Paths, b.Paths) && slices.Equal(a.Stage, b.Stage) && slices.Equal(a.Changes, b.Changes)
}
