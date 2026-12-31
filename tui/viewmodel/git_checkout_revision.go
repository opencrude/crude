package viewmodel

import (
	"context"
	"errors"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

type gitRevisionCheckoutMsg struct {
	target   gitRefTarget
	switcher shellport.GitReviewedSwitch
	plan     gitrepo.BranchSwitch
	subject  string
	err      error
}

const gitRevisionCheckoutOverlay ui.OverlayID = "git-revision-checkout"

func (m *App) readRevisionCheckout(target gitRefTarget, ref string) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := gitRevisionCheckoutMsg{target: target}
		service, snap, err := loadGitGroupSnapshot(ctx, target.port, target.root)
		if err != nil {
			msg.err = err
			return msg
		}
		if err = gitGroupClean(snap); err != nil {
			msg.err = err
			return msg
		}
		history, ok := service.(shellport.GitHistory)
		msg.switcher, _ = service.(shellport.GitReviewedSwitch)
		if !ok || msg.switcher == nil {
			msg.err = errors.New("revision checkout is unavailable")
			return msg
		}
		page, err := history.Log(ctx, gitrepo.LogQuery{Ref: ref, Limit: 1})
		if err != nil {
			msg.err = err
			return msg
		}
		if len(page.Entries) != 1 || page.RepositoryRoot != target.root {
			msg.err = gitrepo.ErrReviewStale
			return msg
		}
		entry := page.Entries[0]
		msg.subject = entry.Subject
		msg.plan = gitrepo.BranchSwitch{SourceID: snap.SourceID, From: snap.Branch, Head: snap.Head, FromDetached: snap.Detached, ToDetached: true, To: "detached@" + entry.ShortHash, Tip: entry.Hash}
		return msg
	})
}

func (m *App) applyRevisionCheckout(msg gitRevisionCheckoutMsg) {
	if !m.gitAnswer(m.gitRefTargetCurrent(msg.target), "Could not check out the commit", msg.err) {
		return
	}
	label := gitRefCommitDetail(msg.plan.Tip)
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Check out commit", Question: "Check out commit " + label + "?",
		Detail:   gitRefStashSubject(msg.subject) + "\nYou will not be on a branch. Create a branch to keep new commits.",
		Severity: ui.ConfirmPromptWarning, Width: min(72, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: "Check out", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.openOneShotConfirm(gitRevisionCheckoutOverlay, frame, func(index int) tea.Cmd {
		if index != 0 {
			return nil
		}
		if !m.gitRefTargetCurrent(msg.target) {
			m.gitRefused("Could not check out the commit", gitrepo.ErrReviewStale)
			return nil
		}
		if m.EditorState != nil {
			for _, tab := range m.EditorState.Tabs {
				if tab != nil && tab.Editor != nil && tab.Editor.Modified() {
					m.gitRefused("Could not check out the commit", errors.New("save open files before checking out a revision"))
					return nil
				}
			}
		}
		return m.runGitRemote("Check out", "Checked out "+label, func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
			_, err := msg.switcher.SwitchReviewed(ctx, msg.plan)
			return gitrepo.SyncResult{}, err
		})
	})
}

func (m *App) promptRevisionCheckout(target gitRefTarget) {
	m.openActionPrompt(ui.TextPromptGeneric, "Review", "Check out revision", "Enter a tag or commit. Review it before switching.", "", func(value string) error {
		value = strings.TrimSpace(value)
		if value == "" {
			return errors.New("enter a tag or commit")
		}
		if !m.gitRefTargetCurrent(target) {
			return gitrepo.ErrReviewStale
		}
		m.runDetachedAsyncCmd(m.readRevisionCheckout(target, value))
		return nil
	})
}
