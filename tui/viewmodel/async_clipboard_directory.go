package viewmodel

import (
	"crude/workspace/folderkind"

	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"crude/workspace/pathbrowse"
	"crude/workspace/promptrefs"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/internal/clipboard"
	"crude/tui/editor"
	"crude/tui/rendering"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/workspace/fileio"
)

type clipboardAsyncOperation uint8

const (
	clipboardAsyncWriteText clipboardAsyncOperation = iota
	clipboardAsyncPasteEditor
	clipboardAsyncPasteInputText
	clipboardAsyncPasteInputImageFirst
	clipboardAsyncPasteInputImage
	clipboardAsyncPasteNative
	clipboardAsyncReadText
	clipboardAsyncWriteFiles
	clipboardAsyncPasteFiles
)

type clipboardAsyncRequestMsg struct {
	operation   clipboardAsyncOperation
	files       *treeClipboard
	destination string
	generation  uint64
	result      <-chan clipboardAsyncResultMsg
	text        string
	editor      *editor.Editor
	// A screenshot paste belongs to a report or a composer, never both.
	report              *bugReportState
	composer            composerTarget
	inputEpoch          uint64
	overlayEpoch        uint64
	workspaceGeneration uint64
	nativePaste         ui.ClipboardPasteTarget
	// nativeDeliver re-enters the clipboard text through the component that
	// requested it (owner-keyed; it performs its own liveness checks), so
	// composite controls observe Ctrl+V exactly like a bracketed paste.
	nativeDeliver func(string) tea.Cmd
	readResult    func(string, error)
	overlay       *wm.FloatingWindow
}

type clipboardAsyncResultMsg struct {
	terminalQuery *terminalPasteQuery // intermediate wake; not a completed read
	sshQuery      bool                // final result of a terminal paste fallback over SSH
	request       clipboardAsyncRequestMsg
	paths         []string
	fileSequence  uint32
	content       string
	readable      bool
	// missingTool names the package that would let Crude read the desktop
	// clipboard, when the read failed because it is not installed.
	missingTool  string
	image        bool
	imageMIME    string
	imageBytes   int
	imageData    []byte
	operationErr error
	// inTmux confirms storage. sent suppresses a duplicate terminal request;
	// neither proves that the desktop accepted the copy.
	inTmux, sent bool
}

type clipboardAsyncBackend struct {
	readFiles    func() ([]string, uint32, error)
	writeFiles   func([]string) (uint32, error)
	read         func(clipboard.Format) []byte
	writeText    func(string) error
	terminalRead bool // a local Wayland terminal can read the current selection
	sshPaste     bool // ask the client terminal only for an explicit text paste
	// missingTool reports the package to install after a failed read.
	missingTool func() string
	// tmuxCopy and tmuxPaste reach the tmux that shows this shell; nil has none.
	tmuxCopy  func(string) (kept, sent bool)
	tmuxPaste func() (string, bool)
	tmuxQuery func(context.Context) bool
}

// browserClipboardBackend reaches no clipboard of this computer: a copy goes
// to the browser through the terminal, and the browser pastes its own text.
var browserClipboardBackend = clipboardAsyncBackend{
	read:      func(clipboard.Format) []byte { return nil },
	writeText: func(string) error { return errors.New("the browser keeps the clipboard") },
}

type clipboardAsyncJob struct {
	request clipboardAsyncRequestMsg
	backend clipboardAsyncBackend
	result  chan<- clipboardAsyncResultMsg
}

type clipboardAsyncImageStoredMsg struct {
	target     composerTarget
	store      promptrefs.SessionStore
	ref        sessiondb.Reference
	imageBytes int
	err        error
	inputEpoch uint64
	generation uint64
}

type directoryAsyncResultMsg struct {
	target     *filepickerscreen.Screen
	generation uint64
	intent     filepickerscreen.IntentToken
	listing    pathbrowse.DirectoryListing
	drives     []string
	places     []folderkind.Place
	expand     bool
	err        error
}

type directoryAsyncBrowser func(string) (pathbrowse.DirectoryListing, error)

const directoryAsyncTimeout = 10 * time.Second

