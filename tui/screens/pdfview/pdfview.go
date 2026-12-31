// Package pdfview shows a PDF document in a pane. Pages stack in one
// column that scrolls smoothly, at any zoom. PDFium (see pdfdoc) draws the
// document in tiles on worker goroutines; the terminal keeps each tile as
// a Kitty or Sixel picture and only moves it while the view scrolls, so a
// scroll within prepared tiles needs no PDFium call. Without graphics,
// text reflows and scans use a half-block preview. Find highlights matches,
// text can be selected and copied, and links go to their place in the
// document or ask before a web address opens.
package pdfview

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/pdfdoc"
	"crude/tui/recolor"
	"crude/tui/rendering"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/usertext"
)

// CloseAction asks the shell to close this pane. The Screen never closes
// itself; the owner calls Close when it unmounts the pane.
const CloseAction = "pdfview.close"

const (
	findAction     = "pdfview.find"
	outlineAction  = "pdfview.outline"
	zoomOutAction  = "pdfview.zoom-out"
	zoomInAction   = "pdfview.zoom-in"
	panAction      = "pdfview.pan"
	inspectAction  = "pdfview.inspect-colors"
	fitAction      = "pdfview.fit"
	pageAction     = "pdfview.page"
	fitPageAction  = "pdfview.fit-page"
	reloadAction   = "pdfview.reload"
	copyAction     = "pdfview.copy"
	textAction     = "pdfview.text"
	nextPageAction = "pdfview.next-page"
	prevPageAction = "pdfview.previous-page"
	backAction     = "pdfview.back"
	submitAction   = "pdfview.submit"
	zoomStep       = 1.25
	frameInterval  = 16 * time.Millisecond
	maxShownTiles  = 96
	warmPlacements = 8
)

// Opener opens the file's bytes. release is called when the document no
// longer reads them.
type Opener func(ctx context.Context) (src pdfdoc.Source, release func(), err error)

// openResult is the end of an open.
type openResult struct {
	gen     uint64
	content string
	version string
	doc     *pdfdoc.Document
	release func()
	err     error
}

// Screen shows one PDF document. It owns the view; workers own drawing and
// reading the file.
type Screen struct {
	ui.Base
	tokens *ui.TokenSet
	post   func(tea.Msg)
	now    func() time.Time

	notePath                      string
	noteStore                     NoteStorage
	noteRun                       func(tea.Cmd)
	notes                         *notebook
	noteMarks                     map[int][]mark
	noteLayout                    uint64
	noteHits                      []noteHit
	noteBoxes                     map[*annotation]boxLayout
	selectedPages                 []*annotation
	editing, originalNote, moving *annotation
	placing                       noteKind
	asking                        asking
	asked                         []PageArea // parts asked about, newest last
	queued                        *ui.Action
	ink                           inkState
	guest                         guestPlace
	touched                       time.Time // the reader's last input
	noteField                     *entryField

	name           string
	opener         Opener
	doc            *pdfdoc.Document
	release        func()
	info           pdfdoc.Info
	openGen        uint64
	cancelOpen     context.CancelFunc
	cancelRefresh  context.CancelFunc
	library        *Library
	ownLibrary     bool
	loading        bool
	tileBytes      int
	version        string
	remembered     Place
	resumePage     int
	resumeFraction float64
	hasPosition    bool
	// place keeps the pages where they are through changes of size. home is
	// the scroll position of that place and homeCols the width it is for.
	place        ui.ReadingPlace
	homeX, homeY float64
	homeCols     int
	opening      bool
	openErr      error
	closed       bool

	// password is the entry of a file that needs one.
	askPassword bool
	password    string
	passwordErr bool

	renderer *renderer
	reading  reading

	graphics              tea.ImageProtocol
	sixelCopy             bool
	cellWidth, cellHeight int
	// original keeps the document's own colors on a dark theme.
	original bool
	// inspect shows the printed colors in just this pane without changing
	// the document-color preference for other views.
	inspect              bool
	hand                 bool
	panTool, inspectTool *viewerButton

	viewport ui.Rect // the pages, in local cells
	barX     int     // column of the scrollbar, or -1
	mode     fitMode
	scale    float64
	layout   docLayout
	grid     tileGrid
	// rowSpans and colSpans are the visible tiles, kept for spanKey.
	spanKey            spanKey
	rowSpans, colSpans []span
	layoutID           uint64
	inputs             layoutInputs

	scrollX, scrollY float64 // shown position, document pixels
	targetX, targetY float64 // where an animation goes
	animating        bool
	frameSeq         uint64

	tiles     map[tileKey]*tile
	presented pageFrame
	// uploaded are the pictures that the viewer has, and aheadScroll counts
	// the pages in rows of the screen (ahead.go).
	uploaded    map[*tea.TerminalImage]bool
	aheadScroll ui.ScrollModel
	fingers     fingers // plane.go
	tileUse     map[tileKey]uint64
	soft        map[int]*tile // by page (soft.go)
	softBytes   int
	softColors  palette
	useClock    uint64
	texts       map[int]*pageText
	pageMarks   map[int][]mark // highlights per page for the current layout and marks version
	marksAt     [2]uint64      // layout and marks version pageMarks is for

	findOpen     bool // the shell shows Find over this file
	query        pdfdoc.Query
	search       search
	matches      []match
	matchPages   map[int][2]int
	current      int
	currentMatch match
	searchFrom   int
	searchDone   bool
	searchRead   int
	searchErr    error
	searchCapped bool
	pendingShow  int // match to show once its page's text is read, or -1
	marksVersion uint64

	selecting bool
	anchor    textPos
	selFrom   textPos
	selTo     textPos
	hasSel    bool
	lastClick time.Time
	clicks    int
	clickAt   [2]int

	panning bool
	pressed *annotation // the drawing under a press that has not moved
	dragX   int
	dragY   int
	scroll  *ui.ScrollModel
	bar     *ui.ScrollbarControl
	// The pages have a second scrollbar below them while they are wider than
	// the view (wide).
	scrollAcross *ui.ScrollModel
	barAcross    *ui.ScrollbarControl
	wide         bool
	placed       controlPlaces // of the last Layout

	jumping       bool
	labelGen      uint64
	labelCancel   context.CancelFunc
	jump, secret  *entryField
	submit, back  *panelchrome.ViewerButton
	entryNote     string
	noteX         int
	searchHasText bool

	outlineOpen bool
	outlineSel  int
	outlineTop  int
	outlineRect ui.Rect
	outlineEdge *ui.SplitDivider // drags the panel's width
	layoutCtx   ui.LayoutContext

	notice    string
	status    string
	buttons   []*viewerButton
	children  []panelchrome.ViewerTool // the tool buttons
	strip     panelchrome.ViewerStrip
	body      ui.Rect        // the area beside the tool strip
	entryRows int            // rows above the pages for the open entry field
	mounted   []ui.Component // the strip's controls and the panel's edge
}

// textPos is a place in a page's text.
type textPos struct{ page, index int }

// layoutInputs is everything the page layout depends on.
type layoutInputs struct {
	cols, rows            int
	cellWidth, cellHeight int
	scale                 float64
	protocol              tea.ImageProtocol
	colors                palette
	doc                   *pdfdoc.Document
}

var (
	_ ui.Component               = (*Screen)(nil)
	_ ui.ActionHandler           = (*Screen)(nil)
	_ ui.PointerCaptureCanceller = (*Screen)(nil)
	_ ui.ImagePlacer             = (*Screen)(nil)
)

// New returns the pane of a PDF file called name and starts opening it.
// post delivers the workers' results from other goroutines; the owner
// passes each Msg back with Apply.
func New(th *theme.Theme, id ui.ComponentID, name string, open Opener, post func(tea.Msg)) *Screen {
	return newScreen(th, id, name, open, post, nil)
}

// NewScreen opens a view backed by the workspace library.
func (l *Library) NewScreen(th *theme.Theme, id ui.ComponentID, name string, open Opener, post func(tea.Msg)) *Screen {
	return newScreen(th, id, name, open, post, l)
}

