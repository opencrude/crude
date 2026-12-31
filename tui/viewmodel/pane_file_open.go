package viewmodel

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/internal/clientstate"
	"crude/text/indentation"
	"crude/tui/editor"
	"crude/tui/imagepreview"
	"crude/tui/largetext"
	"crude/tui/placenav"
	"crude/tui/scene3d"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/notebookview"
	"crude/tui/screens/pdfview"
	"crude/tui/textsource"
	"crude/tui/window"
	"crude/types/insight"
	"crude/types/usertext"
	"crude/workspace/document"
	"crude/workspace/fileio"
)

type paneFilePrepared struct {
	config      indentation.Choices
	configPath  string
	configErr   error
	configRead  bool
	path        string
	requested   string
	buffer      *editor.Buffer
	err         error
	existing    bool
	imageFile   bool
	image       *paneImageSnapshot
	imageTab    window.TabID
	modelFile   bool
	model       *scene3d.Scene
	modelFiles  []string // the files that model refers to
	modelTab    window.TabID
	pdfFile     bool
	recovery    clientstate.EditorRecoveryRecord
	recoveryErr error
	snapshot    *document.Snapshot
	// large is the first page of a text file too large for the
	// editor; it opens in a large tab.
	large         *coreprotocol.FileRange
	largeExternal bool
}

type paneFilesOpenedMsg struct {
	entryFile         string
	clickedSource     bool
	seq, generation   uint64
	configGeneration  uint64
	manager           *editor.BufferManager
	win               *window.Window
	group, initiated  window.GroupID
	selected          window.TabID
	files             []paneFilePrepared
	landing           *fileio.ProjectSearchMatch
	refs              *liveDocumentRefs
	diagnosticFacts   *insight.Diagnostics
	position          *insight.LSPDiagnostic // raw UTF-16 range, including point locations
	filePosition      *editor.Position       // model-authored one-based source reference, converted to zero-based
	restore           *placenav.Location     // Go Back/Forward place of a reopened file
	attachment        *attachmentOpenState
	notebook          *notebookview.Screen // source of an output copy
	attachmentCaption bool                 // editable paste media uses its chip caption as a title
	// attachmentCopy names the captured attachment that an unnamed copy shows.
	attachmentCopy string
	navigation     *paneNavigation
	// window = landed tab in its own window (Open in window).
	window bool
	// activePath selects the remembered document after a restored pane opens.
	activePath  string
	treeTotal   int
	places      map[string]textsource.Place
	pdfPlaces   map[string]pdfview.Place
	folds       map[string]*editor.FoldMemory
	indentation map[string]indentation.Choices
	// restoring accepts several pane opens queued by one layout restoration.
	restoring bool
	// restoreForeground keeps the remembered active pane focused while other
	// panes reopen in the background.
	restoreForeground bool
}

// openPaneFiles captures ownership on Update, but reads only in the command.
// Its private manager cannot publish buffers into a closed/replaced workspace.
func (m *App) openPaneFiles(paths []string, group window.GroupID) tea.Cmd {
	return m.openPaneFilesContext(context.Background(), paths, group)
}

func (m *App) openPaneFilesContext(ctx context.Context, paths []string, group window.GroupID) tea.Cmd {
	return m.openPaneFilesChecked(ctx, paths, group, false)
}

// openPaneFilesChecked opens paths; with existing set, a path opens only if
// it is an open named buffer or an existing file, and no document is created.
func (m *App) openPaneFilesChecked(ctx context.Context, paths []string, group window.GroupID, existing bool) tea.Cmd {
	return m.preparePaneFiles(ctx, paths, group, paneFileOptions{existing: existing})
}

type paneFileOptions struct {
	treeTotal int
	existing  bool
	window    bool
	newFile   string
	// A rendered picture has already been identified by content. Never
	// open it as text, even when it has no filename or extension.
	picture  bool
	embedded string
	// In this mode the inputs are retained document IDs, never viewer or
	// disk paths. The map holds display names for a failed or stale open.
	unsaved map[string]string
}