type appAsyncIOState struct {
	mu sync.Mutex

	nextClipboard           uint64
	lastClipboard           uint64
	lastClipboardWrite      uint64
	clipboardBackend        clipboardAsyncBackend
	clipboardJobs           []clipboardAsyncJob
	clipboardReady          []clipboardAsyncResultMsg
	clipboardCond           *sync.Cond
	clipboardClosed         bool
	clipboardWorkerDone     chan struct{}
	terminalQuery           *terminalPasteQuery
	sshPasteThrough         uint64 // a bracketed paste superseded these remote fallback reads
	clipboardWorkerRun      bool
	nextDirectory           uint64
	latestDirectory         map[*filepickerscreen.Screen]uint64
	directoryCancel         map[*filepickerscreen.Screen]chan struct{}
	directoryBrowser        directoryAsyncBrowser
	nextPathSearch          uint64
	latestPathSearch        map[*filepickerscreen.Screen]uint64
	pathSearchCancel        map[*filepickerscreen.Screen]context.CancelFunc
	pathSearchRoot          map[*filepickerscreen.Screen]string
	pathSearchDirsOnly      map[*filepickerscreen.Screen]bool
	pathSearchHidden        map[*filepickerscreen.Screen]bool
	pathSearchCatalog       map[*filepickerscreen.Screen]pathbrowse.Catalog
	pathSearchChanges       uint64 // new and removed names so far
	pathSearchRunning       map[*filepickerscreen.Screen]bool
	pathSearchQuery         map[*filepickerscreen.Screen]string
	pathSearchIntent        map[*filepickerscreen.Screen]filepickerscreen.IntentToken
	treePathSearch          *treePathSearchState
	treeControlSequence     uint64
	detachedMessageSink     func(tea.Msg)
	detachedCommands        sync.WaitGroup
	desktopCaches           []string
	desktopLaunch           func(context.Context, string, bool) error
	browserLaunch           func(context.Context, string) error
	clientIONext            uint64
	clientIOEpoch           uint64
	clientIOJobs            map[uint64]context.CancelFunc
	clientIOWG              sync.WaitGroup
	editorRecoveryRevisions map[string]uint64
}

func asyncIOStateFor(m *App) *appAsyncIOState {
	if state := m.asyncIO.Load(); state != nil {
		return state
	}
	remote := rendering.RemoteTerminalSession()
	state := &appAsyncIOState{
		clipboardBackend: clipboardAsyncBackend{
			readFiles: clipboard.ReadFiles, writeFiles: clipboard.WriteFiles,
			terminalRead: os.Getenv("WAYLAND_DISPLAY") != "" && !remote,
			sshPaste:     remote && os.Getenv("STY") == "",
			read: func(format clipboard.Format) []byte {
				if remote {
					return nil // The SSH host does not own the user's clipboard.
				}
				return clipboard.Read(format)
			},
			writeText: func(text string) error {
				if remote {
					return errors.New("desktop clipboard is not local")
				}
				return clipboard.WriteText(text)
			},
			missingTool: func() string {
				if remote {
					return ""
				}
				return clipboard.MissingTool()
			},
			tmuxCopy:  clipboard.CopyToTmux,
			tmuxPaste: clipboard.PasteFromTmux,
		},
		latestDirectory:     make(map[*filepickerscreen.Screen]uint64),
		directoryCancel:     make(map[*filepickerscreen.Screen]chan struct{}),
		directoryBrowser:    pathbrowse.ReadDirectory,
		latestPathSearch:    make(map[*filepickerscreen.Screen]uint64),
		pathSearchCancel:    make(map[*filepickerscreen.Screen]context.CancelFunc),
		pathSearchRoot:      make(map[*filepickerscreen.Screen]string),
		pathSearchDirsOnly:  make(map[*filepickerscreen.Screen]bool),
		pathSearchHidden:    make(map[*filepickerscreen.Screen]bool),
		pathSearchCatalog:   make(map[*filepickerscreen.Screen]pathbrowse.Catalog),
		pathSearchRunning:   make(map[*filepickerscreen.Screen]bool),
		pathSearchQuery:     make(map[*filepickerscreen.Screen]string),
		pathSearchIntent:    make(map[*filepickerscreen.Screen]filepickerscreen.IntentToken),
		treePathSearch:      newTreePathSearchState(),
		clipboardWorkerDone: make(chan struct{}),
		desktopLaunch:       fileio.OpenDesktopPathContext,
		browserLaunch:       fileio.OpenConfirmedWebURL,
		clientIOJobs:        make(map[uint64]context.CancelFunc),
	}
	if remote && os.Getenv("TMUX") != "" {
		state.clipboardBackend.tmuxQuery = clipboard.QueryTmuxClipboard
	}
	state.clipboardCond = sync.NewCond(&state.mu)
	if m.asyncIO.CompareAndSwap(nil, state) {
		state.mu.Lock()
		if m.asyncIOStopped.Load() {
			state.clipboardClosed = true
			state.mu.Unlock()
			return state
		}
		state.clipboardWorkerRun = true
		state.mu.Unlock()
		go state.runClipboardWorker()
		return state
	}
	return m.asyncIO.Load()
}

