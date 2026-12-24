package notebookview

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/text/nbformat"
	"crude/tui/editor"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/panelchrome"
	"crude/tui/screens/shelleditor"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace/kernelruntime"
)

// mode is Jupyter's command or edit mode.
type mode uint8

const (
	commandMode mode = iota
	editMode
)

// Toolbar actions. The buttons emit them and the screen handles them.
const (
	runAction       = "notebookview.run"
	runAllAction    = "notebookview.run-all"
	interruptAction = "notebookview.interrupt"
	restartAction   = "notebookview.restart"
	clearAction     = "notebookview.clear-outputs"
	kernelAction    = "notebookview.kernel"

	chooseKernelAction = "notebookview.choose-kernel"
	completionAction   = "notebookview.complete"
	inputSubmitAction  = "notebookview.input-submit"
)

// Screen is the notebook view of one .ipynb editor tab. All methods run on
// the UI goroutine. Kernel calls, pictures and 3D figures are prepared on
// workers that post their results through the post function given to New;
// the owner passes every message back with Apply.
type Screen struct {
	ui.Base
	th     *theme.Theme
	tokens *ui.TokenSet
	// tokenTheme is the theme of tokens when they were set.
	tokenTheme *theme.Theme
	post       func(tea.Msg)
	now        func() time.Time

	// Document.
	path     string
	revision uint64
	hasDoc   bool
	nb       *nbformat.Notebook
	parseErr error
	// lastText is the text the editor holds: the last text set or emitted.
	lastText string
	ask      func()
	onChange func(string)
	keyIndex map[string]int // cell key → index; nil when stale

	// Cells.
	selected  string // cell key
	mode      mode
	collapsed map[string]bool // cells whose outputs are hidden
	stale     map[string]bool // cells whose outputs belong to older source
	hovered   string          // the cell whose Run is under the pointer
	clipboard []cellCopy
	deleted   []deletedCell // cells that z restores, newest last
	pending   string        // first key of a two-key command (d d, i i, 0 0)
	// confirmRestart asks the person before a restart (SetRestartHandler);
	// runAfterRestart runs every cell when the restart is done.
	confirmRestart  func(runAll bool, restart func())
	runAfterRestart bool
	lineNumbers     bool            // code cells show line numbers
	inputHidden     map[string]bool // cells whose source shows as one line
	popup           *ui.WindowFrame
	find            notebookFind
	message         string // the status line under the toolbar
	detail          string // technical text after message
	warning         bool   // message is a warning

	// Editing.
	editor      *cellEditor
	editKey     string // cell whose source the editor shows
	reveal      bool   // bring the editor caret into view at the next layout
	completions *ui.List
	completion  *completionState
	completeSeq uint64

	// Kernel.
	kernels   shellport.NotebookKernels
	kernel    kernelLink
	k         *kernelSession // the attachment generation; never nil
	specs     []kernelruntime.Spec
	specsErr  error
	choice    kernelruntime.Spec // explicit choice for this tab, never read from notebook metadata
	configure func(KernelAction)
	queue     []*pendingRun // runs not yet accepted by the kernel service
	inflight  *pendingRun   // the ExecuteCell call in progress
	runs      map[string]*runRecord
	early     map[string][]kernelruntime.Event // events of a run before ExecuteCell returned
	// owner is this screen's client token for kernelruntime.RunInfo.Writer.
	owner string
	// rebuilt holds the finished runs whose outputs this screen read again
	// after it became their writer.
	rebuilt     map[string]bool
	localSeq    uint64
	controlSeq  uint64
	input       *inputPrompt
	field       *ui.TextField
	send        *ui.Button
	revealInput bool
	chooser     *ui.List
	// chooserOpen reports that the kernel list is shown.
	chooserOpen bool

	// Kernel output coalescing.
	docDirty     bool
	touched      map[string]bool // cells with unsaved kernel output
	flushPending bool
	flushSeq     uint64

	// Rendering.
	meta                  map[*nbformat.Cell]*cellMeta
	outVer                map[*nbformat.Output]uint64
	themeGen              uint64
	picGen                uint64
	markdown              *markdownlive.ReadPictures
	markdownSource        markdownlive.Pictures
	markdownGen           uint64
	markdownHeadings      string
	sized, loading        bool
	projectPaths          *rendering.ProjectPaths
	pictures              markdownview.Pictures
	picCache              mediaEntries
	picBytes              int64
	rasters               map[mediaKey]visibleRaster
	plotly                mediaEntries
	htmlDocs              mediaEntries
	mediaJobs             map[*mediaState]bool
	lifetime              context.Context
	cancel                context.CancelFunc
	scenes                map[sceneKey]*sceneSlotView
	sceneSeq              uint64
	placed                []*ui.Picture // pictures in view that the terminal draws
	native                map[*ui.Picture]bool
	layoutSeq             uint64
	clickAt               *clickPoint // a click to place the editor caret at
	revealSel             bool        // scroll the selected cell into view
	graphics              ui.ImageGraphics
	mediaGen              uint64 // counts finished pictures and 3D figures
	languageKey, language string
	sources               map[string]*cellEditor
	settings              setting.Editor
	clipboardEditor       func(*editor.Editor)

	// Geometry, parent-local.
	toolbarRow  ui.Rect
	strip       panelchrome.ViewerStrip
	messageRow  ui.Rect
	body        ui.Rect
	contentX    int
	contentW    int
	gutter      int
	phone       bool // counts sit above code cells, not in a gutter
	ctx         ui.LayoutContext
	scroll      *ui.ScrollModel
	scrollbar   *ui.ScrollbarControl
	scrollShown bool
	anchor      int // index of the cell at the top of the body
	anchorRow   int // rows of the anchor cell above the body
	boxes       []cellBox
	visible     []visibleCell
	dirty       bool // geometry must be computed again
	children    []ui.Component
	buttons     [buttonCount]*toolButton

	// Pointer.
	lastClickAt   time.Time
	lastClickCell string

	closed bool
	status string
}