// closeDocumentTab records only a committed close, never a request still
// waiting on Save / Discard / Cancel. A later explicit open is a new intent.
func (m *App) closeDocumentTab(id window.TabID) {
	tab := m.Win.TabByID(id)
	if tab == nil {
		return
	}
	path := tab.Resource.ID
	if m.Win.CloseTabByID(id) != window.CloseNone && path != "" {
		if m.panes.closedFiles == nil {
			m.panes.closedFiles = make(map[string]bool)
		}
		m.panes.closedFiles[path] = true
	}
}

func (m *App) preparePaneFiles(ctx context.Context, paths []string, group window.GroupID, options paneFileOptions) tea.Cmd {
	m.panes.fileOpenSeq++ // An empty request also cancels an earlier pending open.
	m.panes.closedFiles = nil
	if len(paths) == 0 || m.Win == nil || m.editor.buffers == nil || !m.Win.HasGroup(group) {
		return nil
	}
	m.places.phone.opening = true
	msg := paneFilesOpenedMsg{seq: m.panes.fileOpenSeq, generation: m.workspaces.switchGen.Load(), configGeneration: m.editor.configGeneration, manager: m.editor.buffers,
		win: m.Win, group: group, initiated: m.Win.ActiveGroup()}
	if tab := m.Win.ActiveTab(); tab != nil {
		msg.selected = tab.ID
	}
	// Copy the caller-owned slice before asynchronous execution.
	paths = append([]string(nil), paths...)
	live, connected := m.ws.(shellport.LiveDocuments)
	files, remoteFiles := m.ws.(shellport.ClientFiles)
	root := m.ws.RootPath()
	ws := m.ws
	// The inspected missing leaf is a new text document even when its name
	// happens to have an image extension. The document writer still checks
	// whether a file appeared before Save.
	viewer := func(path string) bool { return options.unsaved == nil && path != options.newFile }
	msg.window = options.window
	if options.treeTotal > 0 {
		msg.activePath = paths[0]
		msg.treeTotal = options.treeTotal
	}
	isImage := func(path string) bool { return options.picture || viewer(path) && imagepreview.RasterPath(path) }
	isModel := func(path string) bool { return viewer(path) && modelFilePath(path) }
	isPDF := func(path string) bool { return viewer(path) && pdfFilePath(path) }
	existingImages := make(map[string]window.TabID)
	existingModels := make(map[string]window.TabID)
	var imageStore *paneImageStore
	var imageLane chan struct{}
	if slices.ContainsFunc(paths, isImage) {
		imageStore, imageLane = m.images.residency.snapshotOwner()
		for _, tab := range m.Win.GroupTabs(group) {
			if isImageTab(&tab) {
				existingImages[tab.Resource.ID] = tab.ID
			}
		}
	}
	if slices.ContainsFunc(paths, isModel) {
		imageLane = m.images.residency.workLane()
		for _, tab := range m.Win.GroupTabs(group) {
			if isModelTab(&tab) {
				existingModels[tab.Resource.ID] = tab.ID
			}
		}
	}
	if connected {
		if m.editor.openRefs == nil || m.editor.openRefs.owner != m.ws {
			m.editor.openRefs = &liveDocumentRefs{owner: m.ws, live: live, counts: make(map[string]int)}
		}
		msg.refs = m.editor.openRefs
	}
	loadRecovery := m.prepareEditorRecovery()
	command := m.clientIOCommand(ctx, func(owner context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(owner, 2*time.Minute)
		defer cancel()
		prepared := editor.NewBufferManager()
		for _, path := range paths {
			if image, model, pdf := isImage(path), isModel(path), isPDF(path); image || model || pdf {
				// A viewer file is read once through the client file
				// authority; it never becomes a text document.
				file := paneFilePrepared{path: path, requested: path, imageFile: image, modelFile: model, pdfFile: pdf}
				if options.embedded != "" {
					file.image, file.err = prepareImageSnapshot(ctx, imageStore, imageLane, func() ([]byte, error) {
						data, _, err := imagepreview.DataURI(options.embedded)
						return data, err
					})
					if file.image != nil {
						file.path = attachmentWindowPrefix + "embedded/" + hex.EncodeToString(file.image.digest[:]) + "/" + path
					}
					msg.files = append(msg.files, file)
					continue
				}
				if remoteFiles {
					file.path = files.CanonicalClientPath(path)
				} else {
					abs, err := filepath.Abs(path)
					file.err = err
					if err == nil {
						file.path = filepath.Clean(abs)
					}
				}
				readFiles, external := paneReadAuthority(files, remoteFiles, root, file.path)
				switch {
				case image:
					file.imageTab = existingImages[file.path]
					if file.err == nil && file.imageTab == 0 {
						file.image, file.err = preparePaneImage(ctx, readFiles, file.path, external, imageStore, imageLane)
					}
				case model:
					file.modelTab = existingModels[file.path]
					if file.err == nil && file.modelTab == 0 {
						file.model, file.modelFiles, file.err = preparePaneModel(ctx, readFiles, file.path, external, imageLane)
					}
				case options.existing && file.err == nil:
					// The PDF pane reads the file later. A reference to a
					// missing file must not open that pane.
					file.err = missingViewerFile(ctx, readFiles, file.path, external)
				}
				msg.files = append(msg.files, file)
				continue
			}
			if connected {
				s, err := msg.refs.open(ctx, path, options)
				first, external, err := prepareLargeFile(ctx, ws, root, path, err)
				if first != nil {
					msg.files = append(msg.files, paneFilePrepared{path: first.Path, requested: path, large: first, largeExternal: external})
					continue
				}
				file := paneFilePrepared{path: documentEditorKey(s), requested: path, err: err, snapshot: &s}
				if err != nil && options.unsaved != nil {
					file.requested = options.unsaved[path]
				}
				if config := s.OpenConfig; config != nil {
					file.configRead, file.configPath, file.config = true, config.Path, config.Choices
					if config.Error != "" {
						file.configErr = errors.New(config.Error)
					}
					s.OpenConfig = nil
				}
				if err == nil {
					file.recovery, file.recoveryErr = loadRecovery(recoveryKeyForDocument(s))
				}
				msg.files = append(msg.files, file)
				continue
			}
			abs, err := filepath.Abs(path)
			file := paneFilePrepared{path: path, requested: path, err: err}
			if err == nil {
				file.path = filepath.Clean(abs)
				// Reading the manager's mutex-protected registry is safe. Do
				// not read an already open document from disk, even privately.
				file.existing = msg.manager.Get(file.path) != nil
				if !file.existing {
					file.buffer, file.err = prepared.OpenPath(file.path, options.existing)
				}
			}
			msg.files = append(msg.files, file)
		}
		return msg
	})
	return func() tea.Msg {
		result := command()
		if result == nil {
			// Several callers decorate the typed completion. A command cancelled
			// before admission has no acquired resources or files to install.
			return msg
		}
		return result
	}
}

