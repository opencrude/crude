package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/workspace"
	"crude/workspace/gitrepo"
)

// gitCommitMenu is what a person can do with one row of History, or with the
// checked rows when it is one of them. It never moves the selection.
func (m *App) gitCommitMenu(commit gitrepo.CommitSummary) *ui.ContextMenuState {
	snapshot := m.git.panel.Snapshot()
	if snapshot.RepositoryRoot == "" || snapshot.Head == "" {
		return nil
	}
	port, canResolve := m.ws.(shellport.GitRepositories)
	target := gitRefTarget{owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen, root: snapshot.RepositoryRoot, port: port}
	run := func(action func()) func() {
		return func() {
			if !m.gitRefTargetCurrent(target) {
				m.gitRefused("Git did not start", gitrepo.ErrCommitActionStale)
				return
			}
			action()
		}
	}
	list := m.git.panel.HistoryRows()
	if rows := list.ActionRows(commit.Hash); len(rows) > 1 {
		return m.gitCommitsMenu(target, snapshot, rows, run, list.SelectionItems(commit.Hash))
	}
	menu := &ui.ContextMenuState{Title: "Commit " + gitRefCommitDetail(commit.Hash)}
	add := func(items ...ui.ContextMenuItem) {
		if len(items) > 0 {
			menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: items})
		}
	}
	look := []ui.ContextMenuItem{m.withMenuIcon(ui.CommitIcon, ui.ContextMenuItem{Label: "Open commit", Action: run(func() { m.runDetachedAsyncCmd(m.openGitCommitReview(commit)) })})}
	text := []ui.ContextMenuItem{m.withMenuIcon(ui.CopyIcon, ui.ContextMenuItem{Label: "Copy commit hash", Action: run(func() { m.copyToClipboard(commit.Hash) })})}
	if !canResolve {
		add(append(look, text...)...)
		menu.Sections = append(menu.Sections, m.selectionSection(list.SelectionItems(commit.Hash)))
		return menu
	}
	look = append(look,
		ui.ContextMenuItem{Label: "Explain commit…", Mark: m.menuMark(ui.ErrandIcon), Action: run(func() { m.askGitHelp(target, workspace.GitHelpRequest{Commit: commit.Hash}, nil) })},
		ui.ContextMenuItem{Label: "Find the first broken commit…", Mark: m.menuMark(ui.FindIcon), Detail: "This commit works", Action: run(func() { m.startGitSearch(target, commit) })},
		m.withMenuIcon(ui.FolderIcon, ui.ContextMenuItem{Label: "Browse files at this commit", Action: run(func() {
			m.git.panel.BrowseCommit(commit)
			m.hostFor(gitpanel.HistoryID).MarkLayout()
			m.runDetachedAsyncCmd(m.drainGitCommitDetails())
		})}),
		m.withMenuIcon(ui.CompareIcon, ui.ContextMenuItem{Label: "Compare with revision…", Action: run(func() { m.promptGitCommitComparison(target, snapshot, commit.Hash) })}),
		ui.ContextMenuItem{Label: "Compare with files on disk", Mark: m.menuMark(ui.CompareIcon), Action: run(func() { m.runDetachedAsyncCmd(m.compareGitCommitWithDisk(snapshot, commit)) })},
		m.withMenuIcon(ui.WebIcon, ui.ContextMenuItem{Label: "Open on the web…", Action: run(func() { m.runDetachedAsyncCmd(m.openGitCommitOnWeb(target, snapshot, commit)) })}),
	)
	add(look...)
	menu.Sections[0].SectionLabel = gitRefCommitDetail(commit.Hash) + "  " + gitRefStashSubject(commit.Subject)
	if _, ok := m.gitPanelService().(shellport.GitCommitDetails); ok {
		text = append(text,
			ui.ContextMenuItem{Label: "Copy as patch", Mark: m.menuMark(ui.CopyIcon), Action: run(func() { m.runDetachedAsyncCmd(m.copyGitCommitPatch(target, commit)) })},
			ui.ContextMenuItem{Label: "Save as patch…", Mark: m.menuMark(ui.SaveIcon), Action: run(func() { m.saveGitCommitPatch(target, commit) })})
	}
	add(text...)
	add(
		ui.ContextMenuItem{Label: "Check out this commit…", Mark: m.menuMark(ui.CommitIcon), Action: run(func() { m.runDetachedAsyncCmd(m.readRevisionCheckout(target, commit.Hash)) })},
		m.withMenuIcon(ui.BranchIcon, ui.ContextMenuItem{Label: "New branch here…", Action: run(func() { m.openGitNewBranch(target, commit.Hash, gitRefCommitDetail(commit.Hash)) })}),
		ui.ContextMenuItem{Label: "New tag here…", Mark: m.menuMark(ui.TagIcon), Action: run(func() { m.openGitNewTag(target, commit.Hash) })},
	)
	if !snapshot.Detached && snapshot.Branch != "" {
		add(m.gitCommitEditItems(target, snapshot, commit, run)...)
	}
	add(m.gitCommitWalkItems(commit, run)...)
	menu.Sections = append(menu.Sections, m.selectionSection(list.SelectionItems(commit.Hash)))
	return menu
}

