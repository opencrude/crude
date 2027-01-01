package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreclient"
	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

type gitGroupKind string

const (
	gitGroupUpdate   gitGroupKind = "Update"
	gitGroupCheckout gitGroupKind = "Check out"
	gitGroupCommit   gitGroupKind = "Commit"
	gitGroupPush     gitGroupKind = "Push"

	gitGroupConfirmOverlay ui.OverlayID = "git-group-confirm"
)

type gitGroupTarget struct {
	updateMethod                     gitrepo.PullStrategy
	owner, generation, repositoryGen uint64
	kind                             gitGroupKind
	port                             shellport.GitRepositories
	message                          string
	signOff                          bool // signsOffCommits when the message was entered
}

type gitGroupRow struct {
	root, label    string
	snapshot       gitrepo.Snapshot
	remotes        []gitrepo.Remote
	remote, branch string
	preview        gitrepo.PushPreview
	switchToken    string
	commitToken    string
	commitPaths    []string
	err            error
}

type gitGroupPlanMsg struct {
	target     gitGroupTarget
	waiting    *ui.ContextMenuState
	rows       []gitGroupRow
	pushReview bool
}

type gitGroupOutcome struct {
	label, state string
	err          error
}

type gitGroupResultMsg struct {
	remote   sourceControlResultMsg
	outcomes []gitGroupOutcome
	rows     []gitGroupRow
	kind     gitGroupKind
	message  string
}

func (m *App) gitGroupMenuItems(msg gitRepositoriesMsg) []ui.ContextMenuItem {
	return m.gitGroupItems(msg, func(kind gitGroupKind) string {
		switch kind {
		case gitGroupCheckout:
			return "Check out branches…"
		case gitGroupCommit:
			return "Commit staged changes in repositories…"
		}
		return string(kind) + " repositories…"
	}, func(target gitGroupTarget) { m.openGitGroupSelection(target, msg.roots) })
}

// gitCheckedRepositoryItems are the same actions for the repositories that
// the person checked in the list: the choice is made, the review comes next.
func (m *App) gitCheckedRepositoryItems(msg gitRepositoriesMsg) []ui.ContextMenuItem {
	return m.gitGroupItems(msg, func(kind gitGroupKind) string {
		switch kind {
		case gitGroupCheckout:
			return "Check out branches…"
		case gitGroupCommit:
			return "Commit staged changes…"
		}
		return fmt.Sprintf("%s %d repositories…", kind, len(msg.roots))
	}, func(target gitGroupTarget) { m.loadGitGroup(target, m.gitGroupRows(msg.roots), false) })
}

func (m *App) gitGroupRows(roots []string) []gitGroupRow {
	rows := make([]gitGroupRow, len(roots))
	for i, root := range roots {
		rows[i] = gitGroupRow{root: root, label: m.gitGroupRootLabel(root)}
	}
	return rows
}

func (m *App) gitGroupItems(msg gitRepositoriesMsg, label func(gitGroupKind) string, start func(gitGroupTarget)) []ui.ContextMenuItem {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || len(msg.roots) < 2 {
		return nil
	}
	items := make([]ui.ContextMenuItem, 0, 4)
	for _, option := range []struct {
		kind gitGroupKind
		icon ui.ActionIcon
	}{{gitGroupUpdate, ui.PullIcon}, {gitGroupCheckout, ui.BranchIcon}, {gitGroupCommit, ui.CommitIcon}, {gitGroupPush, ui.PushIcon}} {
		items = append(items, ui.ContextMenuItem{Label: label(option.kind), Mark: m.menuMark(option.icon), Action: func() {
			if msg.owner != m.workspaces.switchGen.Load() || msg.sequence != m.git.repositoryGen || m.git.panel == nil {
				return
			}
			m.git.groupGen++
			target := gitGroupTarget{owner: msg.owner, generation: m.git.groupGen, repositoryGen: msg.sequence, kind: option.kind, port: port}
			start(target)
		}})
	}
	return items
}

func (m *App) gitGroupCurrent(target gitGroupTarget) bool {
	return target.owner == m.workspaces.switchGen.Load() && target.generation == m.git.groupGen &&
		target.repositoryGen == m.git.repositoryGen && m.git.panel != nil && m.overlayHost != nil
}

func (m *App) openGitGroupMenu(title string, sections []ui.ContextMenuSection, cursor int) *ui.ContextMenuState {
	menu := &ui.ContextMenuState{Title: title, Sections: sections, Cursor: cursor}
	m.openMenuFor(ui.Rect{}, menu)
	return menu
}