func (m *App) prepareClipboardAsyncRequest(request clipboardAsyncRequestMsg) clipboardAsyncRequestMsg {
	request.workspaceGeneration = m.workspaces.switchGen.Load()
	if request.composer.model != nil {
		request.inputEpoch = request.composer.model.DraftEpoch()
	}
	if request.overlay != nil && request.overlay.ID == string(ui.OverlayTextOverlay) {
		if screen := m.sessionTextOverlay(); screen != nil {
			request.overlayEpoch = screen.OpenEpoch()
		}
	}
	state := asyncIOStateFor(m)
	// A terminal read can emit one query before its final result. Both
	// must fit even if the shell closes without consuming either message.
	result := make(chan clipboardAsyncResultMsg, 2)
	state.mu.Lock()
	if state.clipboardClosed || m.asyncIOStopped.Load() {
		state.mu.Unlock()
		return clipboardAsyncRequestMsg{}
	}
	state.nextClipboard++
	request.generation = state.nextClipboard
	request.result = result
	if request.operation == clipboardAsyncWriteText {
		state.lastClipboardWrite = request.generation
	}
	backend := state.clipboardBackend
	switch {
	case m.viewer.hosted != nil:
		// The person is at the browser. This computer's clipboard is not theirs.
		backend = browserClipboardBackend
	case request.operation == clipboardAsyncReadText:
		// A snippet or patch lookup is not permission to request text from a
		// remote terminal.
		backend.sshPaste = false
	}
	state.clipboardJobs = append(state.clipboardJobs, clipboardAsyncJob{
		request: request,
		backend: backend,
		result:  result,
	})
	state.clipboardCond.Signal()
	state.mu.Unlock()
	return request
}

// enqueueClipboardAsyncRequest is the bridge for callbacks whose signature
// cannot return tea.Cmd. Admission happens now; the detached message only
// transfers the worker's completion command back to Update.
func (m *App) enqueueClipboardAsyncRequest(request clipboardAsyncRequestMsg) {
	request = m.prepareClipboardAsyncRequest(request)
	m.runDetachedAsyncCmd(func() tea.Msg { return request })
}

func (m *App) clipboardAsyncCommand(request clipboardAsyncRequestMsg) tea.Cmd {
	if request.generation == 0 || request.result == nil {
		return nil
	}
	return func() tea.Msg {
		return <-request.result
	}
}

func (s *appAsyncIOState) runClipboardWorker() {
	defer close(s.clipboardWorkerDone)
	var terminalCopy string
	for {
		s.mu.Lock()
		for len(s.clipboardJobs) == 0 && !s.clipboardClosed {
			s.clipboardCond.Wait()
		}
		if len(s.clipboardJobs) == 0 {
			s.mu.Unlock()
			return
		}
		job := s.clipboardJobs[0]
		s.clipboardJobs[0] = clipboardAsyncJob{}
		s.clipboardJobs = s.clipboardJobs[1:]
		s.mu.Unlock()

		result := executeClipboardAsyncRequest(job.backend, job.request)
		if job.request.operation == clipboardAsyncWriteFiles {
			terminalCopy = ""
		} else if job.request.operation == clipboardAsyncWriteText {
			terminalCopy = ""
			if result.operationErr != nil {
				// OSC 52 writes have no read-back guarantee. A shell without
				// desktop clipboard access can still paste its own explicit copy.
				terminalCopy = job.request.text
			}
		} else if result.readable || result.image {
			terminalCopy = "" // A readable system clipboard is authoritative.
		} else if result.operationErr == errClipboardRead {
			// A multiplexer may swallow OSC 52 reads. Do not lose a local
			// copy or block the clipboard queue waiting for it to come back.
			// tmux has the newest copy of all its panes, also of this one.
			text, copied := "", false
			if job.backend.tmuxPaste != nil {
				text, copied = job.backend.tmuxPaste()
			}
			if copied {
				result.content, result.readable, result.operationErr = text, true, nil
			} else if terminalCopy != "" {
				result.content, result.operationErr = terminalCopy, nil
			} else if job.backend.terminalRead || job.backend.sshPaste {
				s.readTerminalPaste(job, &result)
			}
		}
		s.mu.Lock()
		s.clipboardReady = append(s.clipboardReady, result)
		s.mu.Unlock()
		job.result <- result
		close(job.result)
	}
}

var errClipboardRead = errors.New("clipboard text is unavailable")

func executeClipboardAsyncRequest(
	backend clipboardAsyncBackend,
	request clipboardAsyncRequestMsg,
) clipboardAsyncResultMsg {
	result := clipboardAsyncResultMsg{request: request}
	switch request.operation {
	case clipboardAsyncWriteFiles:
		if backend.writeFiles != nil {
			result.fileSequence, result.operationErr = backend.writeFiles(request.files.names())
		}
	case clipboardAsyncPasteFiles:
		if backend.readFiles != nil {
			result.paths, result.fileSequence, result.operationErr = backend.readFiles()
		}
	case clipboardAsyncWriteText:
		result.operationErr = backend.writeText(request.text)
		// The desktop here can be another one than the person's: tmux keeps
		// the display of the place where it started. So tmux gets every copy.
		if backend.tmuxCopy != nil {
			result.inTmux, result.sent = backend.tmuxCopy(request.text)
		}
	case clipboardAsyncPasteEditor, clipboardAsyncPasteInputText, clipboardAsyncPasteNative, clipboardAsyncReadText:
		readClipboardText(backend, &result)
	case clipboardAsyncPasteInputImageFirst, clipboardAsyncPasteInputImage:
		data := backend.read(clipboard.FmtImage)
		mime := http.DetectContentType(data)
		// Some X11 selection owners return their text for any requested
		// target, including image/png. Only actual image bytes win over text.
		if !strings.HasPrefix(mime, "image/") {
			// An empty terminal paste is evidence of an image-only gesture,
			// not permission to insert unrelated system-clipboard text.
			if request.operation == clipboardAsyncPasteInputImage {
				break
			}
			readClipboardText(backend, &result)
			break
		}
		result.image = true
		result.imageBytes = len(data)
		result.imageMIME = mime
		switch result.imageMIME {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
			result.imageData = data
		default:
			result.operationErr = errors.New("clipboard image format is not supported")
		}
	}
	return result
}

