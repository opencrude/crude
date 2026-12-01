package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
)

const gitShelfConfirmOverlay ui.OverlayID = "git-shelf-confirm"

type gitShelfMsg struct {
	target  gitRefTarget
	port    shellport.GitShelf
	shelves []workspace.GitShelfSummary
	preview workspace.GitShelfPreview
	name    string
	err     error
}

func (m *App) gitShelfTarget() (gitRefTarget, shellport.GitShelf, bool) {
	port, ok := m.ws.(shellport.GitShelf)
	if !ok || m.gitPanel == nil {
		return gitRefTarget{}, nil, false
	}
	target := gitRefTarget{owner: m.workspaceSwitchGen.Load(), repositoryGen: m.gitRepositoryGen, root: m.gitPanel.Snapshot().RepositoryRoot}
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
	snapshot := m.filterGitChangelist(m.gitPanel.Snapshot())
	var files []workspace.GitChange
	for _, change := range snapshot.Changes {
		if change.Area == workspace.GitAreaWorking && change.Code == "M" {
			files = append(files, change)
		}
	}
	m.openGitShelfSelection(target, files, nil, 0)
}

func (m *App) openGitShelfSelection(target gitRefTarget, files, selected []workspace.GitChange, cursor int) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	controls := []ui.ContextMenuItem{{Label: "Cancel"}, {
		Label: fmt.Sprintf("Continue with %d files…", len(selected)), Disabled: len(selected) == 0 || len(selected) > 200,
		Action: func() {
			if m.gitRefTargetCurrent(target) {
				m.promptGitShelf(selected)
			}
		},
	}}
	items := make([]ui.ContextMenuItem, 0, len(files))
	for i, file := range files {
		at := slices.Index(selected, file)
		mark := "[ ] "
		if at >= 0 {
			mark = "[x] "
		}
		items = append(items, ui.ContextMenuItem{Label: mark + file.Path, Action: func() {
			next := slices.Clone(selected)
			if at >= 0 {
				next = slices.Delete(next, at, at+1)
			} else {
				next = append(next, file)
			}
			m.openGitShelfSelection(target, files, next, i+2)
		}})
	}
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No modified tracked files to shelve", Disabled: true})
	}
	m.openGitGroupMenu("Select files to shelve", []ui.ContextMenuSection{{Items: controls}, {Items: items}}, cursor)
}

func (m *App) promptGitShelf(changes []workspace.GitChange) {
	target, port, ok := m.gitShelfTarget()
	if !ok || len(changes) == 0 {
		return
	}
	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		if change.Area != workspace.GitAreaWorking || change.Code != "M" {
			m.reportGitRefError(errors.New("Select only modified tracked files from Working changes."))
			return
		}
		paths = append(paths, change.Path)
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	m.openTextPrompt(ui.TextPromptGeneric, "Shelve selected files", "Name this set of working changes.", "", func(value string) error {
		if !m.gitRefTargetCurrent(target) {
			return workspace.ErrGitReviewStale
		}
		name := strings.TrimSpace(value)
		if name == "" || len(name) > 128 {
			return errors.New("Enter a shelf name of at most 128 bytes.")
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
		m.openGitPushMenu("Shelves", items)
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
	m.gitShelfConfirm = func(index int) tea.Cmd {
		if index < 0 {
			return nil
		}
		m.overlayHost.Close(gitShelfConfirmOverlay)
		if index != 0 || !m.gitRefTargetCurrent(msg.target) {
			return nil
		}
		if m.gitPanel.Writing() || m.gitPanel.RemoteBusy() != "" || m.gitReadsInFlight != 0 {
			m.reportGitRefError(errors.New("Finish the current Git action and try again."))
			return nil
		}
		return m.sourceControlMutation(notice, nil, func(ctx context.Context, _ shellport.GitService) error {
			if msg.target.owner != m.workspaceSwitchGen.Load() {
				return context.Canceled
			}
			if restore {
				_, err := msg.port.RestoreGitShelf(ctx, msg.target.root, msg.preview)
				return err
			}
			_, err := msg.port.CreateGitShelf(ctx, msg.target.root, msg.name, msg.preview)
			return err
		})
	}
	m.openConfirmModal(gitShelfConfirmOverlay, frame, m.gitShelfConfirm, func() { m.gitShelfConfirm = nil })
}