func newScreen(th *theme.Theme, id ui.ComponentID, name string, open Opener, post func(tea.Msg), library *Library) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	if post == nil {
		post = func(msg tea.Msg) {
			if m, ok := msg.(Msg); ok {
				m.Discard()
			}
		}
	}
	s := &Screen{Base: ui.NewBase(id), tokens: ui.NewTokenSet(th), post: post, now: time.Now, name: name,
		opener: open, graphics: tea.ImageNone, current: -1, pendingShow: -1, barX: -1,
		tiles: make(map[tileKey]*tile), tileUse: make(map[tileKey]uint64),
		texts: make(map[int]*pageText)}
	s.library = library
	if library == nil {
		s.library = NewLibrary()
		s.ownLibrary = true
	}
	for _, spec := range []struct {
		segment, label, shortcut, icon, fallback, action string
		group                                            int
	}{
		{"find", "Find", "Ctrl+F", "", "/", findAction, 1},
		{"outline", "Contents", "O", "", "≡", outlineAction, 1},
		{"ask", "Ask Crude", ui.FormatShortcut(ui.AskCrudeKey), "\uf075", "Q", askPartAction, 2},
		{"draw", "Draw", "D", "\U000f03d8", "D", inkAction, 2},
		{"annotations", "Annotations", "A", "\uf044", "A", NotesAction, 2},
		{"bookmark", "Bookmark page", "B", "\uf097", "B", bookmarkAction, 2},
		{"highlight", "Highlight selection", "M", "\uf040", "M", markAction, panelchrome.MouseOnly},
		{"zoom-out", "Zoom out", "-", "", "-", zoomOutAction, panelchrome.MouseOnly},
		{"zoom-in", "Zoom in", "+", "", "+", zoomInAction, panelchrome.MouseOnly},
		{"pan", "Drag to pan", "P", "\uf256", "P", panAction, panelchrome.MouseOnly},
		{"inspect-colors", "Show original colors", "I", "\uf042", "I", inspectAction, 3},
		{"fit", "Fit width", "W", "\uf07e", "W", fitAction, 3},
		{"fit-page", "Fit page", "F", "\uf065", "F", fitPageAction, 3},
		{"page", "Go to page", "Ctrl+G", ui.FileIcon.Nerd, "#", pageAction, 1},
		{"previous-page", "Previous page", "[", "\uf106", "↑", prevPageAction, panelchrome.MouseOnly},
		{"next-page", "Next page", "]", "\uf107", "↓", nextPageAction, panelchrome.MouseOnly},
		{"text", "Show text", "T", "\uf031", "T", textAction, 3},
		{"copy", "Copy selection", "Ctrl+C", ui.CopyIcon.Nerd, "C", copyAction, panelchrome.MouseOnly},
		{"reload", "Reload", "R", "\uf021", "R", reloadAction, 4},
	} {
		b := &viewerButton{ViewerButton: panelchrome.NewViewerButton(ui.NewID(id, spec.segment), id, spec.action,
			spec.label, spec.shortcut, spec.icon, spec.fallback), owner: s, action: spec.action}
		b.SetTouchGroup(spec.group)
		switch spec.action {
		case panAction:
			s.panTool = b
		case inspectAction:
			s.inspectTool = b
		}
		s.buttons = append(s.buttons, b)
		s.children = append(s.children, b)
	}
	s.initControls()
	s.outlineEdge = newOutlineEdge(s, ui.NewID(id, "contents-edge"))
	s.SetTokens(s.tokens)
	s.startOpen()
	return s
}

// Name is the file's name as the pane shows it.
func (s *Screen) Name() string { return s.name }

// Rename shows the file under its new path. Its notes move with it.
func (s *Screen) Rename(path string) {
	s.name = filepath.Base(path)
	s.renameNotes(path)
	s.refreshStatus()
}

// Info describes the open document; it is empty until the file opens.
func (s *Screen) Info() pdfdoc.Info { return s.info }

// Place is where a person reads, independent of terminal pixels. Version is
// the file it is from; a new build of the file opens at the same page.
type Place struct {
	Version  string  `json:"version"`
	Page     int     `json:"page"`
	Fraction float64 `json:"fraction"`
	// Zoom is in pixels a point. Without it the pages fit the pane's width,
	// or with WholePage the pane.
	Zoom      float64 `json:"zoom,omitempty"`
	WholePage bool    `json:"whole_page,omitempty"`
}

// Valid checks a saved place before it reaches the layout.
func (p Place) Valid() bool {
	return p.Version != "" && len(p.Version) <= 128 && p.Page >= 0 && p.Page < pdfdoc.MaxPages && p.Fraction >= -1 && p.Fraction <= 1 &&
		(p.Zoom == 0 || p.Zoom >= minScale && p.Zoom <= maxScale)
}

// Place retains a logical page even if the screen is waiting for geometry.
func (s *Screen) Place() Place {
	if s.remembered.Valid() {
		return s.remembered
	}
	place := Place{Version: s.version, Page: s.resumePage, Fraction: s.resumeFraction, WholePage: s.mode == fitPage}
	if s.mode == fitNone {
		place.Zoom = s.scale
	}
	if s.hasPosition {
		return place
	}
	if s.version == "" || len(s.layout.pages) == 0 {
		return Place{}
	}
	place.Page = s.layout.currentPage(s.scrollY)
	p := s.layout.pages[place.Page]
	place.Fraction = (s.scrollY - float64(p.y)) / float64(max(1, p.h))
	return place
}

// Restore queues a saved place for the first successful open, also after a
// password prompt. A file with fewer pages opens at its last one.
func (s *Screen) Restore(place Place) {
	if s.doc == nil && !s.closed && place.Valid() {
		s.remembered = place
	}
}

// Reload opens the file again, as after it changed on disk. The view keeps
// its page, place and zoom. Never display old pixels as the replacement.
func (s *Screen) Reload(open Opener) {
	if s.closed {
		return
	}
	if open != nil {
		s.opener = open
	}
	s.startOpen()
}