func readClipboardText(backend clipboardAsyncBackend, result *clipboardAsyncResultMsg) {
	data := backend.read(clipboard.FmtText)
	if data == nil {
		result.operationErr = errClipboardRead
		if backend.missingTool != nil {
			result.missingTool = backend.missingTool()
		}
		return
	}
	result.content, result.readable = string(data), true
}

func (m *App) applyClipboardAsyncResult(result clipboardAsyncResultMsg) tea.Cmd {
	state := m.asyncIO.Load()
	if state == nil || result.request.generation == 0 {
		return nil
	}
	// Tea runs commands concurrently. A later wake may arrive first, but the
	// worker has already staged every preceding result in gesture order.
	state.mu.Lock()
	var ready []clipboardAsyncResultMsg
	for len(state.clipboardReady) != 0 && state.clipboardReady[0].request.generation <= result.request.generation {
		item := state.clipboardReady[0]
		state.clipboardReady[0] = clipboardAsyncResultMsg{}
		state.clipboardReady = state.clipboardReady[1:]
		if !item.sshQuery || item.request.generation > state.sshPasteThrough {
			ready = append(ready, item)
		}
		state.lastClipboard = item.request.generation
	}
	state.mu.Unlock()
	var cmds []tea.Cmd
	for _, item := range ready {
		if cmd := m.deliverClipboardResult(item); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

func (m *App) deliverClipboardResult(result clipboardAsyncResultMsg) tea.Cmd {
	request := result.request
	if request.operation != clipboardAsyncWriteText && request.workspaceGeneration != m.workspaces.switchGen.Load() {
		return nil
	}
	if result.readable && result.content == "" && request.operation != clipboardAsyncReadText {
		return nil
	}
	if result.operationErr == errClipboardRead {
		result.operationErr = errors.New(ui.ClipboardReadUnavailable(result.missingTool))
	}
	switch request.operation {
	case clipboardAsyncWriteFiles, clipboardAsyncPasteFiles:
		return m.deliverTreeClipboard(result)
	case clipboardAsyncReadText:
		if request.readResult != nil {
			request.readResult(result.content, result.operationErr)
		}
	case clipboardAsyncWriteText:
		if result.operationErr != nil {
			// A browser says itself whether the copy reached its device.
			if m.Feedback != nil && m.viewer.hosted == nil {
				// OSC 52 has no acknowledgement. Confirm only the local copy.
				text := "Copied in Crude. Use Paste or Ctrl+V."
				if result.inTmux {
					text = "Copied to tmux. Use Paste or Ctrl+V."
				}
				m.Feedback.NotifyInfo(text)
				m.presentImmediateFrame()
			}
			if result.sent {
				return nil
			}
			return func() tea.Msg {
				return clipboardTerminalWrite{generation: request.generation, text: request.text}
			}
		}
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("Copied to clipboard")
			m.presentImmediateFrame()
		}
	case clipboardAsyncPasteEditor:
		if !m.ownsClipboardTargetEditor(request.editor) {
			return nil
		}
		if result.operationErr != nil {
			m.reportPasteFailure(result)
			return nil
		}
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("Pasted " + strconv.Itoa(len(result.content)) + " chars")
		}
		return request.editor.HandleEvent(tea.PasteMsg{Content: result.content})
	case clipboardAsyncPasteNative:
		if request.nativePaste == nil || !request.nativePaste.PasteActive() {
			return nil
		}
		if request.overlay != nil && m.windowManager.Window(request.overlay.ID) != request.overlay {
			return nil
		}
		if request.overlay != nil && request.overlay.ID == string(ui.OverlayTextOverlay) {
			if screen := m.sessionTextOverlay(); screen == nil || screen.OpenEpoch() != request.overlayEpoch {
				return nil
			}
		}
		if result.operationErr != nil {
			m.reportPasteFailure(result)
			return nil
		}
		if request.nativeDeliver != nil {
			return request.nativeDeliver(result.content)
		}
		request.nativePaste.PasteText(result.content)
	case clipboardAsyncPasteInputText, clipboardAsyncPasteInputImageFirst, clipboardAsyncPasteInputImage:
		if request.report != nil {
			m.applyBugScreenshot(request.report, result)
			return nil
		}
		// The session composer is a shared projection of ActiveSession and a
		// write-in belongs to its retained question. If that owner changed
		// while the OS clipboard call was in flight, there is no safe draft to
		// mutate, so discard the stale result.
		target := request.composer
		if !m.composerLive(target) || target.model.DraftEpoch() != request.inputEpoch || request.workspaceGeneration != m.workspaces.switchGen.Load() {
			return nil
		}
		if result.operationErr != nil {
			m.reportPasteFailure(result)
			return nil
		}
		if request.operation == clipboardAsyncPasteInputImage && !result.image {
			return nil
		}
		if store := target.store(); store != nil {
			target.model.SetReferenceStore(store)
		} else {
			target.model.SetReferenceStore(nil)
		}
		if result.image {
			return m.persistClipboardAsyncImageCmd(target, result)
		}
		thinking, blocking := m.composerFlags(target)
		updated, command, event := target.model.Update(tea.PasteMsg{Content: result.content}, thinking, blocking)
		*target.model = updated
		m.composerChanged(target)
		if event != nil {
			return tea.Batch(append([]tea.Cmd{command}, m.handleComposerEvent(target, event)...)...)
		}
		if m.Feedback != nil && command == nil {
			m.Feedback.NotifyInfo("Pasted " + strconv.Itoa(len(result.content)) + " chars into input")
		}
		return command
	}
	return nil
}

