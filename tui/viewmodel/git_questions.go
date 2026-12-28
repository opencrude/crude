package viewmodel

import (
	"context"
	"fmt"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/usertext"
)

const (
	gitQuestionOverlay ui.OverlayID = "git-question"
	gitFormOverlay     ui.OverlayID = "git-form"

	gitFormID ui.ComponentID = "git-form/form"

	actionGitFormSubmit string = "git-form.submit"
	actionGitFormCancel string = "git-form.cancel"
)

// gitQuestion is one decision about a repository. Every Git action that needs
// one asks it in the same dialog: what happens, to what, and the answers. A
// menu offers things to do; it never stands in for a question.
type gitQuestion struct {
	title    string // the action
	question string
	facts    []string // what the decision is about, one on a row
	total    int      // the number of facts, when facts has only the first ones
	note     string   // what happens, in a sentence or two
	// danger marks an answer that takes something away. The focus then
	// starts on Cancel.
	danger  bool
	answers []gitAnswer
	// current reports that the repository is still the one of the question.
	current func() bool
}

type gitAnswer struct {
	label  string
	danger bool
	run    func() tea.Cmd
}

// gitQuestionFacts is the most rows of facts before the rest is counted.
const gitQuestionFacts = 8

func (m *App) askGit(q gitQuestion) {
	if m.overlayHost == nil || q.current != nil && !q.current() {
		return
	}
	facts, total := q.facts, max(q.total, len(q.facts))
	if len(facts) > gitQuestionFacts {
		facts = facts[:gitQuestionFacts-1]
	}
	detail := strings.Join(facts, "\n")
	if rest := total - len(facts); rest > 0 {
		detail += fmt.Sprintf("\nand %d more", rest)
	}
	if q.note != "" {
		if detail != "" {
			detail += "\n\n"
		}
		detail += q.note
	}
	severity, focused := ui.ConfirmPromptQuestion, 0
	if q.danger {
		severity, focused = ui.ConfirmPromptWarning, len(q.answers)
	}
	buttons := make([]ui.ConfirmButtonSpec, 0, len(q.answers)+1)
	for i, answer := range q.answers {
		action := ui.ConfirmActionAuto // a second way, in the quiet style
		switch {
		case answer.danger:
			action = ui.ConfirmActionDiscard
		case i == 0:
			action = ui.ConfirmActionYes
		}
		buttons = append(buttons, ui.ConfirmButtonSpec{Label: answer.label, ActionID: action})
	}
	buttons = append(buttons, ui.ConfirmButtonSpec{Label: "Cancel", ActionID: ui.ConfirmActionCancel})
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: q.title, Question: q.question, Detail: detail, Severity: severity,
		Width: min(68, max(36, m.width-4)), DetailMaxLines: max(4, m.height-9), FocusedIndex: focused, Buttons: buttons})
	m.openOneShotConfirm(gitQuestionOverlay, frame, func(index int) tea.Cmd {
		if index >= len(q.answers) {
			return nil
		}
		if q.current != nil && !q.current() {
			m.gitRefused("Git did not start", gitrepo.ErrReviewStale)
			return nil
		}
		return q.answers[index].run()
	})
}

// gitFormSpec is a Git action that needs several values together.
type gitFormSpec struct {
	title, submit string
	model         *ui.FormModel
	// run starts the action. Its error keeps the form open and says why.
	run func(*ui.FormModel) error
}

type gitForm struct {
	*ui.FormDialog
	spec gitFormSpec
}