// Refresh follows a notice that the file changed. Such a notice also comes for
// a file that is still the same, for example when a watch starts. The document
// then stays open, with its selection and its place.
func (s *Screen) Refresh(open Opener) {
	if s.closed || open == nil || s.doc == nil || s.version == "" {
		s.Reload(open)
		return
	}
	if s.cancelRefresh != nil {
		s.cancelRefresh()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancelRefresh = cancel
	gen, owner, post := s.openGen, s, s.post
	go func() {
		version, err := readVersion(ctx, open)
		if ctx.Err() == nil {
			post(Msg{owner: owner, refreshed: &refreshResult{gen: gen, open: open, version: version, err: err}})
		}
	}()
}

// refreshResult is the version that a file has after a notice.
type refreshResult struct {
	gen     uint64
	open    Opener
	version string
	err     error
}

func readVersion(ctx context.Context, open Opener) (string, error) {
	src, release, err := open(ctx)
	if release != nil {
		defer release()
	}
	if err != nil {
		return "", err
	}
	switch src := src.(type) {
	case interface {
		ReadVersion(ctx context.Context) (string, error)
	}:
		return src.ReadVersion(ctx)
	case interface{ Version() string }:
		return src.Version(), nil
	}
	return "", nil
}

func (s *Screen) applyRefresh(res *refreshResult) {
	if res.gen == s.openGen && (res.err != nil || res.version == "" || res.version != s.version) {
		s.Reload(res.open)
	}
}

func (s *Screen) startOpen() {
	if s.closed || s.opener == nil {
		return
	}
	if s.cancelRefresh != nil {
		s.cancelRefresh()
		s.cancelRefresh = nil
	}
	if s.cancelOpen != nil {
		s.cancelOpen()
	}
	if s.doc != nil {
		if len(s.layout.pages) > 0 {
			s.resumePage = s.layout.currentPage(s.scrollY)
			p := s.layout.pages[s.resumePage]
			s.resumeFraction = (s.scrollY - float64(p.y)) / float64(max(1, p.h))
			s.hasPosition = true
		}
		s.closeDoc()
	}
	s.openGen++
	s.opening = true
	s.openErr = nil
	s.refreshStatus()
	ctx, cancel := context.WithCancel(context.Background())
	s.cancelOpen = cancel
	gen, open, password, owner, post, library := s.openGen, s.opener, s.password, s, s.post, s.library
	go func() {
		res := &openResult{gen: gen}
		src, release, err := open(ctx)
		if err == nil {
			res.doc, res.content, err = library.open(ctx, src, password)
			// The engine of another computer tells the version as it opens.
			if stamped, ok := src.(interface{ Version() string }); ok {
				res.version = stamped.Version()
			}
		}
		if err != nil || strings.HasPrefix(res.content, "snapshot:") {
			if release != nil {
				release()
				release = nil
			}
		}
		if res.doc != nil {
			doc := res.doc
			context.AfterFunc(ctx, func() {
				doc.Close()
				if release != nil {
					release()
				}
			})
			res.release = cancel
		}
		res.err = err
		if ctx.Err() == nil {
			post(Msg{owner: owner, opened: res})
		}
	}()
}

// Apply installs a worker's result or moves an animation one step. It
// reports whether the pane must paint again and returns the next step.
func (s *Screen) Apply(msg Msg) (bool, tea.Cmd) {
	if msg.owner != s {
		return false, nil
	}
	if s.closed {
		msg.Discard()
		return false, nil
	}
	s.renderer.took(msg.job)
	switch {
	case msg.opened != nil:
		return s.applyOpen(msg.opened), nil
	case msg.refreshed != nil:
		gen := s.openGen
		s.applyRefresh(msg.refreshed)
		return s.openGen != gen, nil
	case msg.frame != 0:
		return s.stepAnimation(msg.frame)
	case msg.palette != nil:
		s.applyInkPicture(msg.palette)
		return true, nil
	case msg.doc != s.doc:
		return false, nil
	case msg.outline != nil:
		if !s.info.MoreOutline {
			return false, nil
		}
		s.info.MoreOutline = false
		switch {
		case errors.Is(msg.outline.err, pdfdoc.ErrChanged):
			s.failRead(msg.outline.err)
		case msg.outline.err != nil || len(msg.outline.entries) < len(s.info.Outline):
			s.notice = "Could not read all contents. Reload the PDF to try again."
		default:
			s.info.Outline = msg.outline.entries
			s.refreshStatus()
		}
		return true, nil
	case msg.label != nil:
		if msg.label.gen != s.labelGen {
			return false, nil
		}
		s.cancelLabel()
		switch {
		case errors.Is(msg.label.err, pdfdoc.ErrChanged):
			s.failRead(msg.label.err)
		case msg.label.err != nil:
			s.notice = "Cannot read the page labels. Enter a page number."
		case msg.label.page < 0:
			s.notice = "Page not found. Enter a page number or label."
		default:
			s.goToPage(msg.label.page, false)
			s.request()
			s.refreshStatus()
		}
		return true, nil
	case msg.measured != nil:
		m := msg.measured
		if m.err != nil {
			s.failRead(m.err)
			return true, nil
		}
		changed := false
		for i, p := range m.pages {
			prev := s.info.Pages[m.start+i]
			if prev.W == 0 {
				prev = s.info.Pages[0]
			}
			changed = changed || prev.W != p.W || prev.H != p.H
		}
		copy(s.info.Pages[m.start:], m.pages)
		if changed {
			s.relayout()
		}
		s.request()
		s.refreshStatus()
		return true, nil
	case msg.tile != nil:
		if msg.tile.key.layout == softLayout {
			return s.takeSoft(msg.tile), nil
		}
		if msg.tile.key.layout != s.layoutID {
			return false, nil
		}
		if errors.Is(msg.tile.err, pdfdoc.ErrChanged) {
			s.failRead(msg.tile.err)
			return true, nil
		}
		key := msg.tile.key
		if s.native() {
			// The clean tile and its highlight bands publish as one unit.
			// Never resurrect an earlier selection after a drag or Esc.
			key.marks = 0
			if msg.tile.key.marks != 0 && msg.tile.key.marks != s.shownMarks(key.row, key.col) {
				return false, nil
			}
			if msg.tile.key.marks == 0 && s.tiles[key] != nil {
				return false, nil
			}
		}
		if old := s.tiles[key]; old != nil {
			s.tileBytes -= old.cost()
		}
		s.tileBytes += msg.tile.cost()
		s.tiles[key] = msg.tile
		s.touch(key)
		s.evictTiles()
		if msg.tile.clean == nil && msg.tile.image != nil && s.tiles[key] != nil && s.shownMarks(key.row, key.col) != 0 ||
			s.info.MoreOutline && s.viewportDrawn() {
			s.request()
		}
		return true, nil
	case msg.text != nil:
		if errors.Is(msg.text.err, pdfdoc.ErrChanged) {
			s.failRead(msg.text.err)
			return true, nil
		}
		s.texts[msg.text.page] = msg.text
		s.trimText(msg.text.page)

		if s.pendingShow >= 0 && s.pendingShow < len(s.matches) && s.matches[s.pendingShow].page == msg.text.page {
			show := s.pendingShow
			s.pendingShow = -1
			s.revealMatch(show)
		}
		s.marksVersion++
		s.refreshMarks()
		s.request()
		s.refreshStatus()
		return true, s.animationCmd()
	case msg.followed != nil:
		if s.notes == nil || msg.followed.version != s.version {
			return false, nil
		}
		s.notes.follow(msg.followed.moved)
		return true, nil
	case msg.found != nil:
		paint := s.applySearch(msg.found)
		return paint, s.animationCmd()
	}
	return false, nil
}

func (s *Screen) failRead(err error) { s.closeDoc(); s.openErr = err; s.refreshStatus() }

func (s *Screen) applyOpen(res *openResult) bool {
	if res.gen != s.openGen {
		Msg{opened: res}.Discard()
		return false
	}
	s.opening = false
	if res.err != nil {
		if errors.Is(res.err, pdfdoc.ErrPassword) {
			s.passwordErr = s.askPassword && s.password != ""
			s.secret.SetValue("")
			s.askPassword, s.password = true, ""
			s.openErr = nil
		} else {
			s.askPassword = false
			s.password = ""
			s.secret.SetValue("")
			s.openErr = res.err
		}
		s.refreshStatus()
		return true
	}
	s.doc, s.release, s.info = res.doc, res.release, res.doc.Info()
	s.info.Pages = slices.Clone(s.info.Pages)
	s.version = res.version
	if place := s.remembered; place.Valid() && len(s.info.Pages) > 0 {
		s.resumePage, s.resumeFraction, s.hasPosition = min(place.Page, len(s.info.Pages)-1), place.Fraction, true
		switch {
		case place.Zoom > 0:
			s.mode, s.scale = fitNone, place.Zoom
		case place.WholePage:
			s.mode = fitPage
		}
	}
	s.remembered = Place{}
	s.password = ""
	s.secret.SetValue("")
	s.askPassword, s.passwordErr, s.openErr, s.notice = false, false, nil, ""
	s.renderer = newRenderer(s, s.doc, s.post, res.content)
	s.texts = make(map[int]*pageText)
	s.attachNotes()
	s.outlineOpen = s.outlineOpen && len(s.info.Outline) > 0
	s.relayout()
	if s.query.Text != "" {
		s.startSearch()
	}
	s.request()
	s.refreshStatus()
	return true
}

func (s *Screen) closeDoc() {
	s.pauseNotes()
	s.cancelLabel()
	s.info = pdfdoc.Info{}
	s.layout = docLayout{}
	s.texts = nil
	s.pendingShow = -1
	s.hasSel, s.selecting, s.panning, s.animating = false, false, false, false
	s.matches, s.matchPages, s.pageMarks = nil, nil, nil
	s.current = -1
	s.scrollY, s.targetY = 0, 0
	s.search.gen++
	s.loading = false
	s.presented = pageFrame{}
	if s.renderer != nil {
		s.renderer.close()
		s.renderer = nil
	}
	if s.search.cancel != nil {
		s.search.cancel()
		s.search.cancel = nil
	}
	if s.doc != nil {
		s.doc.Close()
		s.doc = nil
	}
	if s.release != nil {
		s.release()
		s.release = nil
	}
	clear(s.tiles)
	s.dropSoft()
	s.tileBytes = 0
	clear(s.tileUse)
}

// Close stops the workers and closes the file. Results that arrive later
// are ignored.
func (s *Screen) Close() {
	if s.closed {
		return
	}
	if s.cancelOpen != nil {
		s.cancelOpen()
	}
	if s.cancelRefresh != nil {
		s.cancelRefresh()
	}
	s.closeDoc()
	s.detachNotes()
	s.reading.area.Clear()
	s.reading.page = nil
	s.password = ""
	s.secret.SetValue("")
	if s.ownLibrary {
		s.library.Close()
	}
	s.closed = true
}

// NeedsFrame animates only visible pending tiles and active text input.
func (s *Screen) NeedsFrame() bool { return !s.closed && (s.loading || s.entryRow()) }

// Status describes the document and its current reading position.
func (s *Screen) Status() string { return s.status }

// Title is the name that the document gives itself, if any.
func (s *Screen) Title() string { return s.info.Title }

// SetImageGraphics sets measured cell pixels and confirmed protocol support.
// It reports whether they changed.
func (s *Screen) SetImageGraphics(protocol tea.ImageProtocol, cellWidth, cellHeight int) bool {
	cellWidth, cellHeight = max(0, cellWidth), max(0, cellHeight)
	if s.graphics == protocol && s.cellWidth == cellWidth && s.cellHeight == cellHeight {
		return false
	}
	s.graphics, s.cellWidth, s.cellHeight = protocol, cellWidth, cellHeight
	s.relayout()
	s.request()
	s.refreshStatus()
	return true
}

// SetOriginalColors keeps the document's own colors on a dark theme, or
// adapts its pages to the theme. It reports whether the choice changed.
func (s *Screen) SetOriginalColors(original bool) bool {
	if s.original == original {
		return false
	}
	s.original, s.inspect = original, false
	s.relayout()
	s.request()
	s.refreshStatus()
	return true
}

// SetTokens applies theme tokens.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	s.tokens = tokens
	s.reading.area.SetTokens(tokens)
	for _, b := range s.buttons {
		b.SetTokens(tokens)
	}
	s.outlineEdge.SetTokens(tokens)
	s.bar.SetTokens(tokens)
	s.barAcross.SetTokens(tokens)
	for _, b := range []*panelchrome.ViewerButton{s.submit, s.back} {
		b.SetTokens(tokens)
	}
	for _, f := range []*entryField{s.secret, s.jump, s.noteField} {
		f.SetTokens(tokens)
	}
	if s.currentInputs() != s.inputs {
		s.relayout()
		s.request()
	}
}