// createPaneUntitled captures the target pane and attachment before asking the
// core to create a document. A late result cannot retarget a replacement pane.
func (m *App) createPaneUntitled(group window.GroupID) tea.Cmd {
	return m.createPaneText(group, nil)
}

func (m *App) createPaneText(group window.GroupID, output *notebookview.OutputRequest) tea.Cmd {
	m.panes.fileOpenSeq++
	live, ok := m.ws.(shellport.LiveDocuments)
	if !ok || m.Win == nil || m.editor.buffers == nil || !m.Win.HasGroup(group) {
		return nil
	}
	if _, ok := m.ws.(shellport.UntitledDocuments); !ok {
		m.Feedback.NotifyError("Cannot create a new buffer in this workspace.")
		return nil
	}
	msg := paneFilesOpenedMsg{seq: m.panes.fileOpenSeq, generation: m.workspaces.switchGen.Load(), configGeneration: m.editor.configGeneration,
		manager: m.editor.buffers, win: m.Win, group: group, initiated: m.Win.ActiveGroup()}
	if tab := m.Win.ActiveTab(); tab != nil {
		msg.selected = tab.ID
	}
	if m.editor.openRefs == nil || m.editor.openRefs.owner != m.ws {
		m.editor.openRefs = &liveDocumentRefs{owner: m.ws, live: live, counts: make(map[string]int)}
	}
	msg.refs = m.editor.openRefs
	parent := context.Background()
	if output != nil {
		msg.notebook, parent = output.Owner, output.Owner.Context()
	}
	return m.clientIOCommand(parent, func(owner context.Context) tea.Msg {
		var name, text string
		if output != nil {
			name, text = output.Name, output.Text()
			if text == "" || owner.Err() != nil {
				return nil
			}
		}
		ctx, cancel := context.WithTimeout(owner, 30*time.Second)
		defer cancel()
		snapshot, err := msg.refs.createUntitled(ctx, name, text)
		msg.files = []paneFilePrepared{{path: documentEditorKey(snapshot), snapshot: &snapshot, err: err}}
		return msg
	})
}