// beginInputClipboardPaste reads the system clipboard for one composer.
func (m *App) beginInputClipboardPaste(target composerTarget, operation clipboardAsyncOperation) tea.Cmd {
	if target.model == nil || target.session == nil {
		return nil
	}
	request := m.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{
		operation: operation,
		composer:  target,
	})
	return m.clipboardAsyncCommand(request)
}

func (m *App) beginEditorClipboardPaste(target *editor.Editor) tea.Cmd {
	if target == nil {
		return nil
	}
	request := m.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{
		operation: clipboardAsyncPasteEditor,
		editor:    target,
	})
	return m.clipboardAsyncCommand(request)
}

func (m *App) pasteInHost(action *ui.Action, hosts ...*ui.Host) tea.Cmd {
	target, _ := action.Payload.(ui.ClipboardPasteTarget)
	deliver := nativePasteDelivery(target, func(result ui.EventResult) tea.Cmd {
		return tea.Batch(result.Cmd, m.handleHostAction(result.Action))
	}, hosts...)
	return m.beginNativeClipboardPaste(target, nil, deliver)
}

// beginNativeClipboardPaste starts the Ctrl+V system-clipboard read for a
// text control. deliver, when set, re-enters the text through the control's
// owner (see nativePasteDelivery); otherwise the text goes to target itself.
func (m *App) beginNativeClipboardPaste(target ui.ClipboardPasteTarget, overlay *wm.FloatingWindow, deliver func(string) tea.Cmd) tea.Cmd {
	if target == nil || !target.PasteActive() {
		return nil
	}
	request := m.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{
		operation:     clipboardAsyncPasteNative,
		nativePaste:   target,
		nativeDeliver: deliver,
		overlay:       overlay,
	})
	return m.clipboardAsyncCommand(request)
}

// nativePasteDelivery binds a Ctrl+V result to the mounted component that
// requested it: the focused component of one of hosts whose text editor is
// target (a search field, filter, form, composite write-in). The result is
// delivered to that exact component as a tea.PasteMsg through its own Handle,
// so debounced searches, change callbacks and form state all observe it. A
// replaced or unmounted owner drops the late result. When no composite owner
// is found the target receives the text directly.
func nativePasteDelivery(target ui.ClipboardPasteTarget, after func(ui.EventResult) tea.Cmd, hosts ...*ui.Host) func(string) tea.Cmd {
	for _, host := range hosts {
		if host == nil {
			continue
		}
		id := host.Focused()
		owner := host.Component(id)
		if owner == nil || !pasteTargetOf(owner, target) {
			continue
		}
		return func(content string) tea.Cmd {
			if host.Component(id) != owner || !pasteTargetOf(owner, target) {
				return nil
			}
			result := host.Deliver(id, tea.PasteMsg{Content: content})
			if after != nil {
				return after(result)
			}
			return result.Cmd
		}
	}
	return nil
}

// pasteTargetOf reports whether component is, or currently edits through,
// the paste target.
func pasteTargetOf(component ui.Component, target ui.ClipboardPasteTarget) bool {
	if any(component) == any(target) {
		return true
	}
	if form, ok := component.(*ui.Form); ok {
		return form.OwnsPaste(target)
	}
	editor := ui.TextClipboardTargetIn(component)
	return editor != nil && any(editor) == any(target)
}

func (m *App) persistClipboardAsyncImageCmd(
	target composerTarget,
	result clipboardAsyncResultMsg,
) tea.Cmd {
	store := target.store()
	if store == nil || target.model == nil {
		return nil
	}
	inputEpoch, generation := target.model.DraftEpoch(), m.workspaces.switchGen.Load()
	return func() tea.Msg {
		ref, err := store.CreateReference(sessiondb.CreateRequest{
			Kind:  sessiondb.KindPastedImage,
			Title: "Clipboard image",
			Mime:  result.imageMIME,
			Data:  result.imageData,
		})
		return clipboardAsyncImageStoredMsg{
			target:     target,
			store:      store,
			ref:        ref,
			imageBytes: result.imageBytes,
			err:        err,
			inputEpoch: inputEpoch,
			generation: generation,
		}
	}
}