// Children returns the tool strip's controls and the contents panel's edge.
func (s *Screen) Children() []ui.Component { return s.mounted }

// Measure fills the space it is given.
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout places the tool strip on the left, then an open entry row and the
// pages beside it.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	r.W, r.H = max(0, r.W), max(0, r.H)
	if r != s.Bounds() {
		s.CancelPointerCapture()
	}
	s.SetBounds(r)
	s.layoutCtx = ctx
	// The tools stand in a strip on the left and the pages take the rest. The
	// shell's header shows the status, so a row above the pages exists only
	// while the user types in it.
	s.body = s.strip.Layout(ctx, s.ID(), s.tokens, ui.Rect{W: r.W, H: r.H}, s.children)
	s.mounted = append(append(s.mounted[:0], s.strip.Children()...), s.outlineEdge, s.bar, s.barAcross, s.jump, s.secret, s.noteField, s.submit, s.back)
	for _, c := range s.ink.controls {
		s.mounted = append(s.mounted, c)
	}
	s.layoutViewport()
	s.request()
	s.refreshStatus()
	s.placed = s.controlPlaces()
}

// controlPlaces is what the screen itself opens, closes or moves between two
// layouts: a row to type in and the scrollbars.
type controlPlaces struct {
	entry       bool
	bar, across ui.Rect
}

func (s *Screen) controlPlaces() controlPlaces {
	return controlPlaces{s.entryRow(), s.bar.Bounds(), s.barAcross.Bounds()}
}

// LayoutStale reports that the host must lay the screen out again. Until it
// does, presses go to where the controls were.
func (s *Screen) LayoutStale() bool { return s.placed != s.controlPlaces() }

// layoutViewport gives the pages what the entry row, the palette and the
// contents panel leave.
func (s *Screen) layoutViewport() {
	b, top := s.body, 0
	if s.entryRow() {
		top = min(1, b.H)
	}
	shift := top - s.entryRows
	s.entryRows = top
	s.viewport = ui.Rect{X: b.X, Y: b.Y + top, W: max(0, b.W-1), H: max(0, b.H-top)}
	s.barX = s.viewport.X + s.viewport.W
	if b.W < 3 {
		s.viewport.W, s.barX = b.W, -1
	}
	s.layoutInk(s.layoutCtx)
	if s.wide && !s.layoutCtx.Phone() && s.viewport.H > minBarRows {
		s.viewport.H-- // the scrollbar below the pages
	}
	s.layoutOutline()
	if next := s.currentInputs(); next != s.inputs {
		if s.resized(next) && s.mode != fitPage {
			// The pages stay where they are; the row covers their first line.
			d := float64(shift * s.layout.cellH)
			s.scrollY, s.targetY = s.scrollY+d, s.targetY+d
		}
		size := s.inputs
		size.cols, size.rows = next.cols, next.rows
		if shift == 0 && size == next && s.doc != nil && len(s.layout.pages) > 0 && !s.hasPosition {
			s.resize()
			return
		}
		s.relayout()
	}
}

// placeUnits are the parts of a page unit that a reading place tells apart.
const placeUnits = 16

// standing is where the pages are: the page and its point under the anchor
// of relayout, and the zoom that the person chose.
func (s *Screen) standing() ui.Reading {
	ax, ay := float64(s.inputs.cols)/2, float64(s.inputs.rows)/3
	page, x, y, _ := s.layout.toPage(s.scrollX+ax*float64(s.layout.cellW), s.scrollY+ay*float64(s.layout.cellH))
	at := ui.Reading{Top: page, Row: int(math.Round(y * placeUnits)), Left: int(math.Round(x * placeUnits)), Caret: [2]int{int(s.mode)}}
	if s.mode == fitNone {
		at.Caret[1] = int(math.Round(s.scale * 1000))
	}
	return at
}

// resize lays the pages out for a view of another size. A window that gets
// small and large again shows the same part of the same page.
func (s *Screen) resize() {
	s.scrollX, s.scrollY = s.targetX, s.targetY // a scroll that is on its way arrives
	now := s.standing()
	if !s.place.Holds(now) {
		s.homeX, s.homeY, s.homeCols = s.scrollX, s.scrollY, s.inputs.cols
	}
	home, _, same := s.place.Resize(now, false, s.inputs.cols, s.inputs.rows, s.viewport.W, s.viewport.H)
	s.relayout()
	if !s.viewport.Empty() {
		if same || s.mode != fitPage && s.viewport.W == s.homeCols {
			s.scrollX, s.scrollY = s.homeX, s.homeY
		} else {
			x, y := s.layout.toDoc(min(home.Top, len(s.layout.pages)-1), float64(home.Left)/placeUnits, float64(home.Row)/placeUnits)
			s.scrollX = x - float64(s.viewport.W)/2*float64(s.layout.cellW)
			s.scrollY = y - float64(s.viewport.H)/3*float64(s.layout.cellH)
		}
		s.clampScroll()
		s.targetX, s.targetY = s.scrollX, s.scrollY
	}
	s.place.Settle(s.standing())
}

// minBarRows is a view too short to give a row to a scrollbar.
const minBarRows = 4

// syncWide gives the scrollbar below the pages its row, or takes it back. The
// pages' width does not depend on that row. The text of a page wraps, so it
// needs no scrollbar, and neither does a finger, which would see the page move
// away when the row comes.
func (s *Screen) syncWide() {
	if wide := s.reading.page == nil && s.layout.width > s.layout.viewW && !s.layoutCtx.Viewer; wide != s.wide {
		s.wide = wide
		s.layoutViewport()
	}
}

// resized reports that only the height of the view differs, so the drawn
// tiles stay right.
func (s *Screen) resized(next layoutInputs) bool {
	rows := next.rows
	next.rows = s.inputs.rows
	return rows != s.inputs.rows && next == s.inputs && s.doc != nil && len(s.layout.pages) > 0
}

// cell returns the cell size the layout uses: the terminal's when it shows
// pictures, or two pixels a cell for the cell preview.
func (s *Screen) cell() (cw, ch int) {
	if s.native() {
		return s.cellWidth, s.cellHeight
	}
	return 1, 2
}

// native reports whether the terminal draws the tiles as pictures.
func (s *Screen) native() bool {
	return (s.graphics == tea.ImageKitty || s.graphics == tea.ImageSixel) && s.cellWidth > 0 && s.cellHeight > 0 && s.cellWidth <= 256 && s.cellHeight <= 256
}

func (s *Screen) currentInputs() layoutInputs {
	cw, ch := s.cell()
	return layoutInputs{cols: s.viewport.W, rows: s.viewport.H, cellWidth: cw, cellHeight: ch, scale: s.scale,
		protocol: s.graphics, colors: s.colors(), doc: s.doc}
}

// relayout places the pages for the current size and zoom, keeping the
// place under the anchor still.
func (s *Screen) relayout() {
	s.relayoutAt(float64(s.viewport.W)/2, float64(s.viewport.H)/3)
}

// relayoutAt keeps the document point under view cell (ax, ay) still.
func (s *Screen) relayoutAt(ax, ay float64) { s.relayoutFrom(ax, ay, ax, ay) }