func (m *App) applyPaneFilesOpened(msg paneFilesOpenedMsg) tea.Cmd {
	m.places.phone.opening = false
	if msg.restoring && msg.generation == m.workspaces.switchGen.Load() {
		m.panes.restoring = max(0, m.panes.restoring-1)
	}
	if a := msg.attachment; a != nil {
		if !m.ownsAttachmentOpen(a) {
			return releasePaneDocuments(msg)
		}
		defer m.composer.cancelAttachmentOpen()
		current, ok := a.store.Reference(a.ref.ID)
		if !ok || current != a.ref {
			return releasePaneDocuments(msg)
		}
	}
	if msg.navigation != nil && !m.navigationCurrent(msg.navigation.owner) {
		return releasePaneDocuments(msg)
	}
	if msg.restoring {
		if m.panes.fileOpenSeq > m.panes.restoreCeiling {
			return releasePaneDocuments(msg)
		}
	} else if msg.seq != m.panes.fileOpenSeq {
		return releasePaneDocuments(msg)
	}
	if msg.generation != m.workspaces.switchGen.Load() || msg.manager != m.editor.buffers ||
		msg.win != m.Win || m.Win == nil || !m.Win.HasGroup(msg.group) {
		return releasePaneDocuments(msg)
	}
	if len(m.panes.closedFiles) != 0 {
		// Release just the cancelled items. The rest of a batch, including
		// independent documents in a split layout, still belongs to the user.
		files := msg.files[:0]
		for i, file := range msg.files {
			if m.panes.closedFiles[file.path] || m.panes.closedFiles[file.requested] {
				if len(msg.files) == 1 {
					return releasePaneDocuments(msg)
				}
				dropped := msg
				dropped.files = msg.files[i : i+1]
				if release := releasePaneDocuments(dropped); release != nil {
					m.editor.commands = append(m.editor.commands, release)
				}
				continue
			}
			files = append(files, file)
		}
		msg.files = files
		if len(files) == 0 {
			return nil
		}
	}
	if msg.navigation != nil && !m.navigationLandingMatches(msg) {
		m.closeNavigation()
		if len(msg.files) == 1 && msg.files[0].err != nil {
			m.Feedback.NotifyFailure("Could not open the location", msg.files[0].err)
		} else if len(msg.files) == 1 && (msg.files[0].recoveryErr != nil || len(msg.files[0].recovery.Payload) != 0) {
			m.Feedback.NotifyInfo("This file has unsaved changes from an earlier edit. Open the file to review them first.")
		} else {
			m.Feedback.NotifyInfo("The file changed. Ask for the location again.")
		}
		return releasePaneDocuments(msg)
	}
	currentGroup := m.Win.ActiveGroup()
	currentTab := window.TabID(0)
	if tab := m.Win.ActiveTab(); tab != nil {
		currentTab = tab.ID
	}
	foreground := currentGroup == msg.initiated && currentTab == msg.selected
	if msg.notebook != nil && (!foreground || m.activeNotebook() != msg.notebook || msg.notebook.Context().Err() != nil) {
		return releasePaneDocuments(msg)
	}
	if msg.window {
		if !foreground {
			return releasePaneDocuments(msg)
		}
		if len(msg.files) == 1 && msg.files[0].imageFile && msg.files[0].err == nil {
			if id := m.attachmentTab(msg.files[0].path, msg.group); id != 0 && isImageTab(m.Win.TabByID(id)) && m.Win.IsFloating(m.Win.GroupOf(id)) {
				m.focusAttachmentTab(id, nil)
				return releasePaneDocuments(msg)
			}
		}
	}
	if msg.restoring {
		foreground = msg.restoreForeground
	}
	if msg.attachment != nil {
		if !foreground {
			return releasePaneDocuments(msg)
		}
		// Once the document owner resolves the path, check again. A view can
		// have appeared during preparation, or the host can canonicalize the path.
		if len(msg.files) == 1 && msg.files[0].err == nil && msg.files[0].path != "" {
			if tab := m.attachmentTab(msg.files[0].path, msg.group); tab != 0 {
				m.focusAttachmentTab(tab, msg.filePosition)
				m.revealCellReference(msg.attachment.ref)
				return releasePaneDocuments(msg)
			}
		}
	}
	opened := false
	var failures, evidence []string
	var revealPath string
	failed := func(file paneFilePrepared, err error) {
		if msg.restoring && msg.entryFile != file.requested {
			return
		}
		path := file.requested
		if path == "" {
			path = file.path
		}
		reason := usertext.Reason(err)
		switch {
		case file.modelFile:
			reason = modelOpenFailure(err)
		case reason == "" && file.imageFile:
			reason = "Crude cannot read this image. Check its format and size."
		case reason == "":
			reason = "Crude cannot open this file. Check its format and permissions."
		}
		if len(msg.files) == 1 && file.modelFile {
			m.Feedback.NotifyErrorDetail(reason+" "+filepath.Base(path), err.Error())
			return
		}
		var fault *coreprotocol.Fault
		if errors.As(err, &fault) && (fault.Code == coreprotocol.FaultFileNotEditable || fault.Code == coreprotocol.FaultFileTooLarge) {
			revealPath = path
		}
		failures = append(failures, path+"\n"+reason)
		evidence = append(evidence, err.Error())
	}
	for _, file := range msg.files {
		if file.large != nil {
			if m.showPaneLarge(file.path, msg.group, foreground, file.large, file.largeExternal) {
				if place, ok := msg.places[file.requested]; ok {
					if tab := m.Win.GroupTabByTitle(msg.group, largeTabTitle(file.path)); tab != nil {
						if view := m.panes.largeView(tab.ID); view != nil {
							view.Restore(place)
						}
					}
				}
				opened = true
			} else {
				failed(file, largetext.ErrTooLarge)
			}
			continue
		}
		if file.err != nil && (file.imageFile || file.modelFile || file.pdfFile || file.snapshot != nil) {
			failed(file, file.err)
			continue
		}
		if file.imageFile {
			if file.imageTab != 0 {
				current := m.Win.GroupTabByTitle(msg.group, imageTabTitle(file.path))
				if current == nil || current.ID != file.imageTab {
					continue
				}
			}
			if m.showPaneImage(file.path, msg.group, foreground, file.image) {
				opened = true
			} else {
				failed(file, errors.New("image view unavailable"))
			}
			continue
		}
		if file.pdfFile {
			// The view opens the file itself and shows why it cannot.
			if m.showPanePDF(file.path, msg.group, foreground) {
				if place, ok := msg.pdfPlaces[file.requested]; ok {
					if tab := m.Win.GroupTabByTitle(msg.group, pdfTabTitle(file.path)); tab != nil {
						if view := m.panes.pdfView(tab.ID); view != nil {
							view.Restore(place)
						}
					}
				}
				opened = true
			} else {
				failed(file, errors.New("PDF view unavailable"))
			}
			continue
		}
		if file.modelFile {
			if file.modelTab != 0 {
				current := m.Win.GroupTabByTitle(msg.group, modelTabTitle(file.path))
				if current == nil || current.ID != file.modelTab {
					continue
				}
			}
			if m.showPaneModel(file.path, msg.group, foreground, file.model, file.modelFiles) {
				opened = true
			} else {
				failed(file, errors.New("model view unavailable"))
			}
			continue
		}
		if file.snapshot != nil {
			if err := m.installLiveEditor(*file.snapshot); err != nil {
				failed(file, err)
				m.editor.commands = append(m.editor.commands, msg.refs.releaseCmd(file.snapshot.ID))
				continue
			}
			m.installPreparedEditorConfiguration(m.EditorState.Tabs[file.path].Editor, file, msg.configGeneration)
			state := m.editor.live[m.EditorState.Tabs[file.path].Editor.Primary()]
			if state.refs != nil {
				// Reopening an already live view must not reinstall an older private
				// recovery over edits made since that view was first opened.
			} else if file.recoveryErr != nil {
				m.showOperationError("Could not load the unsaved changes for this file", file.recoveryErr)
			} else if err := m.installEditorRecovery(m.EditorState.Tabs[file.path].Editor, file.recovery); err != nil {
				m.showOperationError("Could not restore the unsaved changes for this file", err)
			}
			if state.refs == nil {
				state.refs = msg.refs
			} else {
				m.editor.commands = append(m.editor.commands, msg.refs.releaseCmd(file.snapshot.ID))
			}
			// The file opens where it was requested. A view elsewhere stays
			// where it is; this pane gets its own view of the same document.
			if view := m.showDocument(file.path, msg.group, foreground); view != nil {
				m.placeOpenedPlan(msg.seq, view, msg.group)
				if msg.restoring {
					view.Editor.RestoreFolds(msg.folds[file.path])
					view.Editor.RestoreIndentationChoices(msg.indentation[file.path])
				}
				opened = true
			}
			continue
		}
		// A file opened/edited during preparation is authoritative, including
		// when the delayed disk read failed after the file was removed.
		buf := m.editor.buffers.Get(file.path)
		if buf == nil && file.existing {
			// Explicit close/retarget while the command ran wins.
			continue
		}
		if buf == nil && file.err != nil {
			failed(file, file.err)
			continue
		}
		if buf == nil {
			buf = m.editor.buffers.InstallPrepared(file.buffer)
		}
		if buf == nil {
			failed(file, errors.New("editor buffer unavailable"))
			continue
		}
		m.installEditorBuffer(buf)
		if view := m.showDocument(buf.Path, msg.group, foreground); view != nil {
			if msg.restoring {
				view.Editor.RestoreFolds(msg.folds[buf.Path])
				view.Editor.RestoreIndentationChoices(msg.indentation[buf.Path])
			}
			opened = true
		}
	}
	if opened && foreground && !msg.restoring {
		m.leaveCompactNavigator() // the list stayed until the file was ready
	}
	if len(failures) > 0 {
		title := "Could not open the file"
		if len(failures) > 1 {
			title = "Could not open these files"
		}
		prompt := operationIssuePrompt{Title: title, Summary: strings.Join(failures, "\n\n")}
		if len(failures) == 1 && revealPath != "" && msg.attachmentCopy == "" {
			prompt.action = m.failedFileAction(revealPath)
		}
		m.presentOperationIssuePrompt(prompt, strings.Join(evidence, "\n"))
	}
	if a := msg.attachment; a != nil && msg.attachmentCaption && opened && len(msg.files) == 1 {
		if doc := m.EditorState.Tabs[msg.files[0].path]; doc != nil {
			doc.Editor.SetDisplayTitle(a.ref.Caption())
			m.syncEditorTabPresentation()
			if msg.attachmentCopy != "" {
				if m.editor.attachmentCopies == nil {
					m.editor.attachmentCopies = make(map[string]string)
				}
				m.editor.attachmentCopies[msg.attachmentCopy] = msg.files[0].path
			}
		}
	}
	if msg.treeTotal > len(msg.files) {
		openedCount := 0
		for _, file := range msg.files {
			if file.err == nil {
				openedCount++
			}
		}
		m.Feedback.NotifyInfo(fmt.Sprintf("Opened %d of %d files.", openedCount, msg.treeTotal))
	}
	if msg.activePath != "" {
		// A restored pane reopens its last selected document, not simply the
		// last file in the remembered order.
		activePath := msg.activePath
		for _, file := range msg.files {
			if file.requested == activePath && file.err == nil && file.path != "" {
				activePath = file.path
				break
			}
		}
		tab := m.Win.GroupTabByTitle(msg.group, m.editorTabTitle(activePath))
		if tab == nil {
			tab = m.Win.GroupTabByTitle(msg.group, imageTabTitle(activePath))
		}
		if tab == nil {
			tab = m.Win.GroupTabByTitle(msg.group, modelTabTitle(activePath))
		}
		if tab == nil {
			tab = m.Win.GroupTabByTitle(msg.group, pdfTabTitle(activePath))
		}
		if tab != nil {
			if msg.entryFile == msg.activePath && m.fileOnly() {
				m.showFileEntryNotice(msg.entryFile)
			}
			if foreground {
				m.Win.SwitchTo(m.Win.IndexOf(tab.ID))
			} else {
				m.Win.SelectGroupTab(msg.group, tab.ID)
			}
		}
	}
	if !foreground {
		// Restore the exact group even if it has no tab; selecting only a tab
		// cannot represent a user's deliberate empty-pane focus.
		if currentTab != 0 && m.Win.GroupOf(currentTab) == currentGroup {
			m.Win.SwitchTo(m.Win.IndexOf(currentTab))
		}
		if !m.Win.FocusGroup(currentGroup) {
			m.handleTabSwitch()
			m.forceFrame()
		}
		return nil
	}
	if !opened {
		m.Win.FocusGroup(currentGroup)
		return nil
	}
	m.handleTabSwitch()
	if msg.attachment != nil {
		m.revealAttachmentWindow()
		m.revealCellReference(msg.attachment.ref)
	}
	if msg.navigation != nil {
		m.applyNavigationLanding(msg)
	}
	m.applyNavRestore(msg.restore)
	if p := msg.filePosition; p != nil && len(msg.files) > 0 && foreground {
		if v := m.activeLargeView(); v != nil && v.Doc().Path() == msg.files[len(msg.files)-1].path {
			if err := v.GoToLine(int64(p.Line), int64(p.Col)); err != nil {
				m.Feedback.NotifyFailure("Could not go to the line", err)
			}
		}
	}
	if p := msg.filePosition; p != nil && m.EditorState.Editor != nil && len(msg.files) > 0 &&
		m.EditorState.ActiveView == msg.files[len(msg.files)-1].path {
		ed := m.EditorState.Editor
		if match := msg.landing; match != nil && msg.clickedSource && ed.LineText(p.Line) != match.LineText {
			m.Feedback.NotifyInfo("The line changed. Choose its new location.")
		} else {
			m.landSourcePosition(ed, *p)
		}
	}
	if p := msg.position; p != nil && m.EditorState.Editor != nil && m.EditorState.ActiveView == msg.files[len(msg.files)-1].path {
		ed := m.EditorState.Editor
		valid := true
		if f := msg.diagnosticFacts; f != nil && f.FromProjectCheck() {
			// The open document replaces the project view of this file.
			// The location came from the same disk text unless the buffer
			// already had unsaved changes.
			valid = f.Boundary.Source.Path == ed.FilePath() && !ed.Modified()
		} else if f != nil {
			current, ok := m.ws.LSPMgr().FileDiagnostics(ed.FilePath())
			valid = ok && current.ID == f.ID && ed.MatchesDiagnosticSource(current) && ed.MatchesDiagnosticSource(*f)
		}
		if !valid {
			m.Feedback.NotifyInfo("The file changed. Select the problem again.")
		} else if err := ed.SetLSPDiagnosticPosition(*p); err != nil {
			m.Feedback.NotifyFailure("Could not go to the problem", err)
		}
		ed.ScrollToCursor()
	}
	if tab := m.Win.ActiveTab(); msg.window && tab != nil && (m.isEditorTabTitle(tab.Title) || isViewerTab(tab)) {
		m.openTabInWindow(tab.ID)
	}
	if match := msg.landing; match != nil && m.EditorState.ActiveView == match.Path {
		ed := m.EditorState.Editor
		line := max(0, match.Line-1)
		start, end, valid := searchLandingColumns(*match, ed.LineText(line), ed.TabWidth())
		if !match.NameOnly && !valid {
			m.Feedback.NotifyInfo("The file changed. Search again.")
		} else if !match.NameOnly {
			ed.SetCursorPosition(line, start)
			ed.SetLandingRange(line, start, end)
			ed.ScrollToCursor()
		}
	}
	m.forceFrame()
	return m.refreshEditorGitCmd()
}

