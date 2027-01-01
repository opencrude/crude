package viewmodel

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace/gitrepo"
)

// reviewSubmodules never checks out an attached branch or overwrites edits.
// The whole list is available before the question, including skipped folders.
func (m *App) reviewSubmodules(target gitRefTarget, afterPull bool) tea.Cmd {
	return m.readGit("Could not check the submodules", target, func(ctx context.Context, refs shellport.GitRefActions) (func() tea.Cmd, error) {
		port, err := gitPort[shellport.GitSubmodules](refs)
		if err != nil {
			return nil, err
		}
		p, err := port.PreviewSubmoduleUpdate(ctx)
		if err != nil {
			return nil, err
		}
		var ready int
		rows := make([]ui.ContextMenuItem, 0, len(p.Entries))
		for _, entry := range p.Entries {
			var detail string
			switch entry.State {
			case gitrepo.SubmoduleReady:
				ready++
				detail = gitRefCommitDetail(entry.Head) + " → " + gitRefCommitDetail(entry.Pinned)
			case gitrepo.SubmoduleDirty:
				detail = "Keep local changes"
			case gitrepo.SubmoduleBranch:
				detail = "Keep branch " + entry.Branch
			default:
				detail = "Folder or commit not found"
			}
			rows = append(rows, ui.ContextMenuItem{Label: gitRefStashSubject(entry.Path), Detail: detail, Disabled: true})
		}
		return func() tea.Cmd {
			if len(rows) == 0 {
				if !afterPull {
					m.Feedback.NotifyInfo("No submodule needs an update.")
				}
				return nil
			}
			if afterPull {
				m.ws.Status().Notify(statuscenter.NotificationRecord{DedupKey: "git-submodules:" + target.root, Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceGit, ID: target.root}, Severity: statuscenter.SeverityInfo, Source: "feedback", Summary: "Check " + gitCountNoun(len(rows), "submodule") + " after the pull", Actions: []statuscenter.Action{{ID: "git:submodules", Label: "Review submodules", Enabled: true}}})
				return nil
			}
			if ready > 0 {
				label := "Update " + gitCountNoun(ready, "submodule")
				update := func() tea.Cmd {
					return m.runGitRemote("Update submodules", "Updated "+gitCountNoun(ready, "submodule"), func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
						_, err := port.ApplySubmoduleUpdate(ctx, p)
						return gitrepo.SyncResult{}, err
					})
				}
				rows = append([]ui.ContextMenuItem{{Label: label + "…", Action: func() {
					m.askGit(gitQuestion{title: "Submodules", question: label + " to the commits in the parent repository?", note: "Git leaves branches and local edits alone.", current: func() bool { return m.gitRefTargetCurrent(target) }, answers: []gitAnswer{{label: label, run: update}}})
				}}}, rows...)
			}
			m.openGitMenu("Submodules", rows)
			return nil
		}, nil
	})
}
