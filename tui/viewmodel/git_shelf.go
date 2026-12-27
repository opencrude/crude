package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

const gitShelfConfirmOverlay ui.OverlayID = "git-shelf-confirm"

type gitShelfMsg struct {
	target  gitRefTarget
	port    shellport.GitShelf
	shelves []gitrepo.ShelfSummary
	preview gitrepo.ShelfPreview
	name    string
	err     error
}

func (m *App) gitShelfTarget() (gitRefTarget, shellport.GitShelf, bool) {
	port, ok := m.ws.(shellport.GitShelf)
	if !ok || m.git.panel == nil {
		return gitRefTarget{}, nil, false
	}
	target := gitRefTarget{owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen, root: m.git.panel.Snapshot().RepositoryRoot}
	return target, port, target.root != "" && m.gitRefTargetCurrent(target)
}

func (m *App) readGitShelf(msg gitShelfMsg, run func(context.Context, *gitShelfMsg) error) {
	if !m.gitRefTargetCurrent(msg.target) {
		return
	}
	m.runDetachedAsyncCmd(m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg.err = run(ctx, &msg)
		return msg
	}))
}

func (m *App) chooseGitShelfFiles() {
	target, _, ok := m.gitShelfTarget()
	if !ok {
		return
	}
	snapshot, _ := m.filterGitChangelist(m.git.panel.Snapshot())
	var files []gitrepo.Change
	for _, change := range snapshot.Changes {
		if change.Area == gitrepo.AreaWorking && change.Code == "M" {
			files = append(files, change)
		}
	}
	m.openGitFileSelection(target, "Select files to shelve", "No modified tracked files to shelve", files, m.promptGitShelf)
}

// openGitFileSelection asks which files an action takes, starting with the
// files that are checked in the panel.
func (m *App) openGitFileSelection(target gitRefTarget, title, empty string, files []gitrepo.Change, submit func([]gitrepo.Change)) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	checked := m.git.panel.CheckedPaths(target.root)
	byPath := make(map[string]gitrepo.Change, len(files))
	rows := make([]gitSelectionRow, len(files))
	for i, file := range files {
		label := gitRefStashSubject(file.Path)
		rows[i] = gitSelectionRow{id: file.Path, label: label, filePath: file.Path, search: label}
		byPath[file.Path] = file
	}
	m.openGitSelection(gitSelection{
		title: title, search: "Find a file", empty: empty, one: "file", many: "files", limit: 200, rows: rows,
		checked: func(path string) bool { return slices.Contains(checked, path) },
		current: func() bool { return m.gitRefTargetCurrent(target) },
		submit: func(paths []string) {
			chosen := make([]gitrepo.Change, len(paths))
			for i, path := range paths {
				chosen[i] = byPath[path]
			}
			submit(chosen)
		},
	})
}

func (m *App) promptGitShelf(changes []gitrepo.Change) {
	target, port, ok := m.gitShelfTarget()
	if !ok || len(changes) == 0 {
		return
	}
	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		if change.Area != gitrepo.AreaWorking || change.Code != "M" {
			m.reportGitRefError(errors.New("select only modified tracked files from Working changes"))
			return
		}
		paths = append(paths, change.Path)
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	m.openTextPrompt(ui.TextPromptGeneric, "Shelve selected files", "Name this set of working changes.", "", func(value string) error {
		if !m.gitRefTargetCurrent(target) {
			return gitrepo.ErrReviewStale
		}
		name := strings.TrimSpace(value)
		if name == "" || len(name) > 128 {
			return errors.New("enter a shelf name of at most 128 bytes")
		}
		m.readGitShelf(gitShelfMsg{target: target, port: port, name: name}, func(ctx context.Context, msg *gitShelfMsg) error {
			var err error
			msg.preview, err = port.PreviewGitShelf(ctx, target.root, paths)
			return err
		})
		return nil
	})
}

func (m *App) openGitShelves() {
	target, port, ok := m.gitShelfTarget()
	if !ok {
		return
	}
	m.readGitShelf(gitShelfMsg{target: target, port: port}, func(ctx context.Context, msg *gitShelfMsg) error {
		var err error
		msg.shelves, err = port.ListGitShelves(ctx, target.root)
		return err
	})
}

func (m *App) applyGitShelf(msg gitShelfMsg) {
	if !m.gitRefTargetCurrent(msg.target) || m.overlayHost == nil || m.overlayHost.Top() != nil {
		return
	}
	if msg.err != nil {
		m.reportGitRefError(msg.err)
		return
	}
	if msg.preview.Digest == "" {
		items := make([]ui.ContextMenuItem, 0, len(msg.shelves))
		for _, shelf := range msg.shelves {
			items = append(items, ui.ContextMenuItem{Label: shelf.Name, Detail: fmt.Sprintf("%d files", shelf.FileCount), Action: func() {
				m.readGitShelf(gitShelfMsg{target: msg.target, port: msg.port, name: shelf.Name}, func(ctx context.Context, next *gitShelfMsg) error {
					var err error
					next.preview, err = msg.port.PreviewGitUnshelf(ctx, msg.target.root, shelf.ID)
					return err
				})
			}})
		}
		if len(items) == 0 {
			items = append(items, ui.ContextMenuItem{Label: "No shelves in this repository", Disabled: true})
		}
		m.openGitMenu("Shelves", items)
		return
	}
	m.confirmGitShelf(msg)
}

func (m *App) confirmGitShelf(msg gitShelfMsg) {
	restore := msg.preview.ID != ""
	title, question, notice := "Shelve files", "Move these working changes to a shelf?", "Saved shelf: "+msg.name
	detail := "The listed files return to their staged content. Git does not change the index."
	severity, action := ui.ConfirmPromptWarning, ui.ConfirmActionYes
	if restore {
		title, question, notice = "Restore shelf", "Restore these changes to the working files?", "Restored shelf: "+msg.name
		detail = "The shelf stays saved. Git does not change the index."
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: title, Question: question, Detail: fmt.Sprintf("%s (%d files)\n%s\n%s", msg.name, len(msg.preview.Paths), detail, strings.Join(msg.preview.Paths, "\n")),
		Severity: severity, Width: min(72, max(36, m.width-4)), DetailMaxLines: min(200, max(4, m.height-9)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: title, ActionID: action}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.openOneShotConfirm(gitShelfConfirmOverlay, frame, func(index int) tea.Cmd {
		if index != 0 || !m.gitRefTargetCurrent(msg.target) {
			return nil
		}
		if m.git.panel.Writing() || m.git.panel.RemoteBusy() != "" || m.git.readsInFlight != 0 {
			m.reportGitRefError(errors.New("finish the current Git action and try again"))
			return nil
		}
		return m.sourceControlMutation(notice, nil, func(ctx context.Context, _ shellport.GitService) error {
			if msg.target.owner != m.workspaces.switchGen.Load() {
				return context.Canceled
			}
			if restore {
				_, err := msg.port.RestoreGitShelf(ctx, msg.target.root, msg.preview)
				return err
			}
			_, err := msg.port.CreateGitShelf(ctx, msg.target.root, msg.name, msg.preview)
			return err
		})
	})
}