// relayoutFrom moves the document point under view cell (ax, ay) to view cell
// (bx, by), as far as the edges of the document allow.
func (s *Screen) relayoutFrom(ax, ay, bx, by float64) {
	// Zoom may keep the last drawing. A different surface, document or
	// theme cannot use its pixels, even briefly.
	next := s.currentInputs()
	if s.resized(next) && s.mode != fitPage {
		_, ch := s.cell()
		s.layout.viewH, s.inputs = s.viewport.H*ch, next
		s.clampScroll()
		s.clampTarget()
		return
	}
	next.scale = s.inputs.scale
	if next != s.inputs {
		s.presented = pageFrame{}
	}
	if s.doc == nil || s.viewport.Empty() {
		s.inputs = s.currentInputs()
		return
	}
	cw, ch := s.cell()
	vw, vh := s.viewport.W*cw, s.viewport.H*ch
	page, px, py, had := 0, 0.0, 0.0, len(s.layout.pages) == len(s.info.Pages) && s.layout.scale > 0
	if had {
		page, px, py, _ = s.layout.toPage(s.scrollX+ax*float64(s.layout.cellW), s.scrollY+ay*float64(s.layout.cellH))
	}
	if s.mode != fitNone || s.scale <= 0 {
		s.scale = fitScale(s.info.Pages, s.mode, cw, ch, vw, vh)
	}
	s.layout = newLayout(s.info.Pages, s.scale, cw, ch, vw, vh)
	s.grid = s.layout.grid()
	s.layoutID++
	s.inputs = s.currentInputs()
	clear(s.tiles)
	s.tileBytes = 0
	clear(s.tileUse)
	if had && page < len(s.layout.pages) {
		x, y := s.layout.toDoc(page, px, py)
		s.scrollX, s.scrollY = x-bx*float64(cw), y-by*float64(ch)
	}
	if s.hasPosition && len(s.layout.pages) > 0 {
		p := s.layout.pages[min(s.resumePage, len(s.layout.pages)-1)]
		s.scrollY = float64(p.y) + s.resumeFraction*float64(p.h)
		s.hasPosition = false
	}
	s.clampScroll()
	s.targetX, s.targetY = s.scrollX, s.scrollY
	s.animating = false
	s.marksVersion++
	s.refreshMarks()
	s.syncWide()
}

func (s *Screen) clampScroll() {
	mx, my := s.layout.maxScroll()
	s.scrollX = math.Max(0, math.Min(mx, s.scrollX))
	s.scrollY = math.Max(0, math.Min(my, s.scrollY))
}

func (s *Screen) clampTarget() {
	mx, my := s.layout.maxScroll()
	s.targetX = math.Max(0, math.Min(mx, s.targetX))
	s.targetY = math.Max(0, math.Min(my, s.targetY))
}

// colors returns the tile palette from the theme.
func (s *Screen) colors() palette {
	soften := func(role ui.SemanticColor, k float64) [3]uint8 {
		c := rendering.CellPixelColor(s.tokens.Color(role))
		return [3]uint8{uint8(float64(c.R) + (255-float64(c.R))*k), uint8(float64(c.G) + (255-float64(c.G))*k),
			uint8(float64(c.B) + (255-float64(c.B))*k)}
	}
	rgba := func(v [3]uint8) [4]uint8 { return [4]uint8{v[0], v[1], v[2], 255} }
	p := palette{bg: rendering.CellPixelColor(s.tokens.Color(ui.ColorBg)),
		edge: rendering.CellPixelColor(s.tokens.Color(ui.ColorBorder))}
	if !s.original && !s.inspect {
		// Pages made for paper take the pane's background and text color.
		p.page = recolor.NewTheme(p.bg, rendering.CellPixelColor(s.tokens.Color(ui.ColorFg)))
	}
	p.inks = theme.Marks(p.page.Dark())
	m, c, sel := rgba(soften(ui.ColorWarning, .45)), rgba(soften(ui.ColorAccent, .25)), rgba(soften(ui.ColorTextSelection, .35))
	p.saved = rendering.CellPixelColor(s.tokens.Color(ui.ColorWarning))
	p.guest = rendering.CellPixelColor(s.tokens.Color(ui.ColorAccent2))
	p.match.R, p.match.G, p.match.B, p.match.A = m[0], m[1], m[2], m[3]
	p.current.R, p.current.G, p.current.B, p.current.A = c[0], c[1], c[2], c[3]
	p.selection.R, p.selection.G, p.selection.B, p.selection.A = sel[0], sel[1], sel[2], sel[3]
	return p
}

// Kitty Unicode placements fit the whole image to the specified grid;
// x/y/w/h are not a portable way to crop them. Keep one natural-size
// placement and move its placeholder window. Snap only presentation (and
// hit testing), not the zoom anchor, animation or target.
func (s *Screen) view() (x, y int) {
	if s.native() {
		cw, ch := s.cell()
		return int(math.Round(s.scrollX/float64(cw))) * cw, int(math.Round(s.scrollY/float64(ch))) * ch
	}
	return int(math.Round(s.scrollX)), int(math.Round(s.scrollY))
}

// visibleSpans returns the runs of view rows and columns that show each
// tile row and column.
func (s *Screen) visibleSpans() (rows, cols []span) {
	if s.doc == nil || s.viewport.Empty() {
		return nil, nil
	}
	x, y := s.view()
	l := s.layout
	key := spanKey{x, y, s.viewport.W, s.viewport.H, s.grid, l.cellW, l.cellH, l.width, l.height}
	if key != s.spanKey || s.rowSpans == nil {
		// A frame asks three times; the answer changes only with the view.
		s.spanKey = key
		s.rowSpans = spans(s.rowSpans, y, l.cellH, s.viewport.H, s.grid.h, l.height)
		s.colSpans = spans(s.colSpans, x, l.cellW, s.viewport.W, s.grid.w, l.width)
	}
	return s.rowSpans, s.colSpans
}

// spanKey is what the visible spans depend on.
type spanKey struct {
	x, y, w, h   int
	grid         tileGrid
	cellW, cellH int
	width        int
	height       int
}

// request asks the workers for the tiles and page text that the view and
// the area around it need, the view first.
func (s *Screen) request() {
	if s.renderer == nil || s.doc == nil || s.viewport.Empty() {
		return
	}
	l, g := s.layout, s.grid
	_, y := s.view()
	vh := s.viewport.H * l.cellH
	visible := s.tileRows(float64(y), float64(y+vh))
	_, cols := s.visibleSpans()
	colRange := [2]int{0, g.cols - 1}
	if len(cols) > 0 {
		colRange = [2]int{cols[0].tile, cols[len(cols)-1].tile}
	}
	var jobs []job
	// A short pane can show a fraction of a tile. Include every page
	// needed by that tile, or a jump near an unmeasured page can stall.
	firstPage, lastPage := l.visiblePages(float64(min(y-vh, visible[0]*g.h)),
		float64(max(y+2*vh, (visible[1]+1)*g.h+l.cellH)))
	for _, page := range s.softPages() {
		firstPage, lastPage = min(firstPage, page), max(lastPage, page)
	}
	const batch = pdfdoc.PageWindow
	for start := firstPage / batch * batch; start <= lastPage && start < len(s.info.Pages); start += batch {
		if s.info.Pages[start].W == 0 {
			jobs = append(jobs, job{measure: &measureJob{start}})
		}
	}
	add := func(rows [2]int) {
		for i := 0; i <= rows[1]-rows[0]; i++ {
			// Start at opposite ends. If a second page enters the view
			// it can decode while the first page's sheet is in flight.
			row := rows[0] + i/2
			if i%2 == 1 {
				row = rows[1] - i/2
			}
			for col := colRange[0]; col <= colRange[1]; col++ {
				if j := s.tileJob(row, col); j != nil {
					j.bottomFirst = i%2 == 1
					jobs = append(jobs, job{tile: j})
				}
			}
		}
	}
	// Text-only terminals should not have to wait behind rasterization.
	if !s.wantsText() {
		add(visible)
	}
	first, last := l.visiblePages(float64(y), float64(y+vh))
	for p := first; p <= last && p < len(l.pages); p++ {
		// Find, selection, links and the pointer all use a visible page's text.
		if s.texts[p] == nil {
			jobs = append(jobs, job{text: &textJob{page: p}})

		}
	}
	if s.pendingShow >= 0 && s.pendingShow < len(s.matches) {
		if p := s.matches[s.pendingShow].page; s.texts[p] == nil {
			jobs = append([]job{{text: &textJob{page: p}}}, jobs...)
		}
	}
	if s.wantsText() {
		add(visible)
	}
	if s.info.MoreOutline && (s.outlineOpen || s.viewportDrawn()) {
		jobs = append(jobs, job{outline: true})
	}
	if !s.wantsText() || s.reading.page == nil {
		jobs = append(jobs, s.softJobs()...)
		for _, at := range s.prefetch() {
			if j := s.tileJob(at[0], at[1]); j != nil {
				jobs = append(jobs, job{tile: j})
			}
		}
	}
	s.renderer.want(jobs)
}

