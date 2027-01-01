package viewmodel

import (
	"context"
	"errors"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/workspace"
)

const gitHelpOverlay ui.OverlayID = "git-explanation"

type gitHelpJob struct {
	target  gitRefTarget
	request workspace.GitHelpRequest
	merge   *gitMergeDialog
	reader  *ui.TextReader
	cancel  context.CancelFunc
}
type gitHelpReply struct {
	job    *gitHelpJob
	answer workspace.GitHelpResult
	err    error
}

// askGitHelp shows exactly which comparison or conflicts the model will see.
func (m *App) askGitHelp(target gitRefTarget, in workspace.GitHelpRequest, merge *gitMergeDialog) {
	title, label, what := "Explain commit", "Explain", "the changes in "+gitRefCommitDetail(in.Commit)
	if in.Base != "" {
		title = "Explain pull"
		what = "the changes from " + gitRefCommitDetail(in.Base) + " to " + gitRefCommitDetail(in.Commit)
	}
	if merge != nil {
		title, label, what = "Suggest a resolution", "Suggest", "the conflicts in "+gitRefStashSubject(in.Conflict)
	}
	note := "Errand sends the selected code to its model. It does not change any files."
	if merge != nil {
		note += " Review its choices before you resolve the file."
	}
	m.askGit(gitQuestion{danger: true, title: title, question: "Ask Errand about " + what + "?", note: note, current: func() bool { return m.gitRefTargetCurrent(target) && (merge == nil || m.liveGitMerge(merge)) }, answers: []gitAnswer{{label: label, run: func() tea.Cmd { return m.startGitHelp(target, title, in, merge) }}}})
}

func (m *App) startGitHelp(target gitRefTarget, title string, in workspace.GitHelpRequest, merge *gitMergeDialog) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	port, err := gitPort[shellport.GitHelp](m.ws)
	if err != nil {
		m.gitRefused(title, err)
		return nil
	}
	m.overlayHost.Close(gitHelpOverlay)
	reader := ui.NewTextReader("git-explanation/reader", ui.NewTokenSet(m.Theme))
	reader.TextArea().SetLinks(false)
	reader.TextArea().SetValue("Waiting for Errand…")
	w, h := min(82, max(1, m.width-4)), min(9, max(1, m.height-4))
	frame := ui.NewWindowFrameWidget(m.Theme, "git-explanation/frame", ui.FrameDialog, title, reader, nil, true, w, h)
	frame.Host().Focus(reader.TextArea().ID())
	win := wm.NewFloatingWindow(string(gitHelpOverlay), "", frame, w, h, wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(true))
	m.placeWindow(win)
	ctx, cancel := context.WithCancel(context.Background())
	job := &gitHelpJob{target: target, request: in, merge: merge, reader: reader, cancel: cancel}
	m.git.help = job
	m.overlayHost.Open(gitHelpOverlay, win, ui.ModalDialogPolicy(), func() {
		job.cancel()
		if m.git.help == job {
			m.git.help = nil
		}
	})
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		ctx, stop := context.WithTimeout(ctx, gitCommitWriteTimeout)
		defer stop()
		answer, err := port.ReviewGit(ctx, target.root, in)
		return gitHelpReply{job: job, answer: answer, err: err}
	})
}

func (m *App) applyGitHelp(msg gitHelpReply) {
	job := msg.job
	if job == nil || m.git.help != job || !m.overlayHost.IsOpen(gitHelpOverlay) {
		return
	}
	if !m.gitRefTargetCurrent(job.target) || job.merge != nil && !m.liveGitMerge(job.merge) {
		m.overlayHost.Close(gitHelpOverlay)
		return
	}
	if msg.err == nil && job.merge != nil {
		m.overlayHost.Close(gitHelpOverlay)
		if !job.merge.resolver.Suggest(job.request.Conflict, job.request.Fingerprint, msg.answer.Choices) {
			m.gitRefused("No suggestion applied", errors.New("no undecided conflict still matches a suggestion"))
			return
		}
		m.git.markMergeDirty()
		m.Feedback.NotifyInfo("Review the suggested choices before you resolve the file.")
		return
	}
	text := msg.answer.Text
	if msg.err != nil {
		text = gitReason(msg.err)
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
	area := job.reader.TextArea()
	area.SetValue(text)
	area.SetCursorFlat(0)
	win := m.overlayHost.Window(gitHelpOverlay)
	w, h := win.Size()
	// Keep the original reading position for a short response. Let longer
	// explanations use more space, but respect a user-resized window.
	if h == 9 && !win.Pinned() {
		rows := area.VisualLineCount(max(1, w-7))
		if height := min(22, m.height-4, rows+6); height > h {
			win.SetSize(w, height)
			m.placeWindow(win)
		}
	}
	win.MarkContentDirty()
}