// kernelSession is one attachment generation. Close, a new kernel service, a
// shutdown or a kernel change retire it; results of a retired session are
// stale.
type kernelSession struct {
	epoch  uint64
	ctx    context.Context
	cancel context.CancelFunc
	// discovered reports that ListKernels and KernelSpecs answered.
	discovered  bool
	discovering bool
	refreshing  bool
	abs         string // the notebook's absolute path
	synced      bool   // the poller knows the newest event sequence
	after       uint64
	polling     bool
	backoff     time.Duration
	starting    bool
}

var (
	_ ui.Component               = (*Screen)(nil)
	_ ui.ActionHandler           = (*Screen)(nil)
	_ ui.PointerCaptureCanceller = (*Screen)(nil)
	_ ui.ImagePlacer             = (*Screen)(nil)
)

// New returns an empty notebook view. post delivers worker results from other
// goroutines; the owner passes each message back with Apply.
func New(th *theme.Theme, id ui.ComponentID, post func(tea.Msg)) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	if post == nil {
		post = func(tea.Msg) {}
	}
	s := &Screen{
		Base: ui.NewBase(id), th: th, tokens: ui.NewTokenSet(th), post: post, now: time.Now,
		collapsed: map[string]bool{}, stale: map[string]bool{}, runs: map[string]*runRecord{},
		inputHidden: map[string]bool{}, htmlDocs: mediaEntries{},
		early: map[string][]kernelruntime.Event{}, touched: map[string]bool{},
		owner: newOwnerToken(), rebuilt: map[string]bool{},
		meta: map[*nbformat.Cell]*cellMeta{}, outVer: map[*nbformat.Output]uint64{},
		picCache: mediaEntries{}, rasters: map[mediaKey]visibleRaster{}, mediaJobs: map[*mediaState]bool{},
		plotly: mediaEntries{}, scenes: map[sceneKey]*sceneSlotView{},
		scroll: ui.NewScrollModel(), dirty: true, native: map[*ui.Picture]bool{},
		sources: map[string]*cellEditor{},
	}
	s.lifetime, s.cancel = context.WithCancel(context.Background())
	s.k = s.newSession(0)
	s.scrollbar = ui.NewScrollbarControl(ui.NewID(id, "scrollbar"), s.scroll, s.tokens)
	s.scrollbar.OnScroll(func(_, offset int) { s.scrollToOffset(offset) })

	s.popup = ui.NewWindowFrame(ui.NewID(id, "choices"), ui.FrameWindow, s.tokens)
	s.completions = ui.NewList(ui.NewID(id, "completions"), s.tokens)
	s.completions.SetActivateAction(completionAction)
	s.completions.SetActivateOnClick(true)
	s.completions.SetDefaultRowBackground(ui.ColorPopupBg)
	s.chooser = ui.NewList(ui.NewID(id, "kernels"), s.tokens)
	s.chooser.SetActivateAction(chooseKernelAction)
	s.chooser.SetActivateOnClick(true)
	s.chooser.SetDefaultRowBackground(ui.ColorPopupBg)
	for _, list := range []*ui.List{s.completions, s.chooser} {
		list.SetFollowPointer(true)
		list.SetWrap(true)
	}
	s.send = ui.NewButton(ui.NewID(id, "send"), "Send", inputSubmitAction)
	s.field = ui.NewTextField(ui.NewID(id, "input"), s.tokens)
	s.field.SetSubmitAction(inputSubmitAction)
	s.newButtons()
	s.SetTokens(s.tokens)
	s.refreshStatus()
	return s
}