func (m *App) applyClipboardAsyncImageStored(result clipboardAsyncImageStoredMsg) {
	target := result.target
	if result.store == nil || !m.composerLive(target) || target.store() != result.store {
		return
	}
	if result.inputEpoch != target.model.DraftEpoch() || result.generation != m.workspaces.switchGen.Load() {
		return
	}
	if result.err != nil {
		m.setClipboardAsyncError("image paste failed: " + result.err.Error())
		return
	}
	target.model.SetReferenceStore(result.store)
	target.model.InsertReference(result.ref)
	m.composerChanged(target)
	if m.Feedback != nil {
		kilobytes := (result.imageBytes + 1023) / 1024
		m.Feedback.NotifyInfo("Attached clipboard image (" + strconv.Itoa(kilobytes) + " KB)")
	}
}

func (m *App) ownsClipboardTargetEditor(target *editor.Editor) bool {
	if target == nil || m.EditorState == nil {
		return false
	}
	if m.EditorState.Editor == target {
		return true
	}
	for _, view := range m.EditorState.Views {
		if view.Editor == target {
			return true
		}
	}
	for _, tab := range m.EditorState.Tabs {
		if tab != nil && tab.Editor == target {
			return true
		}
	}
	return false
}

// A terminal that permits copies but not reads is normal over SSH and in a
// browser. Show the alternate gesture at the point of use, not as a
// persistent incident.
func (m *App) reportPasteFailure(result clipboardAsyncResultMsg) {
	text := ""
	switch {
	case result.sshQuery:
		text = "Use Paste in your terminal."
	case m.viewer.hosted != nil:
		text = "Use Paste on your device."
	}
	if text != "" && m.Feedback != nil {
		m.Feedback.NotifyInfo(text)
		m.presentImmediateFrame()
		return
	}
	m.setClipboardAsyncError(result.operationErr.Error())
}

func (m *App) setClipboardAsyncError(message string) {
	if m.Feedback != nil {
		m.Feedback.NotifyError(message)
	}
}

func (m *App) beginDirectoryAsyncLoad(target *filepickerscreen.Screen, path string) tea.Cmd {
	return m.beginDirectoryAsyncLoadFor(target, path, filepickerscreen.IntentToken{})
}

func (m *App) beginDirectoryAsyncLoadFor(
	target *filepickerscreen.Screen,
	path string,
	intent filepickerscreen.IntentToken,
) tea.Cmd {
	return m.beginDirectoryAsyncLoadInternal(target, path, intent, false)
}

func (m *App) beginDirectoryAsyncExpandFor(
	target *filepickerscreen.Screen,
	path string,
	intent filepickerscreen.IntentToken,
) tea.Cmd {
	return m.beginDirectoryAsyncLoadInternal(target, path, intent, true)
}

func (m *App) beginDirectoryAsyncLoadInternal(
	target *filepickerscreen.Screen,
	path string,
	intent filepickerscreen.IntentToken,
	expand bool,
) tea.Cmd {
	if target == nil {
		return nil
	}
	if expand {
		if intent.Epoch == 0 || !target.BeginAsyncDirectoryExpandFor(path, intent) {
			return nil
		}
	} else {
		if intent.Epoch == 0 {
			intent = target.BeginAsyncDirectoryLoad(path)
			if intent.Epoch == 0 {
				return nil
			}
		} else if !target.BeginAsyncDirectoryLoadFor(path, intent) {
			return nil
		}
	}
	state := asyncIOStateFor(m)
	state.mu.Lock()
	state.nextDirectory++
	generation := state.nextDirectory
	if cancel := state.directoryCancel[target]; cancel != nil {
		close(cancel)
	}
	cancel := make(chan struct{})
	state.latestDirectory[target] = generation
	state.directoryCancel[target] = cancel
	browse := state.directoryBrowser
	state.mu.Unlock()
	files, remote := m.pickerFiles(target)

	return func() tea.Msg {
		state.mu.Lock()
		latest := state.latestDirectory[target]
		state.mu.Unlock()
		if generation != latest {
			return directoryAsyncResultMsg{
				target: target, generation: generation, intent: intent, expand: expand,
			}
		}
		type browseResult struct {
			drives  []string
			places  []folderkind.Place
			listing pathbrowse.DirectoryListing
			err     error
		}
		done := make(chan browseResult, 1)
		go func() {
			var drives []string
			var places []folderkind.Place
			var listing pathbrowse.DirectoryListing
			var err error
			if remote {
				ctx, stop := context.WithTimeout(context.Background(), directoryAsyncTimeout)
				defer stop()
				go func() {
					select {
					case <-cancel:
						stop()
					case <-ctx.Done():
					}
				}()
				entries, readErr := files.BrowseExternalDirectory(ctx, path)
				listing, err = clientDirectoryListing(files.CanonicalClientPath(path), entries.Entries), readErr
				drives, places = entries.Drives, entries.Places
			} else {
				listing, err = browse(path)
				drives, places = pathbrowse.Drives(), folderkind.Places()
			}
			done <- browseResult{listing: listing, drives: drives, places: places, err: err}
		}()
		timer := time.NewTimer(directoryAsyncTimeout)
		defer timer.Stop()
		select {
		case result := <-done:
			return directoryAsyncResultMsg{
				target: target, generation: generation, intent: intent,
				expand: expand, listing: result.listing, drives: result.drives, places: result.places, err: result.err,
			}
		case <-cancel:
			return directoryAsyncResultMsg{target: target, generation: generation, intent: intent, expand: expand}
		case <-timer.C:
			return directoryAsyncResultMsg{
				target:     target,
				generation: generation,
				intent:     intent,
				expand:     expand,
				err:        errors.New("directory read timed out"),
			}
		}
	}
}