func (m *App) openGitGroupSelection(target gitGroupTarget, roots []string) {
	rows := make([]gitSelectionRow, len(roots))
	for i, root := range roots {
		rows[i] = gitSelectionRow{id: root, label: m.gitGroupRootLabel(root), search: filepath.ToSlash(root)}
	}
	m.openGitSelection(gitSelection{
		title: string(target.kind) + ": select repositories", search: "Find a repository by path", empty: "No repositories",
		one: "repository", many: "repositories", rows: rows,
		current: func() bool { return m.gitGroupCurrent(target) },
		submit: func(roots []string) {
			m.loadGitGroup(target, m.gitGroupRows(roots), false)
		},
	})
}

func (m *App) gitGroupRootLabel(root string) string {
	if rel, err := filepath.Rel(m.ws.RootPath(), root); err == nil && filepath.IsLocal(rel) && rel != "." {
		return gitRefStashSubject(rel)
	}
	return gitRefStashSubject(root)
}

func loadGitGroupSnapshot(ctx context.Context, port shellport.GitRepositories, root string) (shellport.GitService, gitrepo.Snapshot, error) {
	service, err := port.ResolveGitRepository(root)
	if err != nil {
		return nil, gitrepo.Snapshot{}, err
	}
	if service == nil {
		return nil, gitrepo.Snapshot{}, errors.New("Git repository is unavailable")
	}
	snapshot, err := service.Snapshot(ctx)
	if err == nil && snapshot.RepositoryRoot != root {
		err = errors.New("the repository moved. Open Git repositories and try again")
	}
	return service, snapshot, err
}

func (m *App) loadGitGroup(target gitGroupTarget, rows []gitGroupRow, pushReview bool) {
	if !m.gitGroupCurrent(target) || len(rows) == 0 {
		return
	}
	waiting := m.openGitGroupMenu("Read Git repositories", []ui.ContextMenuSection{{SectionLabel: "Reading selected repositories…", Items: []ui.ContextMenuItem{{Label: "Cancel"}}}}, 0)
	rows = slices.Clone(rows)
	ctx, cancel := context.WithCancel(context.Background())
	waiting.OnClose = cancel
	m.runDetachedAsyncCmd(m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		readGitRepositories(ctx, len(rows), func(ctx context.Context, i int) {
			readGitGroupRow(ctx, target, &rows[i], pushReview)
		})
		return gitGroupPlanMsg{target: target, waiting: waiting, rows: rows, pushReview: pushReview}
	}))
}