func (s *Screen) newSession(epoch uint64) *kernelSession {
	ctx, cancel := context.WithCancel(context.Background())
	return &kernelSession{epoch: epoch, ctx: ctx, cancel: cancel}
}

// SetChangeHandler sets the function that receives the notebook text after
// every user edit and after kernel output changes the document. It runs on
// the UI goroutine. The owner writes the text into the editor and then calls
// SetDocument with the new revision.
func (s *Screen) SetChangeHandler(fn func(text string)) { s.onChange = fn }

// SetAskHandler connects the Commands menu to the shell Ask Crude action.
func (s *Screen) SetAskHandler(fn func()) { s.ask = fn }

// SetProjectPaths binds visible Markdown file labels to the workspace.
func (s *Screen) SetProjectPaths(paths *rendering.ProjectPaths) {
	if s.projectPaths != paths {
		s.projectPaths = paths
		s.invalidateRenders()
	}
}

// SetMarkdownPictures gives this notebook its own generation of formula,
// heading and diagram requests. Only the image attachment resolver in
// markdownRows can supply images from Markdown cells.
func (s *Screen) SetMarkdownPictures(source markdownlive.Pictures, headings string, sized bool) {
	if s.closed || s.markdownSource == source && s.markdownHeadings == headings && s.sized == sized {
		return
	}
	s.markdown.Close()
	s.markdownGen++
	s.markdownSource, s.markdownHeadings, s.sized = source, headings, sized
	post, id, gen := s.post, s.ID(), s.markdownGen
	s.markdown = markdownlive.NewReadPictures(source, headings, sized, func() { post(markdownReadyMsg{id, gen}) })
	s.invalidateRenders()
}

type markdownReadyMsg struct {
	id  ui.ComponentID
	gen uint64
}

// SetPictures sets how image outputs are drawn. The owner replaces it when
// the terminal graphics or the theme change; a new value draws the pictures
// again.
func (s *Screen) SetPictures(p markdownview.Pictures) {
	if s.pictures == p {
		return
	}
	s.pictures = p
	clear(s.picCache)
	s.picBytes = 0
	clear(s.rasters)
	s.picGen++
	s.invalidateRenders()
}

