package viewmodel

import (
	"context"
	"path"
	"strconv"
	"strings"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/types/usertext"
)

type gitSetupResultMsg struct {
	result sourceControlResultMsg
	root   string
}

func (m *App) gitSetupMenuItems(msg gitRepositoriesMsg) []ui.ContextMenuItem {
	port, ok := m.ws.(shellport.GitRepositoryCreator)
	if !ok {
		return nil
	}
	current := func() bool {
		return msg.owner == m.workspaces.switchGen.Load() && msg.sequence == m.git.repositoryGen && m.git.panel != nil
	}
	return []ui.ContextMenuItem{
		{Label: "Clone repository…", Action: func() {
			if current() {
				m.openGitSetup(port, current, gitrepo.Setup{Clone: true, Submodules: true})
			}
		}},
		{Label: "Create Git repository…", Action: func() {
			if current() {
				m.openGitSetup(port, current, gitrepo.Setup{Directory: "."})
			}
		}},
	}
}

func (m *App) openGitSetup(port shellport.GitRepositoryCreator, current func() bool, setup gitrepo.Setup) {
	if !current() {
		return
	}
	model := ui.NewFormModel()
	text := func(id, label, value, placeholder string) {
		field := ui.TextFieldState(id, label, value, "")
		field.Placeholder = placeholder
		model.AddField(field)
	}
	label := "Create repository"
	if setup.Clone {
		label = "Clone repository"
		text("source", "From", setup.Source, "https://, git@ or a folder")
		text("folder", "New folder", setup.Directory, "In this workspace")
		depth := ""
		if setup.Depth > 0 {
			depth = strconv.Itoa(setup.Depth)
		}
		text("depth", "Commits", depth, "All, or a number")
		model.AddField(ui.BoolFieldState("submodules", "Submodules too", setup.Submodules, ""))
	} else {
		text("folder", "Folder", setup.Directory, "In this workspace; . is all of it")
	}
	m.openGitForm(gitFormSpec{title: label, submit: label, model: model, run: func(form *ui.FormModel) error {
		value := func(id string) string { return strings.TrimSpace(form.Field(id).Value.String()) }
		next := setup
		if !current() {
			return gitrepo.ErrReviewStale
		}
		if next.Clone {
			next.Source, next.Submodules, next.Depth = value("source"), ui.BoolFieldValue(form.Field("submodules")), 0
			if err := gitrepo.ValidateCloneSource(next.Source); err != nil {
				return err
			}
			if depth := value("depth"); depth != "" {
				n, err := strconv.ParseInt(depth, 10, 32)
				if err != nil || n < 0 {
					return usertext.InputError("Enter a number of commits, or leave it empty for all of them.")
				}
				next.Depth = int(n)
			}
		}
		next.Directory = value("folder")
		if v := next.Directory; v == "" || path.IsAbs(v) || path.Clean(v) != v || v == ".." || strings.HasPrefix(v, "../") || next.Clone && v == "." {
			return usertext.InputError("Enter a folder inside the workspace, for example libs/parser.")
		}
		var created string
		cmd := m.runGitRemote(label, "Created repository in "+next.Directory, func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
			var err error
			created, err = port.CreateGitRepository(ctx, next)
			return gitrepo.SyncResult{}, err
		})
		if cmd == nil {
			return usertext.InputError("Wait for the current Git action, then try again.")
		}
		m.runDetachedAsyncCmd(func() tea.Msg { return gitSetupResultMsg{result: cmd().(sourceControlResultMsg), root: created} })
		return nil
	}})
}

func (m *App) applyGitSetupResult(msg gitSetupResultMsg) tea.Cmd {
	if msg.result.workspaceGen != m.workspaces.switchGen.Load() || msg.result.remoteSeq != m.git.remoteSeq {
		return nil
	}
	next := m.applySourceControlResult(msg.result)
	if !msg.result.completed || msg.root == "" {
		return next
	}
	m.requestGitRepositoryRefresh(time.Now())
	return tea.Batch(next, m.selectGitWorktreeTarget(msg.root, true, gitpanel.ModeChanges, ""))
}