// prefetch returns the tiles beside the visible ones that the view wants, the
// closest first. Only what the pane can keep: request orders these, and
// evictTiles keeps them. A tile that one wants and the other drops would be
// drawn and sent again on every frame.
func (s *Screen) prefetch() (tiles [][2]int) {
	if tiles, ok := s.around(); ok {
		return tiles
	}
	_, cols := s.visibleSpans()
	if len(cols) == 0 {
		return nil
	}
	_, y := s.view()
	vh := s.viewport.H * s.layout.cellH
	rows := s.prefetchRows(s.tileRows(float64(y), float64(y+vh)), s.tileRows(float64(y+vh), float64(y+2*vh)),
		s.tileRows(float64(y-vh), float64(y)), cols[len(cols)-1].tile-cols[0].tile+1)
	for _, row := range rows {
		for col := cols[0].tile; col <= cols[len(cols)-1].tile; col++ {
			tiles = append(tiles, [2]int{row, col})
		}
	}
	return tiles
}

// A worker can dequeue the last tile while its partner still decodes a
// large photograph. Do not start a bookmark walk merely because the queue
// is empty. The screen knows when all visible results have actually arrived.
func (s *Screen) viewportDrawn() bool {
	rows, cols := s.visibleSpans()
	for _, r := range rows {
		for _, c := range cols {
			if s.shownTile(r.tile, c.tile) == nil {
				return false
			}
		}
	}
	return len(rows) != 0 && len(cols) != 0
}

// tileBudget is the pane's target for retained tile pictures. The tiles in
// view stay whatever they cost; prefetched rows use what is left.
const tileBudget = 48 << 20

// tileCost estimates what one tile of the current grid keeps: its pixels,
// the encoded Kitty picture or Sixel indices, and each cell's placeholder.
func (s *Screen) tileCost() int {
	l := s.layout
	n := (s.grid.w + l.cellW) * (s.grid.h + l.cellH) * 4
	if s.native() {
		pixels := n
		if s.graphics == tea.ImageKitty {
			n += pixels
		} else {
			n += pixels/4 + 1024
		}
		n += (s.grid.w/max(1, l.cellW) + 1) * (s.grid.h/max(1, l.cellH) + 1) * 32
	}
	return max(1, n)
}

// prefetchRows returns the tile rows to draw beyond the view, nearest
// first: two rows ahead for each row behind, as far as the budget allows.
func (s *Screen) prefetchRows(visible, ahead, behind [2]int, cols int) []int {
	if cols <= 0 {
		return nil
	}
	shown := max(0, visible[1]-visible[0]+1) * cols
	room := (min(maxShownTiles, s.budget()/s.tileCost()) - shown) / cols
	var out []int
	next, back := max(ahead[0], visible[1]+1), min(behind[1], visible[0]-1)
	for room > 0 && (next <= ahead[1] || back >= behind[0]) {
		for range 2 {
			if room > 0 && next <= ahead[1] {
				out = append(out, next)
				next++
				room--
			}
		}
		if room > 0 && back >= behind[0] && back >= 0 {
			out = append(out, back)
			back--
			room--
		} else if next > ahead[1] {
			break
		}
	}
	return out
}

// tileRows returns the tile rows that meet document rows y0..y1.
func (s *Screen) tileRows(y0, y1 float64) [2]int {
	g := s.grid
	a := int(math.Max(0, y0)) / max(1, g.h)
	b := int(math.Max(0, math.Min(float64(s.layout.height-1), y1-1))) / max(1, g.h)
	return [2]int{max(0, a), min(g.rows-1, b)}
}

// tileJob returns the job of a tile that is not drawn yet, or nil.
func (s *Screen) tileJob(row, col int) *tileJob {
	if row < 0 || col < 0 || row >= s.grid.rows || col >= s.grid.cols {
		return nil
	}
	x, y, w, h := s.layout.tileRect(s.grid, row, col)
	rect := image.Rect(x, y, x+w, y+h)
	marks := s.tileMarks(rect)
	key := tileKey{layout: s.layoutID, row: row, col: col, marks: hashMarks(marks)}
	var clean *tile
	var previous []tilePixels
	if s.native() {
		slot := tileKey{layout: s.layoutID, row: row, col: col}
		if t := s.tiles[slot]; t != nil {
			s.touch(slot)
			if t.err != nil || t.image == nil || t.key == key {
				return nil
			}
			clean = t
			if t.clean != nil {
				clean, previous = t.clean, t.patches
			}
			if key.marks == 0 {
				s.tileBytes += clean.cost() - t.cost()
				s.tiles[slot] = clean
				return nil
			}
		} else {
			// Draw the reusable paper first. Its arrival requests any
			// marks still needed at that position.
			key, marks = slot, nil
		}
	} else if _, ok := s.tiles[key]; ok {
		s.touch(key)
		return nil
	}
	j := &tileJob{key: key, rect: rect, whole: rect, scale: s.layout.scale, marks: marks, colors: s.colors(), protocol: s.graphics, clean: clean, previous: previous}
	j.cells = image.Pt(w/s.layout.cellW, h/s.layout.cellH)
	// Neighbouring tiles share a viewport-sized strip of the page.
	// Keep the strip fixed as the window scrolls, like the tile grid.
	band := ((s.layout.viewH + s.grid.h - 1) / s.grid.h) * s.grid.h
	top := y / band * band
	j.band = image.Rect(0, top, s.layout.width, top+band+s.layout.cellH)
	if !s.native() {
		j.protocol = tea.ImageNone
	}
	first, last := s.layout.visiblePages(float64(y), float64(y+h))
	for p := first; p <= last && p < len(s.layout.pages); p++ {
		if s.info.Pages[p].W == 0 {
			return nil
		}
		b := s.layout.pages[p]
		box := image.Rect(b.x, b.y, b.x+b.w, b.y+b.h)
		if box.Inset(-1).Overlaps(rect) {
			j.pages = append(j.pages, pagePart{page: p, box: box})
		}
	}
	return j
}

func (s *Screen) touch(k tileKey) {
	s.useClock++
	s.tileUse[k] = s.useClock
}

// evictTiles keeps the budget. It never drops a tile the view shows or wants
// next (prefetch): it
// drops replaced highlights first, then the tiles farthest from the view,
// the least recently used of equals first.
func (s *Screen) evictTiles() {
	if len(s.tiles) <= maxShownTiles && s.tileBytes <= s.budget() {
		return
	}
	rows, cols := s.visibleSpans()
	shown := make(map[*tile]bool, len(rows)*len(cols))
	for _, r := range rows {
		for _, c := range cols {
			if t := s.shownTile(r.tile, c.tile); t != nil {
				shown[t] = true
			}
		}
	}
	for _, at := range s.prefetch() {
		if t := s.shownTile(at[0], at[1]); t != nil {
			shown[t] = true
		}
	}
	distance := func(k tileKey) int {
		d := 0
		if len(rows) > 0 {
			d = max(0, rows[0].tile-k.row, k.row-rows[len(rows)-1].tile)
		}
		if len(cols) > 0 {
			d += max(0, cols[0].tile-k.col, k.col-cols[len(cols)-1].tile)
		}
		return d
	}
	type candidate struct {
		key      tileKey
		distance int
		use      uint64
	}
	victims := make([]candidate, 0, len(s.tiles))
	for k, t := range s.tiles {
		if shown[t] {
			continue
		}
		d := distance(k)
		if current := s.shownMarks(k.row, k.col); k.layout != s.layoutID || k.marks != current && s.tiles[tileKey{layout: k.layout, row: k.row, col: k.col, marks: current}] != nil {
			d = math.MaxInt // replaced by the tile with the current highlights
		}
		victims = append(victims, candidate{k, d, s.tileUse[k]})
	}
	slices.SortFunc(victims, func(a, b candidate) int {
		if a.distance != b.distance {
			return cmp.Compare(b.distance, a.distance)
		}
		return cmp.Compare(a.use, b.use)
	})
	for _, v := range victims {
		if len(s.tiles) <= maxShownTiles && s.tileBytes <= s.budget() {
			return
		}
		s.tileBytes -= s.tiles[v.key].cost()
		delete(s.tiles, v.key)
		delete(s.tileUse, v.key)
	}
}

// shownMarks is the highlight hash the view wants on tile (row, col).
func (s *Screen) shownMarks(row, col int) uint64 {
	x, y, w, h := s.layout.tileRect(s.grid, row, col)
	return hashMarks(s.tileMarks(image.Rect(x, y, x+w, y+h)))
}