// SetImageGraphics sets the terminal's image protocol and measured cell size
// in pixels. It reports whether they changed, so the owner can invalidate its
// Host.
func (s *Screen) SetImageGraphics(protocol tea.ImageProtocol, cellW, cellH int) bool {
	g := ui.ImageGraphics{Protocol: protocol, CellWidth: max(0, cellW), CellHeight: max(0, cellH)}
	changed := g != s.graphics
	s.graphics = g
	if changed {
		s.dirty = true
	}
	for _, slot := range s.scenes {
		if slot.SetImageGraphics(protocol, cellW, cellH) {
			changed = true
		}
	}
	return changed
}

// SetTokens applies theme tokens to the screen and every child. The same
// tokens of the same theme again, as a shell sets them on every layout, keep
// the rendered cells.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	same := tokens == s.tokens && tokens.Theme() == s.tokenTheme && s.tokenTheme != nil
	s.tokens = tokens
	s.tokenTheme = tokens.Theme()
	if th := tokens.Theme(); th != nil {
		s.th = th
	}
	for _, b := range s.buttons {
		b.SetTokens(tokens)
	}
	s.scrollbar.SetTokens(tokens)
	for _, src := range s.sources {
		if !same {
			src.doc.SetTheme(s.th)
		}
		src.SetTokens(tokens)
	}
	s.completions.SetTokens(tokens)
	s.chooser.SetTokens(tokens)
	s.popup.SetTokens(tokens)
	s.send.SetTokens(tokens)
	s.field.SetTokens(tokens)
	s.field.SetBackgroundColor(tokens.Color(ui.ColorSubPaneBg))
	for _, slot := range s.scenes {
		slot.SetTokens(tokens)
	}
	if same {
		return
	}
	s.themeGen++
	s.invalidateRenders()
}

// SetTheme applies a new theme.
func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.th = th
	s.SetTokens(ui.NewTokenSet(th))
}

// Path returns the notebook path that SetDocument gave.
func (s *Screen) Path() string { return s.path }

// Status describes the kernel for the shell header, for example
// "Python 3 · Idle".
func (s *Screen) Status() string { return s.status }

// Mode reports whether the screen edits a cell ("edit") or moves between
// cells ("command").
func (s *Screen) Mode() string {
	if s.mode == editMode {
		return "edit"
	}
	return "command"
}

// SelectedCell returns the key of the selected cell, or "" when the notebook
// has no cells.
func (s *Screen) SelectedCell() string { return s.selected }

// Editor returns the focused document surface in edit mode, or nil.
func (s *Screen) Editor() *shelleditor.Screen {
	if s.mode != editMode || s.editor == nil {
		return nil
	}
	return s.editor.Screen
}

// NeedsLayout reports that the cell geometry changed outside an input event
// (kernel output, a picture or a worker result). The owner then lays out its
// Host again.
func (s *Screen) NeedsLayout() bool { return s.dirty }

// Context is cancelled at Close. A worker can use it for delivery even if
// the notebook changes kernels during the handoff.
func (s *Screen) Context() context.Context { return s.lifetime }

// Close stops the poller and every worker of the screen. Kernel output that
// is not yet in the document goes to the change handler first. The kernel
// keeps running. Messages that arrive later are dropped.
func (s *Screen) Close() {
	if s.closed {
		return
	}
	s.flushOutputs()
	s.closed = true
	s.cancel()
	clear(s.mediaJobs)
	s.markdown.Close()
	s.closeSources()
	s.retireSession()
	for key, slot := range s.scenes {
		slot.close()
		delete(s.scenes, key)
	}
}

// retireSession cancels the current attachment generation and starts a new
// one, so every result of the old one is stale.
func (s *Screen) retireSession() {
	s.k.cancel()
	s.k = s.newSession(s.k.epoch + 1)
}

// Tools returns the screen's tool strip.
func (s *Screen) Tools() *panelchrome.ViewerStrip { return &s.strip }