// gitCommitsMenu acts on several checked commits.
func (m *App) gitCommitsMenu(target gitRefTarget, snapshot gitrepo.Snapshot, rows []ui.ListItem, run func(func()) func(), selection []ui.ContextMenuItem) *ui.ContextMenuState {
	var hashes, subjects []string
	for _, r := range rows {
		hashes = append(hashes, r.ID)
		subjects = append(subjects, r.Label)
	}
	menu := ui.QuickMenu(fmt.Sprintf("%d commits", len(rows)), ui.ContextMenuItem{Label: "Copy commit hashes", Mark: m.menuMark(ui.CopyIcon), Action: run(func() { m.copyToClipboard(strings.Join(hashes, "\n")) })}, ui.ContextMenuItem{Label: "Copy subjects", Mark: m.menuMark(ui.CopyIcon), Action: run(func() { m.copyToClipboard(strings.Join(subjects, "\n")) })})
	if _, ok := m.gitPanelService().(shellport.GitHistory); ok && len(rows) == 2 {
		menu.Sections[0].Items = append(menu.Sections[0].Items, ui.ContextMenuItem{Label: "Compare selected commits", Mark: m.menuMark(ui.CompareIcon), Action: run(func() {
			m.runDetachedAsyncCmd(m.readGitComparison(snapshot, gitrepo.BranchCompareQuery{Base: hashes[1], Target: hashes[0]}, gitRefCommitDetail(hashes[1]), gitRefCommitDetail(hashes[0])))
		})})
	}
	if _, ok := m.gitPanelService().(shellport.GitCommitActions); ok && !snapshot.Detached && snapshot.Branch != "" {
		msg := gitCommitActionPreviewMsg{target: target, subjects: make(map[string]string, len(rows)),
			selection: gitrepo.CommitSelection{Commits: hashes, Head: snapshot.Head, Branch: snapshot.Branch}}
		for _, r := range rows {
			msg.subjects[r.ID] = r.Label
		}
		var edit ui.ContextMenuSection
		for _, kind := range []gitrepo.CommitAction{gitrepo.CommitCherryPick, gitrepo.CommitRevert} {
			msg.selection.Action = kind
			edit.Items = append(edit.Items, ui.ContextMenuItem{Label: msg.label() + "…", Mark: m.menuMark(gitCommitActionIcon(kind)), Action: run(func() { m.runDetachedAsyncCmd(m.startGitCommitAction(msg, kind)) })})
		}
		menu.Sections = append(menu.Sections, edit)
	}
	menu.Sections = append(menu.Sections, m.selectionSection(selection))
	return menu
}