func (m *App) applyDirectoryAsyncResult(result directoryAsyncResultMsg) {
	if result.target == nil {
		return
	}
	state := asyncIOStateFor(m)
	state.mu.Lock()
	latest := state.latestDirectory[result.target]
	if result.generation != 0 && result.generation == latest {
		delete(state.latestDirectory, result.target)
		delete(state.directoryCancel, result.target)
	}
	state.mu.Unlock()
	if result.generation == 0 || result.generation != latest {
		return
	}
	if result.target != m.FilePicker || !result.target.IsOpen() {
		result.target.CancelAsyncDirectoryLoadFor(result.intent)
		return
	}
	if result.err != nil {
		result.target.FailAsyncDirectoryLoadFor(result.intent, result.err)
		m.markFilePickerDirty()
		if m.Feedback != nil {
			m.Feedback.NotifyFailure("Could not read the folder", result.err)
		}
		return
	}
	if result.target.CompleteAsyncDirectoryLoadFor(
		result.intent,
		result.listing.Path,
		pickerEntries(result.listing.Entries),
	) && !result.expand {
		result.target.SetLocations(result.drives, result.places)
	}
	m.markFilePickerDirty()
}

func (m *App) markFilePickerDirty() {
	if m == nil || m.windowManager == nil {
		return
	}
	if fw := m.windowManager.Window(string(ui.OverlayFilePicker)); fw != nil {
		fw.MarkContentDirty()
		if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok && frame != nil && frame.Host() != nil {
			// Directory/search result counts can change whether the scrollbar
			// occupies a column. Content invalidation alone does not rebuild the
			// Host hit/layout tree.
			frame.Host().MarkLayout()
		}
	}
}

func (m *App) invalidateDirectoryAsyncLoad(target *filepickerscreen.Screen) {
	if target == nil {
		return
	}
	state := asyncIOStateFor(m)
	state.mu.Lock()
	state.nextDirectory++
	delete(state.latestDirectory, target)
	if cancel := state.directoryCancel[target]; cancel != nil {
		close(cancel)
		delete(state.directoryCancel, target)
	}
	state.mu.Unlock()
	target.CancelAsyncDirectoryLoad()
}

func (m *App) runDetachedAsyncCmd(cmd tea.Cmd) {
	if m == nil || cmd == nil || m.asyncIOStopped.Load() {
		return
	}
	state := asyncIOStateFor(m)
	state.mu.Lock()
	if m.asyncIOStopped.Load() {
		state.mu.Unlock()
		return
	}
	// Admit before starting the goroutine so shutdown also owns commands that
	// have not been scheduled yet. Only the command body is joined: event-bus
	// delivery may wait for Update, which has already exited during shutdown.
	state.detachedCommands.Add(1)
	state.mu.Unlock()
	go func() {
		msg := func() tea.Msg {
			defer state.detachedCommands.Done()
			return cmd()
		}()
		if msg == nil {
			return
		}
		if m.asyncIOStopped.Load() {
			return
		}
		state.mu.Lock()
		sink := state.detachedMessageSink
		state.mu.Unlock()
		if sink != nil {
			sink(msg)
			return
		}
		if m.eventBus != nil {
			m.eventBus.Send(msg)
		}
	}()
}

// StopAsyncIO releases app-owned background workers and editor/tree watchers
// after the Bubble Tea program exits. It is idempotent. Pending clipboard jobs are drained in FIFO order so commands
// already waiting for their result can finish without a goroutine leak.
func (m *App) StopAsyncIO() {
	if m == nil {
		return
	}
	m.asyncIOStopOnce.Do(m.stopAsyncIO)
}