func readGitGroupRow(ctx context.Context, target gitGroupTarget, row *gitGroupRow, pushReview bool) {
	if row.err = ctx.Err(); row.err != nil {
		return
	}
	service, snapshot, err := loadGitGroupSnapshot(ctx, target.port, row.root)
	if err != nil {
		row.err = err
		return
	}
	if pushReview && !gitGroupSameCheckout(row.snapshot, snapshot) {
		row.err = errors.New("the current branch or commit changed. Start the push review again")
		return
	}
	if target.kind == gitGroupCheckout && row.branch != "" && row.snapshot.RepositoryRoot != "" &&
		(snapshot.Head != row.snapshot.Head || snapshot.Branch != row.snapshot.Branch ||
			gitGroupBranchTip(snapshot, row.branch) != gitGroupBranchTip(row.snapshot, row.branch)) {
		row.err = gitrepo.ErrReviewStale
		return
	}
	row.snapshot = snapshot
	if target.kind == gitGroupCommit {
		review, err := gitGroupCommitReview(ctx, service, snapshot)
		row.err = err
		if err == nil {
			row.commitToken = review.Fingerprint
			for _, comparison := range review.Comparisons {
				row.commitPaths = append(row.commitPaths, comparison.Path)
			}
		}
		return
	}
	if target.kind == gitGroupCheckout {
		switcher, ok := service.(shellport.GitReviewedSwitch)
		switch {
		case !ok:
			row.err = errors.New("reviewed branch switching is unavailable")
		case snapshot.Operation != "" || len(snapshot.ConflictedPaths()) != 0:
			row.err = errors.New("finish the current Git operation before switching branches")
		case row.branch != "" && gitGroupBranchTip(snapshot, row.branch) == "":
			row.err = gitrepo.ErrReviewStale
		case len(gitGroupLocalBranches(snapshot)) == 0:
			row.err = errors.New("create a local branch before checking out branches")
		case len(snapshot.Changes) != 0:
			row.switchToken, row.err = switcher.ReviewSwitchChanges(ctx, snapshot.Changes)
			if row.err == nil && row.switchToken == "" {
				row.err = gitrepo.ErrReviewStale
			}
		}
		return
	}
	if target.kind != gitGroupPush {
		row.err = gitGroupClean(snapshot)
		if target.updateMethod.AutoStash() && snapshot.Operation == "" && len(snapshot.ConflictedPaths()) == 0 {
			row.err = nil
			row.switchToken = ""
			if len(snapshot.Changes) != 0 {
				switcher, ok := service.(shellport.GitReviewedSwitch)
				if !ok {
					row.err = gitrepo.ErrReviewStale
				} else {
					row.switchToken, row.err = switcher.ReviewSwitchChanges(ctx, snapshot.Changes)
				}
			}
		}
		if row.err == nil && target.kind == gitGroupUpdate {
			row.remote, row.branch = gitGroupUpstream(snapshot)
			if _, ok := service.(shellport.GitRemoteSelection); !ok || row.remote == "" {
				row.err = errors.New("Set a remote upstream branch before updating")
			}
		}
		return
	}
	remotes, ok := service.(shellport.GitRemoteSelection)
	if !ok {
		row.err = errors.New("Push is unavailable for this repository")
		return
	}
	if !pushReview {
		if snapshot.Head == "" || !slices.Contains(gitGroupLocalBranches(snapshot), snapshot.Branch) {
			row.err = errors.New("check out a branch with commits before you push")
			return
		}
		row.remotes, row.err = remotes.Remotes(ctx)
		if row.err == nil && len(row.remotes) == 0 {
			row.err = errors.New("add a remote before pushing")
		}
		return
	}
	row.preview, row.err = remotes.PreviewPush(ctx, row.remote, row.branch, false)
	if row.err == nil && (row.preview.Head != snapshot.Head || row.preview.LocalBranch != snapshot.Branch || row.preview.Remote != row.remote || row.preview.Branch != row.branch || row.preview.SetUpstream || row.preview.Token == "") {
		row.err = gitrepo.ErrPushPreviewStale
	}
}

func gitGroupCommitReview(ctx context.Context, service shellport.GitService, snapshot gitrepo.Snapshot) (gitrepo.CommitReview, error) {
	if snapshot.Operation != "" {
		return gitrepo.CommitReview{}, errors.New("finish the current Git operation before committing here")
	}
	if len(snapshot.StagedPaths()) == 0 {
		return gitrepo.CommitReview{}, errors.New("stage changes before committing here")
	}
	committer, ok := service.(shellport.GitReviewedCommit)
	if !ok {
		return gitrepo.CommitReview{}, errors.New("this repository does not support reviewed commits")
	}
	review, err := committer.ReviewCommit(ctx)
	if err != nil {
		return gitrepo.CommitReview{}, err
	}
	if review.RepositoryRoot != snapshot.RepositoryRoot || review.Head != snapshot.Head || review.Fingerprint == "" || len(review.Comparisons) == 0 {
		return gitrepo.CommitReview{}, gitrepo.ErrReviewStale
	}
	return review, nil
}

func gitGroupClean(snapshot gitrepo.Snapshot) error {
	switch {
	case snapshot.Operation != "":
		return errors.New("finish or stop the Git operation that is open, then try again")
	case len(snapshot.Changes) != 0:
		return errors.New("commit or stash your changes, then try again")
	}
	return nil
}

func gitGroupSameCheckout(before, current gitrepo.Snapshot) bool {
	return before.SourceID == current.SourceID && before.Head == current.Head && before.Branch == current.Branch
}

func gitGroupUpstream(snapshot gitrepo.Snapshot) (remote, branch string) {
	if !slices.Contains(gitGroupLocalBranches(snapshot), snapshot.Branch) {
		return "", ""
	}
	for _, name := range snapshot.Remotes {
		if ref, ok := strings.CutPrefix(snapshot.Upstream, name+"/"); ok && ref != "" && len(name) > len(remote) {
			remote, branch = name, ref
		}
	}
	return remote, branch
}