// landSourcePosition makes an exact source position visible in the selected tab.
// A read-only preview has no caret, so its source opens; the live Markdown
// view and side by side already show the caret.
func (m *App) landSourcePosition(ed *editor.Editor, pos editor.Position) {
	if view := m.ensureMainPanes().view(m.Win.ActiveTab()); view != nil && view.markdown != nil &&
		view.markdown.PreviewOwnsKeys() {
		view.markdown.SetMode(markdownview.Source)
		m.markdownModeChanged()
	}
	line := max(0, min(pos.Line, ed.LineCount()-1))
	ed.SetCursorPosition(line, editor.RuneIndexToVisualColumn(ed.TabWidth(), ed.LineText(line), pos.Col))
	ed.ScrollToCursor()
	if view := m.ensureMainPanes().view(m.Win.ActiveTab()); view != nil && view.markdown != nil {
		view.markdown.RevealCaret()
	}
}

func releasePaneDocuments(msg paneFilesOpenedMsg) tea.Cmd {
	var cmds []tea.Cmd
	var images []*paneImageSnapshot
	for _, file := range msg.files {
		if msg.refs != nil && file.err == nil && file.snapshot != nil {
			cmds = append(cmds, msg.refs.releaseCmd(file.snapshot.ID))
		}
		if file.image.take() {
			images = append(images, file.image)
		}
	}
	if len(images) > 0 {
		cmds = append(cmds, func() tea.Msg {
			for _, image := range images {
				image.discard()
			}
			return nil
		})
	}
	return tea.Batch(cmds...)
}

// queueLiveNavigation captures the destination and position together. Never
// position the old active editor before the asynchronous open is installed.
func (m *App) queueLiveNavigation(path string, position insight.LSPDiagnostic) bool {
	if _, ok := m.ws.(shellport.LiveDocuments); !ok {
		return false
	}
	cmd := m.openPaneFiles([]string{path}, m.Win.ActiveGroup())
	if cmd != nil {
		m.editor.commands = append(m.editor.commands, func() tea.Msg {
			msg := cmd().(paneFilesOpenedMsg)
			msg.position = &position
			return msg
		})
	}
	return true
}

func searchLandingColumns(match fileio.ProjectSearchMatch, current string, tabW int) (int, int, bool) {
	from, to, ok := match.SourceColumns(current)
	if !ok {
		return 0, 0, false
	}
	return editor.RuneIndexToVisualColumn(tabW, current, from), editor.RuneIndexToVisualColumn(tabW, current, to), true
}

func (m *App) openTreeTabs(files []string, group window.GroupID) tea.Cmd {
	const limit = 12
	return m.preparePaneFiles(context.Background(), files[:min(limit, len(files))], group, paneFileOptions{existing: true, treeTotal: len(files)})
}