func (m *App) stopAsyncIO() {
	m.stopVoice()
	m.cancelDesktopDrop()
	m.stopOutgoing()
	m.editor.cancelConfiguration()
	m.editor.cancelSelectionFormatting()
	m.editor.abbreviation.cancelRequest()
	m.closeProjectTools()
	m.closeEditorGhost()
	m.closeSignatureHelp()
	m.closeCompletionPopup()
	m.closeEditorSnippet()
	m.closeCodeActions()
	m.resetInlayHints()
	m.resetSemanticTokens()
	m.lsp.resetOccurrences()
	m.lsp.retireSymbolHover()
	m.StopRemotes()
	m.fenceLiveDocumentTopics()
	m.stopEditorSyntax()
	m.stopRemoteWorkspaceSwitch()
	if m.find.replaceReview != nil && m.find.replaceReview.cancel != nil {
		m.find.replaceReview.cancel()
		if m.find.replaceReview.start != nil {
			m.find.replaceReview.start()
		}
		if m.find.replaceReview.done != nil {
			<-m.find.replaceReview.done
		}
	}
	if m.workspaces.listCancel != nil {
		m.workspaces.listCancel()
		m.workspaces.listCancel = nil
	}
	if port, ok := m.ws.(shellport.CapabilityHost); ok {
		port.StopCapabilityHost()
	}
	if port, ok := m.ws.(shellport.ShellControl); ok {
		port.StopShellControl()
	}
	// Exclusive post-program barrier: never turn an unresolved flush into a
	// successful detach merely by closing its projection.
	retainedEditors := m.retainEditorRecovery(m.FlushLiveEditors())
	m.flushComposerDraft()
	m.flushViewMemory()
	m.resetMemoryBrowser()
	if m.overlayHost != nil {
		m.overlayHost.Close(ui.OverlayCapabilityPicker)
		m.overlayHost.Close(ui.OverlayWorkspaceDelete)
	}
	m.cancelCapabilityOperations()
	m.stopHistoryOperation()
	m.comparison.cancelLocalDiffs()
	m.git.cancelRemote()
	m.git.cancelPreparation()
	m.git.cancelExplorerReview()
	m.git.lineHistory.cancelRead()
	m.git.hideRepositoryCatalog()
	m.git.cancelLog()
	m.comparison.cancelGeometry()
	m.comparison.stopWork()
	m.stopComparisonSearch()
	m.cancelTreeReveal()
	m.asyncIOStopped.Store(true)
	m.workspaces.switchGen.Add(1)
	m.composer.cancelAttachmentOpen()
	if len(retainedEditors) == 0 {
		m.closeWorkspaceEditors()
	} else if m.EditorState != nil {
		seen := make(map[*editor.Editor]bool)
		closeEditor := func(ed *editor.Editor) {
			if ed == nil || seen[ed] || retainedEditors[ed] {
				return
			}
			seen[ed] = true
			ed.SetOnContentChanged(nil)
			ed.SetOnTyping(nil)
			ed.SetOnGhostOutcome(nil)
			ed.Close()
		}
		for _, view := range m.EditorState.Views {
			closeEditor(view.Editor)
		}
		for _, tab := range m.EditorState.Tabs {
			if tab != nil {
				closeEditor(tab.Editor)
			}
		}
		closeEditor(m.EditorState.Editor)
	}
	state := m.asyncIO.Swap(nil)
	if state == nil {
		return
	}
	state.mu.Lock()
	state.clipboardClosed = true
	if q := state.terminalQuery; q != nil {
		q.cancel()
	}
	for _, cancel := range state.clientIOJobs {
		cancel()
	}
	caches := state.desktopCaches
	state.desktopCaches = nil
	workerRunning := state.clipboardWorkerRun
	for target, cancel := range state.directoryCancel {
		close(cancel)
		delete(state.directoryCancel, target)
	}
	for target, cancel := range state.pathSearchCancel {
		cancel()
		delete(state.pathSearchCancel, target)
	}
	for target := range state.pathSearchRunning {
		delete(state.pathSearchRunning, target)
		delete(state.pathSearchCatalog, target)
		delete(state.pathSearchRoot, target)
		delete(state.pathSearchDirsOnly, target)
		delete(state.pathSearchHidden, target)
		delete(state.pathSearchQuery, target)
		delete(state.pathSearchIntent, target)
	}
	if state.treePathSearch != nil {
		for target, cancel := range state.treePathSearch.cancel {
			cancel()
			delete(state.treePathSearch.cancel, target)
		}
		state.treePathSearch.clear()
	}
	if state.clipboardCond != nil {
		state.clipboardCond.Broadcast()
	}
	state.mu.Unlock()
	m.stopPictures() // cancel the workspace cache writer before joining it
	state.detachedCommands.Wait()
	state.clientIOWG.Wait()
	if result := m.sessions.localOpening; result != nil {
		shellport.LocalSessionOwner(m.ws).DiscardAgentSession(*result)
		m.sessions.localOpening = nil
	}
	m.editor.abbreviation.engine.Close()
	m.images.stopResidency()
	m.panes.closeRenderingViews()
	for _, cache := range caches {
		_ = os.RemoveAll(cache)
	}
	if workerRunning {
		<-state.clipboardWorkerDone
	}
}
