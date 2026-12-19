package viewmodel

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/screens/filepicker"
	"crude/tui/ui"
	"crude/workspace/fileio"
)

// Keep snapshots in the draft until the user chooses Open on GitHub. Paths
// are for deduplication only: neither names nor bytes enter the issue URL.
type bugAttachment struct {
	name, path string
	data       []byte
}

type bugFilesReadMsg struct {
	state   *bugReportState
	files   []bugAttachment
	problem string
}

func bugAttachLabel(tokens *ui.TokenSet, count int) string {
	label := "Attach"
	if count > 0 {
		label = fmt.Sprintf("Files (%d)", count)
	}
	return label + " " + ui.DropdownChevron(tokens)
}

func (m *App) openBugAttachmentMenu(state *bugReportState) tea.Cmd {
	window := m.overlayHost.Window(bugReportOverlay)
	host := windowContentHost(window)
	if host == nil {
		return nil
	}
	bar := state.dialog.Actions()
	r, ok := host.ScreenRect(bar.ID())
	button, found := bar.ButtonBounds(actionBugReportAttach)
	if !ok || !found || button.Empty() {
		return nil
	}
	x, y := window.Position()
	button.X += x + r.X
	button.Y += y + r.Y
	current := func() bool { return m.bugReport == state && !state.busy && !state.picking }
	menu := &ui.ContextMenuState{Title: "Report attachments"}
	menu.Sections = []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{
		{Label: "Add files…", Action: func() {
			if current() {
				if m.overlayHost.IsOpen(ui.OverlayFilePicker) {
					m.setBugReportProblem(state, "Close the other file picker first.")
					return
				}
				m.openPicker(m.ws.RootPath(), filepicker.ModeFile)
				state.picking = true
			}
		}},
		{Label: "Paste screenshot", Action: func() {
			if current() {
				m.setBugReportBusy(state, true)
				m.menus.command = m.clipboardAsyncCommand(m.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{
					operation: clipboardAsyncPasteInputImage, report: state,
				}))
			}
		}},
	}}}
	if len(state.files) > 0 {
		remove := ui.ContextMenuSection{SectionLabel: "Remove attachment"}
		for i, file := range state.files {
			remove.Items = append(remove.Items, ui.ContextMenuItem{
				Label: file.name, FilePath: file.name, Detail: fmt.Sprintf("#%d", i+1), Action: func() {
					if current() && i < len(state.files) && state.files[i].name == file.name {
						state.files = slices.Delete(state.files, i, i+1)
						m.refreshBugAttachments(state, "")
					}
				},
			})
		}
		menu.Sections = append(menu.Sections, remove)
	}
	return m.openMenuFor(button, menu)
}

func (m *App) refreshBugAttachments(state *bugReportState, problem string) {
	m.setBugReportBusy(state, false)
	state.dialog.Actions().SetLabel(actionBugReportAttach, bugAttachLabel(m.rootHost.Tokens(), len(state.files)))
	m.setBugReportProblem(state, problem)
}

func (s *bugReportState) remainingBytes() int {
	remaining := int(coreprotocol.MaxFileRead)
	for _, file := range s.files {
		remaining -= len(file.data)
	}
	return remaining
}

func (m *App) applyBugScreenshot(state *bugReportState, result clipboardAsyncResultMsg) {
	if state != m.bugReport {
		return
	}
	switch {
	case result.operationErr != nil || len(result.imageData) == 0:
		m.refreshBugAttachments(state, "Copy a screenshot first.")
	case len(result.imageData) > state.remainingBytes():
		m.refreshBugAttachments(state, "Files must total 64 MiB or less.")
	default:
		name := "Screenshot." + strings.TrimPrefix(result.imageMIME, "image/")
		state.files = append(state.files, bugAttachment{name: name, data: result.imageData})
		m.refreshBugAttachments(state, "")
	}
}

func (m *App) readBugReportFiles(state *bugReportState, paths []string) tea.Cmd {
	m.setBugReportBusy(state, true)
	m.setBugReportProblem(state, "Reading attachments…")
	files, connected := m.ws.(shellport.ClientFiles)
	root, remaining := m.ws.RootPath(), state.remainingBytes()
	seen := make(map[string]bool)
	for _, file := range state.files {
		seen[file.path] = true
	}
	return m.clientIOCommand(context.Background(), func(parent context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(parent, diagnosticsReportTimeout)
		defer cancel()
		msg := bugFilesReadMsg{state: state}
		for _, path := range paths {
			if path == "" || seen[path] {
				continue
			}
			seen[path] = true
			name := desktopBaseName(path)
			reader, external := paneReadAuthority(files, connected, root, path)
			data, err := readPaneImage(ctx, reader, path, external)
			if err != nil {
				msg.problem = "Cannot read " + name
				if ctx.Err() != nil {
					break
				}
				continue
			}
			if len(data) > remaining {
				msg.problem = "Files must total 64 MiB or less."
				continue
			}
			remaining -= len(data)
			msg.files = append(msg.files, bugAttachment{name: name, path: path, data: data})
		}
		return msg
	})
}

func (m *App) applyBugReportFiles(msg bugFilesReadMsg) {
	if msg.state != nil && msg.state == m.bugReport {
		msg.state.files = append(msg.state.files, msg.files...)
		m.refreshBugAttachments(msg.state, msg.problem)
	}
}

// GitHub's issue form accepts local files by drag and drop, not URL
// parameters. Keep the private folder until shell shutdown, like previews.
func prepareBugAttachments(ctx context.Context, async *appAsyncIOState, files []bugAttachment, logs string) (string, error) {
	dir, err := os.MkdirTemp("", "crude-report-")
	if err != nil {
		return "", err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	for i, file := range files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		// A numeric prefix keeps duplicate basenames and Windows device
		// names distinct and safe, without changing file extensions.
		name := fmt.Sprintf("%02d-%s", i+1, file.name)
		if err := os.WriteFile(filepath.Join(dir, name), file.data, 0600); err != nil {
			return "", err
		}
	}
	if logs != "" {
		data, err := fileio.ReadRegularNoFollow(ctx, logs, coreprotocol.MaxFileRead)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(logs)), data, 0600); err != nil {
			return "", err
		}
	}
	async.mu.Lock()
	defer async.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	async.desktopCaches = append(async.desktopCaches, dir)
	keep = true
	return dir, nil
}