func gitGroupLocalBranches(snapshot gitrepo.Snapshot) []string {
	var names []string
	for _, b := range snapshot.Branches {
		if !b.Remote && b.Name != "" {
			names = append(names, b.Name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func gitGroupSharedBranches(rows []gitGroupRow) []string {
	if len(rows) == 0 {
		return nil
	}
	shared := gitGroupLocalBranches(rows[0].snapshot)
	for _, row := range rows[1:] {
		names := gitGroupLocalBranches(row.snapshot)
		shared = slices.DeleteFunc(shared, func(branch string) bool { return !slices.Contains(names, branch) })
	}
	return shared
}

func (m *App) applyGitGroupPlan(msg gitGroupPlanMsg) {
	if !m.gitGroupCurrent(msg.target) || m.LastContextMenu != msg.waiting || m.overlayHost.Top() == nil || m.overlayHost.Top().ID != ui.OverlayContextMenu {
		return
	}
	for _, row := range msg.rows {
		if row.err != nil {
			m.openGitGroupReview(msg.target, msg.rows)
			return
		}
	}
	switch {
	case msg.target.kind == gitGroupCheckout && len(msg.rows) > 0 && msg.rows[0].branch != "":
		m.openGitGroupReview(msg.target, msg.rows)
	case msg.target.kind == gitGroupCheckout:
		m.openGitGroupCheckoutMode(msg.target, msg.rows)
	case msg.target.kind == gitGroupPush && !msg.pushReview:
		m.openGitGroupPushRemote(msg.target, msg.rows, 0)
	default:
		m.openGitGroupReview(msg.target, msg.rows)
	}
}

func (m *App) openGitGroupCheckoutMode(target gitGroupTarget, rows []gitGroupRow) {
	if !m.gitGroupCurrent(target) {
		return
	}
	shared := gitGroupSharedBranches(rows)
	items := []ui.ContextMenuItem{{Label: "Choose a branch for each repository…", Action: func() {
		m.openGitGroupCheckoutBranches(target, rows, 0, nil)
	}}}
	if len(shared) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No local branch exists in every selected repository", Disabled: true})
	} else {
		items = append(items, ui.ContextMenuItem{Label: "Choose the same branch for all…", Action: func() {
			m.openGitGroupCheckoutBranches(target, rows, 0, shared)
		}})
	}
	m.openGitGroupMenu("Choose branches", []ui.ContextMenuSection{{SectionLabel: "Choose local branches", Items: items}}, 0)
}

func (m *App) openGitGroupCheckoutBranches(target gitGroupTarget, rows []gitGroupRow, index int, shared []string) {
	if !m.gitGroupCurrent(target) {
		return
	}
	if index == len(rows) {
		m.openGitGroupReview(target, rows)
		return
	}
	row := rows[index]
	branches, label := shared, row.label
	if shared == nil {
		branches = gitGroupLocalBranches(row.snapshot)
	} else {
		label = "All selected repositories"
	}
	var items []ui.ContextMenuItem
	for _, branch := range branches {
		detail := ""
		if shared == nil && branch == row.snapshot.Branch {
			detail = "Current branch"
		}
		items = append(items, ui.ContextMenuItem{Label: branch, Detail: detail, Action: func() {
			next := slices.Clone(rows)
			if shared != nil {
				for i := range next {
					next[i].branch = branch
				}
				m.openGitGroupReview(target, next)
				return
			}
			next[index].branch = branch
			m.openGitGroupCheckoutBranches(target, next, index+1, nil)
		}})
	}
	m.openMenuFor(ui.Rect{}, &ui.ContextMenuState{Title: "Choose branch", SearchPlaceholder: "Find a branch", Sections: []ui.ContextMenuSection{{SectionLabel: label, Searchable: true, Items: items}}})
}

func (m *App) openGitGroupPushRemote(target gitGroupTarget, rows []gitGroupRow, index int) {
	if !m.gitGroupCurrent(target) {
		return
	}
	if index == len(rows) {
		m.loadGitGroup(target, rows, true)
		return
	}
	row := rows[index]
	var items []ui.ContextMenuItem
	for _, remote := range row.remotes {
		items = append(items, ui.ContextMenuItem{Label: remote.Name, Detail: gitRefStashSubject(remote.PushURL), Action: func() {
			if !m.gitGroupCurrent(target) {
				return
			}
			initial := row.snapshot.Branch
			if name, upstream := gitGroupUpstream(row.snapshot); name == remote.Name {
				initial = upstream
			}
			m.openActionPrompt(ui.TextPromptGeneric, "Review", "Push "+row.label, "Destination branch on "+remote.Name, initial, func(value string) error {
				if !m.gitGroupCurrent(target) {
					return errors.New("the repository selection changed. Start the push review again")
				}
				branch := strings.TrimSpace(value)
				if branch == "" {
					return errors.New("enter a destination branch")
				}
				next := slices.Clone(rows)
				next[index].remote, next[index].branch = remote.Name, branch
				m.openGitGroupPushRemote(target, next, index+1)
				return nil
			})
		}})
	}
	m.openGitGroupMenu("Choose push remote", []ui.ContextMenuSection{{SectionLabel: row.label, Items: items}}, 0)
}

func (m *App) openGitGroupReview(target gitGroupTarget, rows []gitGroupRow) {
	if !m.gitGroupCurrent(target) {
		return
	}
	sections := []ui.ContextMenuSection{{SectionLabel: "Review " + strings.ToLower(string(target.kind))}}
	if target.kind == gitGroupUpdate {
		sections[0].Items = append(sections[0].Items, ui.ContextMenuItem{Label: "Update method…", Detail: target.updateLabel(), Action: func() {
			var items []ui.ContextMenuItem
			for _, option := range gitIntegrationChoices(true) {
				switch option.value {
				case gitrepo.PullFastForward, gitrepo.PullMerge, gitrepo.PullRebase, gitrepo.PullMergeStash, gitrepo.PullRebaseStash:
				default:
					continue
				}
				items = append(items, ui.ContextMenuItem{Label: option.label, Action: func() { next := target; next.updateMethod = option.value; m.loadGitGroup(next, rows, false) }})
			}
			m.openGitMenu("Update method", items)
		}})
	}
	ready := true
	for _, row := range rows {
		var lines []string
		switch {
		case row.err != nil:
			ready = false
			lines = []string{row.err.Error()}
		case target.kind == gitGroupUpdate:
			lines = []string{row.snapshot.Branch + " from " + row.remote + "/" + row.branch, target.updateLabel()}
		case target.kind == gitGroupCheckout && row.branch != "":
			lines = []string{"Current branch: " + row.snapshot.Branch, "Check out: " + row.branch, gitRefCommitDetail(gitGroupBranchTip(row.snapshot, row.branch))}
			if row.switchToken != "" && row.branch != row.snapshot.Branch {
				lines = append(lines, "These changes are set aside and put back after the switch. A stash keeps a copy.")
				for _, change := range row.snapshot.Changes {
					lines = append(lines, change.Description+": "+change.Path)
				}
			}
		case target.kind == gitGroupCommit && row.commitToken != "":
			lines = append([]string{"Staged changes on " + row.snapshot.Branch}, row.commitPaths...)
		case target.kind == gitGroupPush && row.preview.Token != "":
			preview := row.preview
			lines = []string{"Local branch: " + preview.LocalBranch, "Commit: " + preview.Head, "Destination: " + preview.Remote + "/" + preview.Branch, "Push URL: " + preview.PushURL}
		default:
			ready = false
			lines = []string{"Not ready to run"}
		}
		sections = append(sections, m.gitGroupTextSection(row.label, lines...))
	}
	if ready {
		sections = append(sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{{Label: string(target.kind) + " selected repositories…", Action: func() {
			// Changes for every repository already has the message.
			if target.kind == gitGroupCommit && target.message == "" {
				m.promptGitGroupCommit(target, rows)
			} else {
				m.confirmGitGroup(target, rows)
			}
		}}}})
	}
	m.openGitGroupMenu("Review "+string(target.kind), sections, 0)
}

func (m *App) gitGroupTextSection(label string, lines ...string) ui.ContextMenuSection {
	// The native menu scrolls. Wrap longer evidence instead of hiding an
	// exact branch, commit or destination URL at the popup's edge.
	width := max(12, min(60, m.width-m.frameInsets().Left-m.frameInsets().Right)-8)
	section := ui.ContextMenuSection{}
	for _, line := range append([]string{label}, lines...) {
		for _, chunk := range rendering.HardWrap(gitRefStashSubject(line), width) {
			section.Items = append(section.Items, ui.ContextMenuItem{Label: chunk, Disabled: true})
		}
	}
	return section
}

func (m *App) promptGitGroupCommit(target gitGroupTarget, rows []gitGroupRow) {
	if !m.gitGroupCurrent(target) {
		return
	}
	m.openActionPrompt(ui.TextPromptGeneric, "Continue", "Commit message", "Enter one message for the selected repositories.", "", func(message string) error {
		if !m.gitGroupCurrent(target) {
			return errors.New("the repository selection changed. Review the commits again")
		}
		target.message, target.signOff = strings.TrimSpace(message), m.signsOffCommits()
		if target.message == "" {
			return errors.New("enter a commit message")
		}
		m.confirmGitGroup(target, rows)
		return nil
	})
}

func (m *App) confirmGitGroup(target gitGroupTarget, rows []gitGroupRow) {
	if !m.gitGroupCurrent(target) || len(rows) == 0 {
		return
	}
	label := string(target.kind)
	detail := "Stop on the first failure. Earlier changes stay in place."
	if target.kind == gitGroupCheckout {
		detail = "If a switch fails, return earlier worktrees to their original branches. Do not overwrite later edits."
	}
	if target.kind == gitGroupCommit {
		detail = "Commit only the reviewed staged files. Stop on the first failure. Earlier commits stay in place.\n\n" + target.message
	}
	if target.kind == gitGroupPush {
		detail = "Push each reviewed commit without force. Do not change upstream branches. Successful pushes stay in place."
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: label + " repositories", Question: gitGroupQuestion(label, len(rows)), Detail: detail,
		Width: min(72, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: label, ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.openOneShotConfirm(gitGroupConfirmOverlay, frame, func(index int) tea.Cmd {
		if index == 0 {
			if target.kind == gitGroupCommit && m.formatBeforeCommit() {
				draft := m.git.panel.Message()
				return m.formatGitSelection(rows, func() bool { return m.gitGroupCurrent(target) }, func() tea.Cmd {
					if draft != m.git.panel.Message() {
						m.gitRefused("Could not commit", gitrepo.ErrReviewStale)
						return nil
					}
					return m.runGitGroup(target, rows)
				})
			}
			return m.runGitGroup(target, rows)
		}
		return nil
	})
}

func gitGroupQuestion(label string, count int) string {
	if count == 1 {
		return label + " the selected repository?"
	}
	return fmt.Sprintf("%s %d selected repositories?", label, count)
}

func (m *App) runGitGroup(target gitGroupTarget, rows []gitGroupRow) tea.Cmd {
	if !m.gitGroupCurrent(target) {
		return nil
	}
	if m.git.panel.Writing() || m.git.panel.RemoteBusy() != "" || m.git.readsInFlight != 0 || m.git.discardPending != nil || m.git.merge != nil || m.overlayHost.IsOpen(gitMessageEditorOverlay) {
		m.gitRefused("Git did not start", errors.New("finish the current Git action and try again"))
		return nil
	}
	if (target.kind == gitGroupCheckout || target.kind == gitGroupUpdate) && m.EditorState != nil {
		for _, tab := range m.EditorState.Tabs {
			if tab != nil && tab.Editor != nil && tab.Editor.Modified() {
				m.gitRefused("Git did not start", errors.New("Save open files before changing branches or updating repositories"))
				return nil
			}
		}
	}
	// Consume the reviewed intent. Repeated clicks cannot reuse the same plan.
	m.git.groupGen++
	rows = slices.Clone(rows)
	outcomes := make([]gitGroupOutcome, len(rows))
	for i, row := range rows {
		outcomes[i] = gitGroupOutcome{label: row.label, state: "Not run"}
	}
	run := m.runGitRemote(string(target.kind), "", func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
		return gitrepo.SyncResult{}, executeGitGroup(ctx, target, rows, outcomes)
	})
	if run == nil {
		return nil
	}
	return func() tea.Msg {
		msg := run().(sourceControlResultMsg)
		return gitGroupResultMsg{remote: msg, outcomes: outcomes, rows: rows, kind: target.kind, message: target.message}
	}
}

func validateGitGroupRow(ctx context.Context, target gitGroupTarget, row gitGroupRow, preflight bool) (shellport.GitService, error) {
	if row.err != nil {
		return nil, row.err
	}
	service, snapshot, err := loadGitGroupSnapshot(ctx, target.port, row.root)
	if err != nil {
		return nil, err
	}
	if !gitGroupSameCheckout(row.snapshot, snapshot) {
		return nil, errors.New("the current branch or commit changed. Review repositories again")
	}
	if target.kind == gitGroupPush {
		return service, nil // PushReviewed revalidates the immutable destination and commit.
	}
	if target.kind == gitGroupCommit {
		if !slices.Equal(row.snapshot.StagedPaths(), snapshot.StagedPaths()) || snapshot.Operation != "" {
			return nil, gitrepo.ErrReviewStale
		}
		if preflight {
			review, err := gitGroupCommitReview(ctx, service, snapshot)
			if err != nil {
				return nil, err
			}
			if review.Fingerprint != row.commitToken {
				return nil, gitrepo.ErrReviewStale
			}
		}
		return service, nil // CommitReviewed revalidates the index and HEAD at use.
	}
	if target.kind == gitGroupCheckout {
		if snapshot.Operation != "" || !gitrepo.SameChangeList(row.snapshot.Changes, snapshot.Changes) {
			return nil, gitrepo.ErrReviewStale
		}
		if row.switchToken != "" {
			switcher, ok := service.(shellport.GitReviewedSwitch)
			if !ok {
				return nil, gitrepo.ErrReviewStale
			}
			token, err := switcher.ReviewSwitchChanges(ctx, snapshot.Changes)
			if err != nil {
				return nil, err
			}
			if token != row.switchToken {
				return nil, gitrepo.ErrReviewStale
			}
		}
		tip := gitGroupBranchTip(row.snapshot, row.branch)
		if tip == "" || gitGroupBranchTip(snapshot, row.branch) != tip {
			return nil, errors.New("the selected branch changed. Review repositories again")
		}
		return service, nil
	}
	if target.updateMethod.AutoStash() {
		if snapshot.Operation != "" || !gitrepo.SameChangeList(row.snapshot.Changes, snapshot.Changes) {
			return nil, gitrepo.ErrReviewStale
		}
		if len(snapshot.Changes) != 0 {
			switcher, ok := service.(shellport.GitReviewedSwitch)
			if !ok {
				return nil, gitrepo.ErrReviewStale
			}
			token, err := switcher.ReviewSwitchChanges(ctx, snapshot.Changes)
			if err != nil {
				return nil, err
			}
			if token == "" || token != row.switchToken {
				return nil, gitrepo.ErrReviewStale
			}
		}
	} else if err := gitGroupClean(snapshot); err != nil {
		return nil, err
	}
	if target.kind == gitGroupUpdate {
		remote, branch := gitGroupUpstream(snapshot)
		if remote == "" || remote != row.remote || branch != row.branch {
			return nil, errors.New("the upstream branch changed. Review repositories again")
		}
	}
	return service, nil
}

func executeGitGroup(ctx context.Context, target gitGroupTarget, rows []gitGroupRow, outcomes []gitGroupOutcome) error {
	// Check every worktree before editing the first. Recheck each worktree at
	// use because other clients can edit it while an earlier operation runs.
	if target.kind != gitGroupPush {
		readGitRepositories(ctx, len(rows), func(ctx context.Context, i int) {
			_, outcomes[i].err = validateGitGroupRow(ctx, target, rows[i], true)
		})
		if err := gitGroupSummaryError(outcomes, ctx.Err()); err != nil {
			return err
		}
		// A per-repository timeout or cancellation also blocks the entire group.
		for _, outcome := range outcomes {
			if outcome.err != nil {
				return outcome.err
			}
		}
	}
	if target.kind == gitGroupCheckout {
		return switchGitGroup(ctx, target, rows, outcomes)
	}
	for i, row := range rows {
		if err := ctx.Err(); err != nil {
			return gitGroupSummaryError(outcomes, err)
		}
		service, err := validateGitGroupRow(ctx, target, row, false)
		if err != nil {
			outcomes[i].err = err
			if target.kind != gitGroupPush || ctx.Err() != nil {
				return gitGroupSummaryError(outcomes, err)
			}
			continue
		}
		state, err := applyGitGroupRow(ctx, target, service, row)
		state, err = settleGitGroupRow(state, err)
		outcomes[i].state, outcomes[i].err = state, err
		if state == "Stopped" || (err != nil && (target.kind != gitGroupPush || state == "Outcome unknown" || ctx.Err() != nil)) {
			return gitGroupSummaryError(outcomes, err)
		}
	}
	return gitGroupSummaryError(outcomes, nil)
}

func applyGitGroupRow(ctx context.Context, target gitGroupTarget, service shellport.GitService, row gitGroupRow) (string, error) {
	switch target.kind {
	case gitGroupCommit:
		committer, ok := service.(shellport.GitReviewedCommit)
		if !ok || row.commitToken == "" || target.message == "" {
			return "Not run", errors.New("review the staged changes and enter a commit message")
		}
		return "Committed", committer.CommitReviewed(ctx, row.snapshot.StagedPaths(), target.message, row.commitToken, gitrepo.CommitOptions{SignOff: target.signOff})
	case gitGroupUpdate:
		remotes, ok := service.(shellport.GitRemoteSelection)
		if !ok {
			return "Not run", errors.New("fast-forward update is unavailable")
		}
		method := target.updateMethod
		if method == "" {
			method = gitrepo.PullFastForward
		}
		result, err := remotes.PullRemote(ctx, row.remote, row.branch, method)
		if err == nil && len(result.Conflicts) != 0 {
			err = errors.New("resolve Git conflicts before continuing")
		}
		return "Updated", err
	case gitGroupPush:
		remotes, ok := service.(shellport.GitRemoteSelection)
		if !ok || row.preview.Token == "" {
			return "Not run", errors.New("Push is unavailable. Review the push again")
		}
		return "Pushed to " + row.preview.Remote + "/" + row.preview.Branch, remotes.PushReviewed(ctx, row.preview)
	}
	return "Not run", errors.New("this Git action is unavailable")
}

func settleGitGroupRow(state string, err error) (string, error) {
	if uncertain, ok := errors.AsType[*coreclient.UncertainError](err); ok {
		if !uncertain.ResultKnown {
			return "Outcome unknown", errors.New("check the repository before you try again")
		}
		switch fault := uncertain.ResultFault; {
		case fault == nil:
			err = nil
		case fault.Code == "cancelled":
			err = context.Canceled
		default:
			err = fault
		}
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "Stopped", nil
	case errors.Is(err, gitrepo.ErrPushPreviewStale):
		return "Not run", err
	case err != nil && state != "Not run":
		return "Failed", err
	default:
		return state, err
	}
}

func gitGroupSummaryError(outcomes []gitGroupOutcome, stopped error) error {
	for _, row := range outcomes {
		if row.err != nil && !errors.Is(row.err, context.Canceled) {
			return errors.New("see Git results for each repository")
		}
		if row.state == "Stopped" {
			return context.Canceled
		}
	}
	return stopped
}

func (m *App) applyGitGroupResult(msg gitGroupResultMsg) tea.Cmd {
	if msg.remote.workspaceGen != m.workspaces.switchGen.Load() || msg.remote.remoteSeq != m.git.remoteSeq || m.git.panel == nil {
		return nil
	}
	cmd := m.applySourceControlResult(msg.remote)
	// Every repository in the group can have changed: read their rows again,
	// and clear the shared commit message after a complete commit.
	roots := make([]string, 0, len(msg.rows))
	for _, row := range msg.rows {
		roots = append(roots, row.root)
	}
	cmd = tea.Batch(cmd, m.refreshGitRepositoryRows(roots))
	if msg.kind == gitGroupCommit && msg.remote.err == nil && msg.message != "" {
		m.git.panel.CompleteCommit(gitpanel.CommitRequest{Message: msg.message})
	}
	var sections []ui.ContextMenuSection
	var detail []string
	for _, row := range msg.outcomes {
		lines := []string{row.state}
		if row.err != nil && !errors.Is(row.err, context.Canceled) {
			lines = append(lines, row.err.Error())
		}
		detail = append(detail, row.label+": "+strings.Join(lines, "\n"))
		sections = append(sections, m.gitGroupTextSection(row.label, lines...))
	}
	// Retain the report even when another dialog owns focus at completion.
	summary := msg.remote.remoteLabel + " results"
	m.ws.Status().Notify(statuscenter.NotificationRecord{Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceGit, ID: m.ws.RootPath()},
		Severity: statuscenter.SeverityInfo, Source: "git", Summary: summary, Detail: strings.Join(detail, "\n\n")})
	if m.overlayHost != nil && m.overlayHost.Top() == nil {
		copyItem := ui.ContextMenuItem{Label: "Copy results", Action: func() { m.copyToClipboard(strings.Join(detail, "\n\n")) }}
		m.openGitGroupMenu(summary, append([]ui.ContextMenuSection{{SectionLabel: summary, Items: []ui.ContextMenuItem{copyItem}}}, sections...), 0)
	}
	return cmd
}

func (t gitGroupTarget) updateLabel() string {
	for _, c := range gitIntegrationChoices(true) {
		if c.value == t.updateMethod {
			return c.label
		}
	}
	return "Fast-forward only"
}