// gitCommitEditItems change the current branch from one of its commits, or
// with one. An item that cannot act on this commit says why.
func (m *App) gitCommitEditItems(target gitRefTarget, snapshot gitrepo.Snapshot, commit gitrepo.CommitSummary, run func(func()) func()) []ui.ContextMenuItem {
	base := gitCommitActionPreviewMsg{target: target, subject: commit.Subject,
		selection: gitrepo.CommitSelection{Commit: commit.Hash, Head: snapshot.Head, Branch: snapshot.Branch}}
	last := commit.Hash == snapshot.Head
	var items []ui.ContextMenuItem
	item := func(icon ui.ActionIcon, label, refusal string, action func()) {
		items = append(items, ui.ContextMenuItem{Label: label, Mark: m.menuMark(icon), Detail: refusal, Disabled: refusal != "", Action: run(action)})
	}
	unless := func(ok bool, refusal string) string {
		if ok {
			return ""
		}
		return refusal
	}
	_, actions := m.gitPanelService().(shellport.GitCommitActions)
	if actions {
		for _, kind := range []gitrepo.CommitAction{gitrepo.CommitCherryPick, gitrepo.CommitRevert, gitrepo.CommitReword, gitrepo.CommitAmend, gitrepo.CommitUndo} {
			refusal := unless(last || kind != gitrepo.CommitAmend && kind != gitrepo.CommitUndo, "Latest commit only")
			item(gitCommitActionIcon(kind), gitCommitActionLabel(kind)+"…", refusal, func() { m.runDetachedAsyncCmd(m.startGitCommitAction(base, kind)) })
		}
	}
	if _, ok := m.gitPanelService().(shellport.GitRebasePlanner); ok {
		item(ui.LinesIcon, "Interactive rebase from here…", unless(!last, "Earlier commits only"), func() { m.runDetachedAsyncCmd(m.openGitRebasePlan(commit)) })
	}
	if _, ok := m.gitPanelService().(shellport.GitBranchRebase); ok {
		item(ui.BranchIcon, "Move the commits after this to…", unless(!last, "Earlier commits only"), func() { m.chooseGitMoveOnto(target, snapshot, commit) })
	}
	if actions {
		reset := ui.ContextMenuItem{Label: "Reset " + snapshot.Branch + " to here", Disabled: last}
		if last {
			reset.Detail = "Earlier commits only"
		} else {
			reset.Submenu = m.gitResetMenu(base, run)
		}
		items = append(items, reset)
	}
	if _, ok := m.gitPanelService().(shellport.GitPartialPush); ok {
		refusal := unless(snapshot.Upstream != "", "No upstream")
		if entry, known := m.git.panel.LogEntry(commit.Hash); known && refusal == "" && entry.Tracking != "local" && entry.Tracking != "" {
			refusal = "Already pushed"
		}
		items = append(items, m.withMenuIcon(ui.PushIcon, ui.ContextMenuItem{Label: "Push commits up to here…", Detail: refusal, Disabled: refusal != "", Action: run(func() {
			m.runDetachedAsyncCmd(m.readGitPushUpTo(target, snapshot, commit.Hash))
		})}))
	}
	return items
}

// gitResetModes are the ways to move a branch, the one that loses nothing
// first.
var gitResetModes = []struct {
	mode         gitrepo.ResetMode
	label, files string
}{
	{gitrepo.ResetKeep, "Move files, keep my edits…", "The files change too. Your local edits stay in them."},
	{gitrepo.ResetSoft, "Keep files, stage the difference…", "Your files stay as they are. Git stages the difference."},
	{gitrepo.ResetMixed, "Keep files, stage nothing…", "Your files stay as they are. Nothing is staged."},
	{gitrepo.ResetHard, "Move files, set my edits aside…", "The files change too."},
}

func (m *App) gitResetMenu(base gitCommitActionPreviewMsg, run func(func()) func()) *ui.ContextMenuState {
	menu := &ui.ContextMenuState{Title: "Reset " + base.selection.Branch}
	var items []ui.ContextMenuItem
	for _, way := range gitResetModes {
		msg := base
		msg.selection.Mode = way.mode
		items = append(items, ui.ContextMenuItem{Label: way.label, Detail: string(way.mode), Action: run(func() {
			m.runDetachedAsyncCmd(m.startGitCommitAction(msg, gitrepo.CommitReset))
		})})
	}
	menu.Sections = []ui.ContextMenuSection{{Items: items}}
	return menu
}

