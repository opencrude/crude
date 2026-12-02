package viewmodel

import (
	"context"
	"errors"
	"path"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/workspace"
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
		return msg.owner == m.workspaceSwitchGen.Load() && msg.sequence == m.gitRepositoryGen && m.gitPanel != nil
	}
	return []ui.ContextMenuItem{
		{Label: "Clone repository…", Action: func() {
			if current() {
				m.openGitSetup(port, current, workspace.GitRepositorySetup{Clone: true, Submodules: true})
			}
		}},
		{Label: "Create Git repository…", Action: func() {
			if current() {
				m.openGitSetup(port, current, workspace.GitRepositorySetup{Directory: "."})
			}
		}},
	}
}

func (m *App) openGitSetup(port shellport.GitRepositoryCreator, current func() bool, setup workspace.GitRepositorySetup) {
	if !current() {
		return
	}
	label, folderHint := "Create Git repository", "Enter an existing folder relative to the workspace. Use . for the workspace folder."
	if setup.Clone {
		label, folderHint = "Clone repository", "Enter a new folder relative to the workspace."
	}
	var items []ui.ContextMenuItem
	if setup.Clone {
		items = append(items, ui.ContextMenuItem{Label: "Source…", Detail: setup.Source, Action: func() {
			if !current() {
				return
			}
			m.openTextPrompt(ui.TextPromptGeneric, "Clone source", "Enter an HTTPS URL, SSH URL or absolute folder path.", setup.Source, func(value string) error {
				next := setup
				next.Source = strings.TrimSpace(value)
				if err := workspace.ValidateGitCloneSource(next.Source); err != nil {
					return err
				}
				m.openGitSetup(port, current, next)
				return nil
			})
		}})
	}
	items = append(items, ui.ContextMenuItem{Label: "Destination…", Detail: setup.Directory, Action: func() {
		if !current() {
			return
		}
		m.openTextPrompt(ui.TextPromptGeneric, "Destination folder", folderHint, setup.Directory, func(value string) error {
			v := strings.TrimSpace(value)
			if v == "" || path.IsAbs(v) || path.Clean(v) != v || v == ".." || strings.HasPrefix(v, "../") || setup.Clone && v == "." {
				return errors.New("enter a folder relative to the workspace")
			}
			next := setup
			next.Directory = v
			m.openGitSetup(port, current, next)
			return nil
		})
	}})
	if setup.Clone {
		depth := "Full history"
		if setup.Depth > 0 {
			depth = gitCountNoun(setup.Depth, "commit")
		}
		items = append(items, ui.ContextMenuItem{Label: "History depth…", Detail: depth, Action: func() {
			if !current() {
				return
			}
			m.openTextPrompt(ui.TextPromptGeneric, "Clone history depth", "Enter the number of commits to copy. Use 0 for full history.", strconv.Itoa(setup.Depth), func(value string) error {
				v, err := strconv.ParseInt(strings.TrimSpace(value), 10, 32)
				if err != nil || v < 0 {
					return errors.New("enter a nonnegative whole number")
				}
				next := setup
				next.Depth = int(v)
				m.openGitSetup(port, current, next)
				return nil
			})
		}})
		prefix := "[ ] "
		if setup.Submodules {
			prefix = "[x] "
		}
		items = append(items, ui.ContextMenuItem{Label: prefix + "Include submodules", Action: func() { next := setup; next.Submodules = !next.Submodules; m.openGitSetup(port, current, next) }})
	}
	items = append(items, ui.ContextMenuItem{Label: label, Disabled: setup.Directory == "" || setup.Clone && setup.Source == "", Action: func() {
		if !current() {
			return
		}
		var created string
		cmd := m.runGitRemote(label, "Created repository in "+setup.Directory, func(ctx context.Context, _ shellport.GitService) (workspace.GitSyncResult, error) {
			var err error
			created, err = port.CreateGitRepository(ctx, setup)
			return workspace.GitSyncResult{}, err
		})
		if cmd != nil {
			m.runDetachedAsyncCmd(func() tea.Msg { return gitSetupResultMsg{result: cmd().(sourceControlResultMsg), root: created} })
		}
	}})
	m.openGitPushMenu(label, items)
}

func (m *App) applyGitSetupResult(msg gitSetupResultMsg) tea.Cmd {
	if msg.result.workspaceGen != m.workspaceSwitchGen.Load() || msg.result.remoteSeq != m.gitRemoteSeq {
		return nil
	}
	next := m.applySourceControlResult(msg.result)
	if !msg.result.completed || msg.root == "" {
		return next
	}
	m.requestGitRepositoryRefresh(time.Now())
	return tea.Batch(next, m.selectGitWorktreeTarget(msg.root, true, gitpanel.ModeChanges, ""))
}