// shownTile returns the picture to show for a tile: its own, or the same
// tile with older highlights while the new ones draw.
func (s *Screen) shownTile(row, col int) *tile {
	if s.native() {
		return s.tiles[tileKey{layout: s.layoutID, row: row, col: col}]
	}
	x, y, w, h := s.layout.tileRect(s.grid, row, col)
	key := tileKey{layout: s.layoutID, row: row, col: col, marks: hashMarks(s.tileMarks(image.Rect(x, y, x+w, y+h)))}
	if t := s.tiles[key]; t != nil {
		return t
	}
	var best *tile
	at := uint64(0)
	for k, t := range s.tiles {
		if k.layout == key.layout && k.row == row && k.col == col && s.tileUse[k] >= at {
			best, at = t, s.tileUse[k]
		}
	}
	return best
}

// AppendImagePlacements publishes the tiles in view and, for Kitty, a few
// drawn tiles next to it so they reach the terminal before they show.
func (s *Screen) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	before := len(out)
	out = s.appendPlacements(out)
	if len(out) > before {
		out = s.softPlacements(out)
	}
	s.noteUploads(out[before:])
	return out
}

func (s *Screen) appendPlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	if !s.native() || s.doc == nil || s.outlineCovers() || s.reading.page != nil {
		return out
	}
	rows, cols := s.visibleSpans()
	if !s.presented.complete || s.holdingPages() {
		x, y := s.view()
		s.presentPages(rows, cols, x, y)
	}
	for _, pic := range s.presented.pictures {
		out = append(out, pic.placement)
	}
	if palette, ok := s.inkPlacement(); ok {
		out = append(out, palette)
	}
	if tiles, ok := s.around(); ok {
		return s.uploadAround(out, rows, cols, tiles)
	}
	if s.planar() && s.holdingPages() {
		return s.uploadAround(out, rows, cols, nil)
	}
	if s.graphics != tea.ImageKitty || len(rows) == 0 || s.holdingPages() {
		return out
	}
	warm := 0
	order, most := s.warmTiles(rows)
	for _, row := range order {
		for _, c := range cols {
			if warm >= most {
				return out
			}
			t := s.shownTile(row, c.tile)
			if t == nil || t.image == nil {
				continue
			}
			if t.clean != nil {
				t = t.clean
			}
			warm++
			out = append(out, s.placement(&t.tilePixels))
		}
	}
	return out
}

// Paint draws the pages, the open panels and the note beside an entry field.
func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() {
		return
	}
	bg := s.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	ox, oy = ox+r.X, oy+r.Y
	if s.entryRows > 0 && s.entryNote != "" {
		buf.WriteString(ox+s.noteX, oy+s.body.Y, s.entryNote, s.tokens.Color(ui.ColorMuted), bg, 0)
	}
	v := s.viewport
	if v.Empty() {
		return
	}
	pad, inner := ui.ContentInset(s.body.W, s.tokens.PadLR())
	pad += s.body.X
	muted := s.tokens.Color(ui.ColorMuted)
	message := ""
	switch {
	case s.openErr != nil:
		message = usertext.ReasonOr(s.openErr, "The file cannot be opened")
	case s.askPassword:
		message = "This PDF is protected. Type its password above."
		if s.passwordErr {
			message = "That password is not right. Try again."
		}
	case s.doc == nil:
		message = "Opening " + s.name + "…"
	case len(s.info.Pages) == 0:
		message = "This PDF has no pages"
	}
	if message != "" {
		y := v.Y + v.H/2
		for i, line := range rendering.WrapText(message, max(1, inner)) {
			if y+i < r.H {
				buf.WriteString(ox+pad, oy+y+i, line, muted, bg, 0)
			}
		}
		return
	}
	s.loading = false
	if s.reading.page != nil && !s.outlineCovers() {
		s.presented = pageFrame{}
		s.reading.area.Paint(buf, ox, oy, ctx)
	} else if !s.outlineCovers() {
		s.paintPages(buf, ox+v.X, oy+v.Y, ctx.Frame)
		s.paintNotes(buf, ox, oy)
	}
	s.paintInk(buf, ox, oy)

	if s.outlineOpen {
		s.paintOutline(buf, ox, oy)
	}
	_ = ctx
}

// paintPages paints drawn tiles, the loading tide and failures.
func (s *Screen) paintPages(buf *surface.CellBuffer, x0, y0, frame int) {
	rows, cols := s.visibleSpans()
	bg := s.tokens.Color(ui.ColorBg)
	var tide ui.TextTideMotion
	center := tide.Advance(frame, s.viewport.W, false)
	ink := s.tokens.Color(ui.ColorBorder)
	native := s.native()
	l := s.layout
	sx, sy := s.view()
	if native {
		s.presentPages(rows, cols, sx, sy)
		for _, pic := range s.presented.pictures {
			pic.paint(buf, x0, y0, bg)
		}
		if s.presented.complete {
			return
		}
	}
	for _, r := range rows {
		for _, c := range cols {
			t := s.shownTile(r.tile, c.tile)
			if t != nil && native && t.image != nil {
				continue
			}
			if t != nil && t.pixels != nil {
				s.paintPreview(buf, x0, y0, r, c, t)
				continue
			}
			if t != nil && t.err != nil {
				msg := "Cannot draw this page. Press R to retry."
				buf.WriteString(x0+c.first, y0+r.first, rendering.TruncateVisual(msg, c.count, "…"), s.tokens.Color(ui.ColorWarning), bg, 0)
				continue
			}
			s.loading = true
			for i := range r.count {
				py := float64(sy + (r.first+i)*l.cellH + l.cellH/2)
				for j := range c.count {
					px := float64(sx + (c.first+j)*l.cellW + l.cellW/2)
					if _, _, _, ok := l.toPage(px, py); ok {
						fg, attr := ui.TextTide(ink, 0, s.tokens, center, c.first+j)
						buf.Set(x0+c.first+j, y0+r.first+i, cell.NewCell('▒', fg, bg, attr))
					}
				}
			}
		}
	}
}

// paintPreview paints a tile as half-block cells: each cell shows the
// colors of its top and bottom pixel rows.
func (s *Screen) paintPreview(buf *surface.CellBuffer, x0, y0 int, r, c span, t *tile) {
	cw, ch := s.layout.cellW, s.layout.cellH
	half := max(1, ch/2)
	px, bg := t.pixels, s.tokens.Color(ui.ColorBg)
	for i := range r.count {
		ty := r.offset + i*ch
		for j := range c.count {
			// Each half shows the average of its pixels, so text drawn at a
			// cell size larger than the preview's stays readable as gray.
			tx := c.offset + j*cw
			top := rendering.AverageRGBACell(px, image.Rect(tx, ty, tx+cw, ty+half), bg)
			bottom := rendering.AverageRGBACell(px, image.Rect(tx, ty+half, tx+cw, ty+ch), bg)
			buf.Set(x0+c.first+j, y0+r.first+i, cell.NewCell('▀', top, bottom, 0))
		}
	}
}

// Notice is a message for the shell's footer: the result of an action or how
// to finish it. attention marks a failure that stays until it is solved.
func (s *Screen) Notice() (text string, attention bool) {
	switch {
	case s.notes != nil && s.notes.failed && !s.notes.ready:
		return "Cannot load notes. Open Annotations to retry.", true
	case s.notes != nil && s.notes.failed:
		return "Notes not saved. Open Annotations to retry.", true
	}
	return s.notice, false
}

func (s *Screen) refreshStatus() {
	s.syncText()
	var parts []string
	if n := len(s.info.Pages); n > 0 {
		page := s.layout.currentPage(s.scrollY)
		label := fmt.Sprintf("Page %d of %d", page+1, n)
		if l := s.info.Pages[min(page, n-1)].Label; l != "" && l != strconv.Itoa(page+1) {
			label = fmt.Sprintf("Page %s (%d of %d)", l, page+1, n)
		}
		parts = append(parts, label)
		if s.reading.page != nil {
			parts = append(parts, "Text")
		} else {
			parts = append(parts, fmt.Sprintf("%d%%", int(math.Round(s.scale/actualSize*100))))
			if s.hand {
				parts = append(parts, "Pan")
			}
			if s.inspect {
				parts = append(parts, "Original colors")
			}
		}
	}
	if s.doc != nil && !s.native() && s.graphics != tea.ImageNone {
		parts = append(parts, "Reduced detail")
	}
	s.status = strings.Join(parts, " · ")
	if s.entryRow() != (s.entryRows > 0) {
		s.layoutViewport()
	}
	s.layoutControls()
}