// gitResetDetail says what a reset does with the commits and the files.
func gitResetDetail(msg gitCommitActionPreviewMsg) string {
	preview := msg.preview
	var lines []string
	if n := preview.Removed; n > 0 {
		line := gitCountNoun(n, "commit") + " " + gitWord(n, "leaves", "leave") + " the branch"
		if preview.RecoveryBranch != "" {
			line += " and " + gitWord(n, "stays", "stay") + " on " + preview.RecoveryBranch + "."
		} else {
			line += ". Another branch has " + gitWord(n, "it", "them") + "."
		}
		lines = append(lines, line)
	}
	for _, way := range gitResetModes {
		if way.mode == msg.selection.Mode {
			lines = append(lines, way.files)
		}
	}
	if msg.selection.Mode == gitrepo.ResetHard && preview.Edits > 0 {
		lines = append(lines, "Your edits in "+gitCountNoun(preview.Edits, "file")+" go to a stash. Untracked files stay.")
	}
	if preview.Published != "" && preview.Removed > 0 {
		lines = append(lines, preview.Published+" already has the last commit. You must replace that branch at the next push.")
	}
	return strings.Join(lines, "\n")
}

// gitCommitWalkItems go to the commits before and after one in the graph.
func (m *App) gitCommitWalkItems(commit gitrepo.CommitSummary, run func(func()) func()) []ui.ContextMenuItem {
	walk := func(label, key, hash, refusal string) ui.ContextMenuItem {
		item := ui.ContextMenuItem{Label: label, Detail: key, Action: run(func() { m.git.panel.SelectCommit(hash) })}
		if hash == "" {
			item.Detail, item.Disabled = refusal, true
		}
		return item
	}
	child, parent := m.git.panel.CommitNeighbours(commit.Hash)
	return []ui.ContextMenuItem{walk("Go to child commit", "Left", child, "None in this list"), walk("Go to parent commit", "Right", parent, "None in this list")}
}

// ---- patch ------------------------------------------------------------------

func (m *App) copyGitCommitPatch(target gitRefTarget, commit gitrepo.CommitSummary) tea.Cmd {
	return m.readGit("Could not make the patch", target, func(ctx context.Context, refs shellport.GitRefActions) (func() tea.Cmd, error) {
		service, ok := refs.(shellport.GitCommitDetails)
		if !ok {
			return nil, errors.New("patches are unavailable for this repository")
		}
		patch, err := service.CommitPatch(ctx, commit.Hash)
		return func() tea.Cmd {
			m.copyToClipboard(string(patch))
			return nil
		}, err
	})
}

func (m *App) saveGitCommitPatch(target gitRefTarget, commit gitrepo.CommitSummary) {
	m.promptGitHostPath(target, "Save as patch", "Enter a new file path relative to the workspace.", gitPatchFileName(commit), func(path string) error {
		return m.runGitWorktreeMutation(target, "Saved the patch as "+path, func(ctx context.Context, service shellport.GitWorktreeActions) error {
			return service.ExportCommitPatchFile(ctx, commit.Hash, path)
		})
	})
}

// gitPatchFileName is the name that Git gives a patch of one commit.
func gitPatchFileName(commit gitrepo.CommitSummary) string {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, commit.Subject)
	words := strings.FieldsFunc(name, func(r rune) bool { return r == '-' })
	name = strings.Join(words, "-")
	if len(name) > 48 {
		// End at a whole word.
		name = name[:48]
		if end := strings.LastIndexByte(name, '-'); end > 0 {
			name = name[:end]
		}
	}
	if name == "" {
		name = gitRefCommitDetail(commit.Hash)
	}
	return gitPatchFile(name)
}

func gitPatchFile(name string) string { return name + ".patch" }

// ---- push up to a commit ----------------------------------------------------

