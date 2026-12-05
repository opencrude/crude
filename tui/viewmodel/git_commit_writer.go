package viewmodel

import (
	"context"
	"errors"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/workspace"
)

// gitCommitWriteTimeout bounds one Errand draft, including slow first tokens.
const gitCommitWriteTimeout = 2 * time.Minute

// gitCommitDeltaMsg carries streamed draft text; gitCommitWrittenMsg ends a run.
type gitCommitDeltaMsg struct {
	sequence uint64
	text     string
}

type gitCommitWrittenMsg struct {
	sequence   uint64
	message    string
	err        error
	snapshot   *gitrepo.Snapshot
	refreshErr error
}

var errGitCommitWriteStopped = errors.New("generation stopped · your previous draft is restored")

// startCommitMessageWriter asks Errand for a message describing exactly what
// Commit would record. The model and account are resolved here, on the update
// goroutine; only repository reads and the request run in the background.
func (m *App) startCommitMessageWriter(request gitpanel.GenerateRequest) tea.Cmd {
	if m.git.panel == nil || m.git.panel.Writing() || m.ws == nil {
		return nil
	}
	m.cancelGitChangesPreparation()
	var writer shellport.CommitMessageWriter
	var err error
	if m.git.repository != "" {
		writer, err = m.ws.(shellport.GitRepositorySafety).PrepareCommitMessageWriterAt(m.git.repository)
	} else {
		writer, err = m.ws.PrepareCommitMessageWriter()
	}
	if err != nil {
		m.git.panel.SetError(err)
		return nil
	}
	m.git.commitWriteSequence++
	sequence := m.git.commitWriteSequence
	ctx, cancel := context.WithTimeout(context.Background(), gitCommitWriteTimeout)
	m.git.commitWriteCancel = cancel
	m.git.panel.BeginWriting()
	bus := m.eventBus
	git := m.gitPanelService()
	return func() tea.Msg {
		defer cancel()
		message, err := writer.Write(ctx, request.StageAll, func(token string) {
			if bus != nil && token != "" {
				bus.Send(gitCommitDeltaMsg{sequence: sequence, text: token})
			}
		})
		if errors.Is(err, context.Canceled) {
			err = errGitCommitWriteStopped
		}
		result := gitCommitWrittenMsg{sequence: sequence, message: message, err: err}
		if errors.Is(err, workspace.ErrGitNoChanges) {
			snapshot, refreshErr := git.Snapshot(ctx)
			result.refreshErr = refreshErr
			if refreshErr == nil {
				result.snapshot = &snapshot
			}
		}
		return result
	}
}

func (m *App) stopCommitMessageWriter() {
	if m.git.commitWriteCancel != nil {
		m.git.commitWriteCancel()
		m.git.commitWriteCancel = nil
	}
}

func (m *App) applyCommitMessageDelta(msg gitCommitDeltaMsg) {
	if msg.sequence == m.git.commitWriteSequence && m.git.panel != nil {
		m.git.panel.AppendWriting(msg.text)
	}
}

func (m *App) applyCommitMessageWritten(msg gitCommitWrittenMsg) tea.Cmd {
	if msg.sequence != m.git.commitWriteSequence || m.git.panel == nil {
		return nil
	}
	m.git.commitWriteCancel = nil
	if msg.snapshot != nil {
		m.presentGitSnapshot(*msg.snapshot)
	}
	m.git.panel.FinishWriting(msg.message, msg.err)
	if errors.Is(msg.err, workspace.ErrGitNoChanges) {
		if msg.refreshErr != nil {
			m.git.panel.SetError(errors.New("Could not read the Git changes. Refresh Git before you generate a message again."))
			m.Feedback.NotifyFailure("Could not read the Git changes", msg.refreshErr)
			return nil
		}
		// The selected changes were committed elsewhere. This is a clean state,
		// not a failed generation: retain the restored draft without an error.
		m.git.panel.SetError(nil)
		return m.prepareGitChangesIfVisible()
	}
	if msg.err == nil && m.Feedback != nil {
		m.Feedback.NotifyInfo("Errand drafted the commit message · review it, then Commit")
	}
	return nil
}