// Read navigation, selection and display modes from the same state as the
// shortcuts. This also covers controls currently in the overflow menu.
func (s *Screen) updateTools() {
	s.updateInk()
	n := len(s.info.Pages)
	ready := s.doc != nil && n > 0
	page := s.layout.currentPage(s.scrollY)
	words := s.reading.page != nil
	for _, b := range s.buttons {
		disabled, selected := !ready, false
		switch b.action {
		case findAction:
			disabled, selected = !ready && (!s.opening || s.askPassword), s.findOpen
		case bookmarkAction:
			selected = s.pageBookmark() != nil
			disabled = !ready || s.notes == nil || !s.notes.ready
			if selected {
				b.SetPresentation("Remove bookmark", "\uf02e", "B")
			} else {
				b.SetPresentation("Bookmark page", "\uf097", "B")
			}
		case markAction:
			disabled = !s.HasActiveSelection() || s.notes == nil || !s.notes.ready
		case askPartAction:
			selected = s.placing == askArea
		case inkAction:
			disabled, selected = !ready || s.notes == nil, s.ink.on
		case NotesAction:
			selected = s.placing != "" && s.placing != askArea || s.editing != nil
		case copyAction:
			disabled = !s.HasActiveSelection()
		case reloadAction:
			disabled = s.opening
		case outlineAction:
			disabled, selected = !ready || len(s.info.Outline) == 0, s.outlineOpen
		case pageAction:
			selected = s.jumping
		case prevPageAction:
			disabled = !ready || page <= 0
		case nextPageAction:
			disabled = !ready || page >= n-1
		case zoomInAction:
			disabled = !ready || !words && s.scale >= maxScale
		case zoomOutAction:
			disabled = !ready || !words && s.scale <= minScale
		case fitAction:
			selected = ready && !words && s.mode == fitWidth
		case fitPageAction:
			selected = ready && !words && s.mode == fitPage
		case panAction:
			selected = s.hand
			if selected {
				b.SetPresentation("Select text", "\uf245", "S")
			} else {
				b.SetPresentation("Drag to pan", "\uf256", "P")
			}
		case inspectAction:
			disabled, selected = !ready || !s.inspect && !s.inputs.colors.page.Dark(), s.inspect
			if selected {
				b.SetPresentation("Use theme colors", "\uf186", "D")
			} else {
				b.SetPresentation("Show original colors", "\uf042", "I")
			}
		case textAction:
			selected = words
			if s.wantsText() {
				b.SetPresentation("Show page image", "\uf03e", "P")
			} else {
				b.SetPresentation("Show text", "\uf031", "T")
			}
		}
		disabled = disabled || s.editing != nil
		b.SetDisabled(disabled)
		b.SetSelected(selected && !disabled)
	}
}

// hashMarks names a set of highlights; 0 for none.
func hashMarks(marks []mark) uint64 {
	if len(marks) == 0 {
		return 0
	}
	h := fnv.New64a()
	var b [17]byte
	for _, m := range marks {
		for i, v := range []int{m.x0, m.y0, m.x1, m.y1} {
			u := uint32(int32(v))
			b[i*4], b[i*4+1], b[i*4+2], b[i*4+3] = byte(u), byte(u>>8), byte(u>>16), byte(u>>24)
		}
		b[16] = byte(m.kind) | m.tint<<4
		_, _ = h.Write(b[:])
		if a := m.art; a != nil {
			// A moved or resized drawing can keep the same clipped edge.
			_, _ = fmt.Fprintf(h, "%s%v", a.key, a.box)
		}
	}
	if v := h.Sum64(); v != 0 {
		return v
	}
	return 1
}

// refreshMarks rebuilds the highlights of each page in document pixels:
// matches, the current match and the selection.
func (s *Screen) refreshMarks() {
	s.pageMarks = make(map[int][]mark)
	s.marksAt = [2]uint64{s.layoutID, s.marksVersion}
	if s.doc == nil || len(s.layout.pages) == 0 {
		return
	}
	add := func(page int, boxes []pdfdoc.Box, kind markKind) {
		for _, b := range boxes {
			x0, y0 := s.layout.toDoc(page, b.X0, b.Y0)
			x1, y1 := s.layout.toDoc(page, b.X1, b.Y1)
			s.pageMarks[page] = append(s.pageMarks[page], mark{x0: int(math.Floor(x0)), y0: int(math.Floor(y0)),
				x1: int(math.Ceil(x1)), y1: int(math.Ceil(y1)), kind: kind})
		}
	}
	for page := range s.texts {
		r := s.matchPages[page]
		if s.texts[page] == nil {
			continue
		}
		for i := r[0]; i < r[1]; i++ {
			kind := markMatch
			if i == s.current {
				kind = markCurrent
			}
			add(page, s.matchBoxes(s.matches[i]), kind)
		}
	}
	if s.asking.started {
		add(s.asking.page, []pdfdoc.Box{s.asking.to}, markSelection)
	}
	if s.hasSel {
		from, to := orderPos(s.selFrom, s.selTo)
		for page, pt := range s.texts {
			if page < from.page || page > to.page {
				continue
			}
			if pt == nil || pt.text == nil {
				continue
			}
			start, end := 0, len(pt.text.Text)
			if page == from.page {
				start = from.index
			}
			if page == to.page {
				end = to.index
			}
			add(page, runBoxes(pt.text, start, end), markSelection)
		}
	}
}

// tileMarks returns the highlights that meet a tile, in tile order.
func (s *Screen) tileMarks(rect image.Rectangle) []mark {
	if s.marksAt != [2]uint64{s.layoutID, s.marksVersion} {
		s.refreshMarks()
	}
	if len(s.pageMarks) == 0 && (s.notes == nil || len(s.notes.pages) == 0) && s.ink.shown == nil && !s.guest.on {
		return nil
	}
	var out []mark
	first, last := s.layout.visiblePages(float64(rect.Min.Y), float64(rect.Max.Y))
	for p := first; p <= last; p++ {
		out = clipMarks(out, s.savedMarks(p), rect)
		if n := s.ink.shown; n != nil && n.Page == p {
			left, top := s.layout.toDoc(p, n.X, n.Y)
			live := placeDrawing(n, left, top, s.layout.scale)
			live.art.live = true
			out = clipMarks(out, []mark{live}, rect)
		}
		out = clipMarks(out, s.pageMarks[p], rect)
		if s.guest.on && s.guest.page == p {
			out = clipMarks(out, s.guestMarks(), rect)
		}
	}
	return out
}

// Changes beyond this tile or band cannot invalidate its pixels.
func clipMarks(out, marks []mark, rect image.Rectangle) []mark {
	for _, m := range marks {
		if clip := image.Rect(m.x0, m.y0, m.x1, m.y1).Intersect(rect); !clip.Empty() {
			out = append(out, mark{clip.Min.X, clip.Min.Y, clip.Max.X, clip.Max.Y, m.kind, m.art, m.tint})
		}
	}
	return out
}

func orderPos(a, b textPos) (textPos, textPos) {
	if b.page < a.page || b.page == a.page && b.index < a.index {
		return b, a
	}
	return a, b
}

// Semantics describes the pane and how to use it.
func (s *Screen) Semantics() ui.Semantics {
	value := s.status
	if s.info.Title != "" && s.info.Title != s.name {
		value = s.info.Title + " · " + value
	}
	return ui.Semantics{Role: ui.RoleGroup, Label: "PDF " + s.name, Value: value,
		Description: "Wheel, arrows, Page Up and Page Down scroll. Plus and minus zoom; W fits the width, F fits the page. " +
			"Ctrl+F finds text; Enter and " + ui.FormatShortcut(ui.PreviousMatchChord) +
			" go to the next and previous match. Drag to select text and Ctrl+C copies it. " +
			"Ctrl+K asks Crude about the selected text or a part that you mark. P switches between pan and select. I shows the original colors. Type a page number to go to that page. O shows the contents. A opens Annotations. B bookmarks the page. M highlights selected text. C adds a comment. X adds a text box. D opens the drawing palette."}
}

// HelpSegments are the footer hints of a focused PDF.
func (s *Screen) HelpSegments() []ui.HintSegment {
	if s.ink.on {
		return []ui.HintSegment{ui.ChordSeg("1-7", "color"), ui.ChordSeg("S", "width"), ui.ChordSeg("Ctrl+Z", "undo"),
			ui.ChordSeg(ui.FormatShortcut(ui.AskCrudeKey), "ask about it"), ui.ChordSeg("Esc", "done")}
	}
	return []ui.HintSegment{ui.ChordSeg("Ctrl+F", "find"), ui.ChordSeg("+/-", "zoom"), ui.ChordSeg(ui.FormatShortcut(ui.AskCrudeKey), "ask"), ui.ChordSeg("D", "draw"), ui.ChordSeg("A", "annotations"), ui.ChordSeg("W", "fit width"),
		ui.ChordSeg("P", "pan"), ui.ChordSeg("I", "colors"), ui.ChordSeg("O", "contents"), ui.ChordSeg("Ctrl+C", "copy")}
}

// Tools returns the screen's tool strip.
func (s *Screen) Tools() *panelchrome.ViewerStrip { return &s.strip }