func (m *App) readGitPushUpTo(target gitRefTarget, snapshot gitrepo.Snapshot, commit string) tea.Cmd {
	owner := m.workspaces.switchGen.Load()
	return m.readGit("Could not push", target, func(ctx context.Context, refs shellport.GitRefActions) (func() tea.Cmd, error) {
		remotes, ok := refs.(shellport.GitRemoteSelection)
		partial, can := refs.(shellport.GitPartialPush)
		history, reads := refs.(shellport.GitHistory)
		if !ok || !can || !reads {
			return nil, errors.New("this repository cannot push a part of a branch")
		}
		remote, branch, err := gitUpstreamRemote(ctx, remotes, snapshot.Upstream)
		if err != nil {
			return nil, err
		}
		preview, err := partial.PreviewPushUpTo(ctx, remote.Name, branch, commit)
		if err != nil {
			return nil, err
		}
		msg := gitPushPreviewMsg{owner: owner, root: snapshot.RepositoryRoot, preview: preview}
		comparison, err := history.CompareBranches(ctx, gitrepo.BranchCompareQuery{Base: "refs/remotes/" + snapshot.Upstream, Target: commit, Limit: 20})
		if err != nil {
			return nil, err
		}
		msg.comparison = &comparison
		return func() tea.Cmd { m.applyGitPushPreview(msg); return nil }, nil
	})
}

// gitUpstreamRemote splits origin/feature/one into the remote and its branch.
func gitUpstreamRemote(ctx context.Context, service shellport.GitRemoteSelection, upstream string) (gitrepo.Remote, string, error) {
	remotes, err := service.Remotes(ctx)
	if err != nil {
		return gitrepo.Remote{}, "", err
	}
	for _, remote := range remotes {
		if branch, ok := strings.CutPrefix(upstream, remote.Name+"/"); ok {
			return remote, branch, nil
		}
	}
	return gitrepo.Remote{}, "", errors.New("this branch does not follow a remote branch. Push it first")
}

// ---- web --------------------------------------------------------------------

func (m *App) openGitCommitOnWeb(target gitRefTarget, snapshot gitrepo.Snapshot, commit gitrepo.CommitSummary) tea.Cmd {
	return m.readGit("Could not open the commit", target, func(ctx context.Context, refs shellport.GitRefActions) (func() tea.Cmd, error) {
		service, ok := refs.(shellport.GitRemoteSelection)
		if !ok {
			return nil, errors.New("remotes are unavailable for this repository")
		}
		remote, _, err := gitUpstreamRemote(ctx, service, snapshot.Upstream)
		if err != nil {
			remotes, listErr := service.Remotes(ctx)
			if listErr != nil || len(remotes) == 0 {
				return nil, errors.New("this repository has no remote with a web page")
			}
			remote = remotes[0]
		}
		page, ok := gitCommitURL(remote.FetchURL, commit.Hash)
		if !ok {
			return nil, fmt.Errorf("the remote %s has no web page", remote.Name)
		}
		return func() tea.Cmd { return m.openWebLink(page) }, nil
	})
}

// gitCommitURL is the page of a commit on the server of a remote. The servers
// that people use agree on the address, except for one word on Bitbucket.
func gitCommitURL(remote, commit string) (string, bool) {
	scheme, host, repository := "https", "", ""
	if parsed, err := url.Parse(remote); err == nil && parsed.Host != "" {
		switch parsed.Scheme {
		case "http", "https":
			scheme, host = parsed.Scheme, parsed.Host
		case "ssh", "git", "git+ssh":
			host = parsed.Hostname()
		default:
			return "", false
		}
		repository = parsed.Path
	} else if address, path, ok := strings.Cut(remote, ":"); ok && !strings.ContainsAny(address, `/\`) && len(address) > 1 && !strings.HasPrefix(path, "//") {
		// git@host:owner/repository.git
		_, host, ok = strings.Cut(address, "@")
		if !ok {
			host = address
		}
		repository = path
	}
	repository = strings.TrimSuffix(strings.Trim(repository, "/"), ".git")
	if host == "" || repository == "" {
		return "", false
	}
	word := "commit"
	if host == "bitbucket.org" {
		word = "commits"
	}
	page := url.URL{Scheme: scheme, Host: host, Path: "/" + repository + "/" + word + "/" + commit}
	return page.String(), true
}

// gitWord is the form of a word that fits the number.
func gitWord(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