func (m *App) openGitForm(spec gitFormSpec) {
	if m.overlayHost == nil {
		return
	}
	body := &gitForm{spec: spec, FormDialog: ui.NewFormDialog(m.Theme, ui.FormDialogSpec{
		ID: "git-form/body", FormID: gitFormID, BarID: "git-form/actions", ErrorID: "git-form/error",
		Model: spec.model, Commit: actionGitFormSubmit, Cancel: actionGitFormCancel, HideDescriptions: true,
		Buttons: []ui.ActionBarButton{
			{ID: "git-form/submit", Label: spec.submit, Action: actionGitFormSubmit, Enabled: true, Variant: ui.VariantPrimary},
			{ID: "git-form/cancel", Label: "Cancel", Action: actionGitFormCancel, Enabled: true, Variant: ui.VariantSecondary},
		},
	})}
	w, h := min(74, max(1, m.width-4)), max(1, m.height-2)
	frame := ui.NewWindowFrameWidget(m.Theme, "git-form/frame", ui.FrameDialog, spec.title, body, nil, false, w, h)
	h = frame.Frame().Measure(ui.LayoutContext{}, ui.Loose(w, h)).H
	body.SetFocusHandler(frame.Host().Focus)
	frame.Host().Focus(gitFormID)
	window := wm.NewFloatingWindow(string(gitFormOverlay), "", frame, w, h, wm.WithDecoration(false), wm.WithMovable(true), wm.WithResizable(true),
		wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(window, m.width, m.height)
	m.overlayHost.Open(gitFormOverlay, window, ui.ModalDialogPolicy(), nil)
}

func (m *App) handleGitForm(action string) tea.Cmd {
	window := m.overlayHost.Window(gitFormOverlay)
	if window == nil {
		return nil
	}
	if action == actionGitFormSubmit {
		frame, _ := window.Content.(*ui.WindowFrameWidget)
		form, ok := frame.Body().(*gitForm)
		if !ok {
			return nil
		}
		if err := form.spec.run(form.spec.model); err != nil {
			form.SetError(usertext.ReasonOr(err, "Check the values, then try again."))
			window.MarkContentDirty()
			return nil
		}
	}
	m.overlayHost.Close(gitFormOverlay)
	return nil
}

// openGitMenu offers things to do or to choose from. Esc and a click outside
// close it, so it has no row for that.
func (m *App) openGitMenu(title string, items []ui.ContextMenuItem) {
	m.openContextMenuState(m.gitMenuAnchor(), &ui.ContextMenuState{Title: title, Sections: []ui.ContextMenuSection{{SectionLabel: title, Items: items}}})
}

// gitMenuAnchor is the place of a menu that no control on the screen owns: the
// top middle, where the command palette opens too.
func (m *App) gitMenuAnchor() tea.Mouse {
	return tea.Mouse{X: max(0, m.width/2-24), Y: m.shellTopRow()}
}

// startGitCheckout switches the branch. The person already chose it, and Git
// takes uncommitted changes along when it can. Only when the switch would
// overwrite them does Crude ask what to do with them.
func (m *App) startGitCheckout(branch gitrepo.BranchSummary) {
	snapshot := m.git.panel.Snapshot()
	owner, seq := m.workspaces.switchGen.Load(), m.git.repositoryGen
	run := m.sourceControlMutation("Switched to "+branch.Name, nil, func(ctx context.Context, service shellport.GitService) error {
		current, err := service.Snapshot(ctx)
		if err != nil {
			return err
		}
		if current.Head != snapshot.Head || current.RepositoryRoot != snapshot.RepositoryRoot {
			return gitrepo.ErrReviewStale
		}
		return service.Checkout(ctx, branch.Name)
	})
	m.startSourceControlMutation(func() tea.Msg {
		msg := run()
		result, ok := msg.(sourceControlResultMsg)
		if ok && !result.completed && !branch.Remote && branch.Tip != "" {
			if files := gitrepo.SwitchBlockers(result.err); len(files) > 0 {
				result.ask = func() { m.askGitSwitchWithChanges(snapshot, branch, files, owner, seq) }
			}
			return result
		}
		return msg
	})
}

func (m *App) askGitSwitchWithChanges(snapshot gitrepo.Snapshot, branch gitrepo.BranchSummary, files []string, owner, seq uint64) {
	m.askGit(gitQuestion{
		title: "Switch to " + branch.Name, question: "Set your changes aside to switch?", facts: files,
		note:    "These files are also different on " + branch.Name + ". Crude puts your changes back after the switch, and a stash keeps a copy.",
		current: func() bool { return seq == m.git.repositoryGen && m.gitPushCurrent(owner, snapshot.RepositoryRoot) },
		answers: []gitAnswer{{label: "Set aside and switch", run: func() tea.Cmd {
			return m.sourceControlMutation("Switched to "+branch.Name, nil, func(ctx context.Context, service shellport.GitService) error {
				return switchGitWithChanges(ctx, service, snapshot, branch)
			})
		}}},
	})
}

// switchGitWithChanges stashes the changes that the person saw, switches, and
// puts them back.
func switchGitWithChanges(ctx context.Context, service shellport.GitService, snapshot gitrepo.Snapshot, branch gitrepo.BranchSummary) error {
	switcher, ok := service.(shellport.GitReviewedSwitch)
	if !ok {
		return usertext.InputError("This repository cannot set changes aside. Commit or stash them first.")
	}
	current, err := service.Snapshot(ctx)
	if err != nil {
		return err
	}
	if current.Head != snapshot.Head || current.Branch != snapshot.Branch || current.RepositoryRoot != snapshot.RepositoryRoot {
		return gitrepo.ErrReviewStale
	}
	plan := gitrepo.BranchSwitch{SourceID: current.SourceID, From: current.Branch, Head: current.Head, To: branch.Name, Tip: branch.Tip, FromDetached: current.Detached}
	if plan.ChangesToken, err = switcher.ReviewSwitchChanges(ctx, current.Changes); err != nil {
		return err
	}
	stash, err := switcher.SwitchReviewed(ctx, plan)
	if err != nil || stash == "" {
		return err
	}
	return switcher.RestoreSwitchChanges(ctx, plan, stash)
}
