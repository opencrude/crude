// Package pdfview shows a PDF document in a pane. Pages stack in one
// column that scrolls smoothly, at any zoom. PDFium (see pdfdoc) draws the
// document in tiles on worker goroutines; the terminal keeps each tile as
// a Kitty or Sixel picture and only moves it while the view scrolls, so a
// scroll costs no drawing. A terminal that shows no pictures gets a cell
// preview of the same tiles. Find highlights every match as it is found,
// text can be selected and copied, and links go to their place in the
// document or ask before a web address opens.
package pdfview

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/pdfdoc"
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
	fitAction      = "pdfview.fit"
	pageAction     = "pdfview.page"
	zoomStep       = 1.25
	frameInterval  = 16 * time.Millisecond
	minStatusRoom  = 8
	maxShownTiles  = 96
	warmPlacements = 8
)

// Opener opens the file's bytes. release is called when the document no
// longer reads them.
type Opener func(ctx context.Context) (src pdfdoc.Source, release func(), err error)

// openResult is the end of an open.
type openResult struct {
	gen     uint64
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

	name    string
	opener  Opener
	doc     *pdfdoc.Document
	release func()
	info    pdfdoc.Info
	openGen uint64
	opening bool
	openErr error
	closed  bool

	// password is the entry of a file that needs one.
	askPassword bool
	password    string
	passwordErr bool

	renderer *renderer

	graphics              tea.ImageProtocol
	cellWidth, cellHeight int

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
	tileUse   map[tileKey]uint64
	useClock  uint64
	markers   map[uint32][]string
	texts     map[int]*pageText
	wantText  map[int]bool
	pageMarks map[int][]mark // highlights per page for the current layout and marks version
	marksAt   [2]uint64      // layout and marks version pageMarks is for

	finding      bool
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
	selFrom   textPos
	selTo     textPos
	hasSel    bool
	lastClick time.Time
	clicks    int
	clickAt   [2]int

	panning bool
	panX    int
	panY    int
	barDrag bool

	jumping  bool
	jumpText string

	outlineOpen bool
	outlineSel  int
	outlineTop  int
	outlineRect ui.Rect
	outlineEdge *ui.SplitDivider // drags the panel's width
	layoutCtx   ui.LayoutContext

	notice    string
	status    string
	statusRow int
	statusW   int
	buttons   []*viewerButton
	children  []ui.Component // the toolbar buttons
	mounted   []ui.Component // the buttons and the panel's edge
}

// textPos is a place in a page's text.
type textPos struct{ page, index int }

// layoutInputs is everything the page layout depends on.
type layoutInputs struct {
	cols, rows            int
	cellWidth, cellHeight int
	scale                 float64
	protocol              tea.ImageProtocol
	bg                    cell.Color
	border                cell.Color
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
	if th == nil {
		th = theme.DefaultDark()
	}
	if post == nil {
		post = func(tea.Msg) {}
	}
	s := &Screen{Base: ui.NewBase(id), tokens: ui.NewTokenSet(th), post: post, now: time.Now, name: name,
		opener: open, graphics: tea.ImageNone, current: -1, pendingShow: -1, barX: -1,
		tiles: make(map[tileKey]*tile), tileUse: make(map[tileKey]uint64), markers: make(map[uint32][]string),
		texts: make(map[int]*pageText), wantText: make(map[int]bool)}
	for _, spec := range []struct{ segment, label, shortcut, icon, fallback, action string }{
		{"find", "Find", "Ctrl+F", "", "/", findAction},
		{"outline", "Contents", "O", "", "≡", outlineAction},
		{"zoom-out", "Zoom out", "-", "", "-", zoomOutAction},
		{"zoom-in", "Zoom in", "+", "", "+", zoomInAction},
		{"fit", "Fit width", "W", "", "W", fitAction},
	} {
		b := &viewerButton{ViewerButton: panelchrome.NewViewerButton(ui.NewID(id, spec.segment), id, spec.action,
			spec.label, spec.shortcut, spec.icon, spec.fallback), owner: s}
		s.buttons = append(s.buttons, b)
		s.children = append(s.children, b)
	}
	s.outlineEdge = newOutlineEdge(s, ui.NewID(id, "contents-edge"))
	s.mounted = append(append([]ui.Component(nil), s.children...), s.outlineEdge)
	s.SetTokens(s.tokens)
	s.startOpen()
	return s
}

// Name is the file's name as the pane shows it.
func (s *Screen) Name() string { return s.name }

// Rename shows the file under a new name, as after it moved.
func (s *Screen) Rename(name string) {
	s.name = name
	s.refreshStatus()
}

// Info describes the open document; it is empty until the file opens.
func (s *Screen) Info() pdfdoc.Info { return s.info }

// Reload opens the file again, as after it changed on disk. The view keeps
// its page, place and zoom; the old pages stay until the new file opens.
func (s *Screen) Reload(open Opener) {
	if s.closed {
		return
	}
	if open != nil {
		s.opener = open
	}
	s.startOpen()
}

func (s *Screen) startOpen() {
	if s.closed || s.opener == nil {
		return
	}
	s.openGen++
	s.opening = true
	gen, open, password, owner, post := s.openGen, s.opener, s.password, s, s.post
	go func() {
		ctx := context.Background()
		res := &openResult{gen: gen}
		src, release, err := open(ctx)
		if err == nil {
			res.doc, err = pdfdoc.Open(ctx, src, password)
			if err != nil && release != nil {
				release()
			} else {
				res.release = release
			}
		}
		res.err = err
		post(Msg{owner: owner, opened: res})
	}()
}

// Apply installs a worker's result or moves an animation one step. It
// reports whether the pane must paint again and returns the next step.
func (s *Screen) Apply(msg Msg) (bool, tea.Cmd) {
	if msg.owner != s {
		return false, nil
	}
	if s.closed {
		if msg.opened != nil && msg.opened.doc != nil {
			msg.opened.doc.Close()
			if msg.opened.release != nil {
				msg.opened.release()
			}
		}
		return false, nil
	}
	switch {
	case msg.opened != nil:
		return s.applyOpen(msg.opened), nil
	case msg.frame != 0:
		return s.stepAnimation(msg.frame)
	case msg.doc != s.doc:
		return false, nil
	case msg.tile != nil:
		if msg.tile.key.layout != s.layoutID {
			return false, nil
		}
		s.tiles[msg.tile.key] = msg.tile
		s.touch(msg.tile.key)
		s.evictTiles()
		return true, nil
	case msg.text != nil:
		s.texts[msg.text.page] = msg.text
		delete(s.wantText, msg.text.page)
		if s.pendingShow >= 0 && s.pendingShow < len(s.matches) && s.matches[s.pendingShow].page == msg.text.page {
			show := s.pendingShow
			s.pendingShow = -1
			s.revealMatch(show)
		}
		s.marksVersion++
		s.refreshMarks()
		return true, s.animationCmd()
	case msg.found != nil:
		paint := s.applySearch(msg.found)
		return paint, s.animationCmd()
	}
	return false, nil
}

func (s *Screen) applyOpen(res *openResult) bool {
	if res.gen != s.openGen {
		if res.doc != nil {
			res.doc.Close()
			if res.release != nil {
				res.release()
			}
		}
		return false
	}
	s.opening = false
	if res.err != nil {
		if errors.Is(res.err, pdfdoc.ErrPassword) {
			s.passwordErr = s.askPassword && s.password != ""
			s.askPassword, s.password = true, ""
			s.openErr = nil
		} else if s.doc == nil {
			s.openErr = res.err
		} else {
			s.notice = usertext.ReasonOr(res.err, "The file cannot be read again")
		}
		s.refreshStatus()
		return true
	}
	// Keep the reader's place across a reload.
	page, frac := 0, 0.0
	reload := s.doc != nil
	if reload {
		page = s.layout.currentPage(s.scrollY)
		if page < len(s.layout.pages) {
			p := s.layout.pages[page]
			frac = (s.scrollY - float64(p.y)) / float64(max(1, p.h))
		}
		s.closeDoc()
	}
	s.doc, s.release, s.info = res.doc, res.release, res.doc.Info()
	s.askPassword, s.passwordErr, s.openErr, s.notice = false, false, nil, ""
	s.renderer = newRenderer(s, s.doc, s.post)
	s.texts, s.wantText = make(map[int]*pageText), make(map[int]bool)
	s.relayout()
	if reload && page < len(s.layout.pages) {
		p := s.layout.pages[page]
		s.scrollY = float64(p.y) + frac*float64(p.h)
		s.targetY = s.scrollY
		s.clampScroll()
	}
	if s.query.Text != "" {
		s.startSearch()
	}
	s.request()
	s.refreshStatus()
	return true
}

func (s *Screen) closeDoc() {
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
	clear(s.tileUse)
}

// Close stops the workers and closes the file. Results that arrive later
// are ignored.
func (s *Screen) Close() {
	if s.closed {
		return
	}
	s.closeDoc()
	s.closed = true
}

// Status describes the document for the shell header.
func (s *Screen) Status() string { return s.status }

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

// SetTokens applies theme tokens.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	s.tokens = tokens
	for _, b := range s.buttons {
		b.SetTokens(tokens)
	}
	s.outlineEdge.SetTokens(tokens)
	if s.currentInputs() != s.inputs {
		s.relayout()
		s.request()
	}
}

// Children returns the toolbar buttons and the contents panel's edge. A
// row being typed in takes the buttons' place.
func (s *Screen) Children() []ui.Component {
	if s.entryRow() {
		return s.mounted[len(s.mounted)-1:]
	}
	return s.mounted
}

// Measure fills the space it is given.
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout places the toolbar on the first row and the pages below it.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	r.W, r.H = max(0, r.W), max(0, r.H)
	if r != s.Bounds() {
		s.CancelPointerCapture()
	}
	s.SetBounds(r)
	s.layoutCtx = ctx
	pad, inner := ui.ContentInset(r.W, s.tokens.PadLR())
	buttons := s.children
	if s.entryRow() {
		// The entry row takes the whole width.
		for _, b := range s.buttons {
			b.Layout(ctx, ui.Rect{})
		}
		buttons = nil
	}
	panelchrome.LayoutViewerActions(ctx, ui.Rect{X: pad, W: inner, H: min(1, r.H)}, buttons)
	s.statusRow, s.statusW = 0, inner
	if len(buttons) > 0 {
		if first := s.buttons[0].Bounds(); !first.Empty() {
			s.statusW = first.X - pad - 1
		}
	}
	top := min(1, r.H)
	if len(buttons) > 0 && s.statusW < minStatusRoom && r.H >= 6 {
		s.statusRow, s.statusW, top = 1, inner, 2
	}
	s.viewport = ui.Rect{Y: top, W: max(0, r.W-1), H: max(0, r.H-top)}
	s.barX = s.viewport.W
	if r.W < 3 {
		s.viewport.W, s.barX = r.W, -1
	}
	s.layoutOutline()
	if s.currentInputs() != s.inputs {
		s.relayout()
	}
	s.request()
	s.refreshStatus()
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
	return (s.graphics == tea.ImageKitty || s.graphics == tea.ImageSixel) && s.cellWidth > 0 && s.cellHeight > 0
}

func (s *Screen) currentInputs() layoutInputs {
	cw, ch := s.cell()
	return layoutInputs{cols: s.viewport.W, rows: s.viewport.H, cellWidth: cw, cellHeight: ch, scale: s.scale,
		protocol: s.graphics, bg: s.tokens.Color(ui.ColorBg), border: s.tokens.Color(ui.ColorBorder), doc: s.doc}
}

// relayout places the pages for the current size and zoom, keeping the
// place under the anchor still.
func (s *Screen) relayout() {
	s.relayoutAt(float64(s.viewport.W)/2, float64(s.viewport.H)/3)
}

// relayoutAt keeps the document point under view cell (ax, ay) still.
func (s *Screen) relayoutAt(ax, ay float64) {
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
	clear(s.tileUse)
	if had && page < len(s.layout.pages) {
		x, y := s.layout.toDoc(page, px, py)
		s.scrollX, s.scrollY = x-ax*float64(cw), y-ay*float64(ch)
	}
	s.clampScroll()
	s.targetX, s.targetY = s.scrollX, s.scrollY
	s.animating = false
	s.marksVersion++
	s.refreshMarks()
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
	m, c, sel := rgba(soften(ui.ColorWarning, .45)), rgba(soften(ui.ColorAccent, .25)), rgba(soften(ui.ColorTextSelection, .35))
	p.match.R, p.match.G, p.match.B, p.match.A = m[0], m[1], m[2], m[3]
	p.current.R, p.current.G, p.current.B, p.current.A = c[0], c[1], c[2], c[3]
	p.selection.R, p.selection.G, p.selection.B, p.selection.A = sel[0], sel[1], sel[2], sel[3]
	return p
}

// view returns the shown scroll position in whole pixels.
func (s *Screen) view() (x, y int) {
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
	ahead := s.tileRows(float64(y+vh), float64(y+2*vh))
	behind := s.tileRows(float64(y-vh), float64(y))
	_, cols := s.visibleSpans()
	colRange := [2]int{0, g.cols - 1}
	if len(cols) > 0 {
		colRange = [2]int{cols[0].tile, cols[len(cols)-1].tile}
	}
	var jobs []job
	add := func(rows [2]int) {
		for row := rows[0]; row <= rows[1]; row++ {
			for col := colRange[0]; col <= colRange[1]; col++ {
				if j := s.tileJob(row, col); j != nil {
					jobs = append(jobs, job{tile: j})
				}
			}
		}
	}
	add(visible)
	first, last := l.visiblePages(float64(y), float64(y+vh))
	for p := first; p <= last && p < len(l.pages); p++ {
		// Find, selection, links and the pointer all use a visible page's text.
		if s.texts[p] == nil {
			jobs = append(jobs, job{text: &textJob{page: p}})
			s.wantText[p] = true
		}
	}
	if s.pendingShow >= 0 && s.pendingShow < len(s.matches) {
		if p := s.matches[s.pendingShow].page; s.texts[p] == nil {
			jobs = append([]job{{text: &textJob{page: p}}}, jobs...)
		}
	}
	add(ahead)
	add(behind)
	s.renderer.want(jobs)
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
	if _, ok := s.tiles[key]; ok {
		s.touch(key)
		return nil
	}
	j := &tileJob{key: key, rect: rect, scale: s.layout.scale, marks: marks, colors: s.colors(), protocol: s.graphics}
	if !s.native() {
		j.protocol = tea.ImageNone
	}
	first, last := s.layout.visiblePages(float64(y), float64(y+h))
	for p := first; p <= last && p < len(s.layout.pages); p++ {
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

// evictTiles keeps the most recently used tiles.
func (s *Screen) evictTiles() {
	for len(s.tiles) > maxShownTiles {
		var oldest tileKey
		at := uint64(math.MaxUint64)
		for k := range s.tiles {
			if u := s.tileUse[k]; u < at {
				oldest, at = k, u
			}
		}
		delete(s.tiles, oldest)
		delete(s.tileUse, oldest)
	}
}

// shownTile returns the picture to show for a tile: its own, or the same
// tile with older highlights while the new ones draw.
func (s *Screen) shownTile(row, col int) *tile {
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
	if !s.native() || s.doc == nil || s.outlineCovers() {
		return out
	}
	rows, cols := s.visibleSpans()
	cw, ch := s.cellWidth, s.cellHeight
	seen := map[uint32]bool{}
	for _, r := range rows {
		for _, c := range cols {
			t := s.shownTile(r.tile, c.tile)
			if t == nil || t.image == nil || seen[t.image.ID()] {
				continue
			}
			seen[t.image.ID()] = true
			out = append(out, tea.ImagePlacement{Image: t.image, Columns: c.count, Rows: r.count,
				Protocol: s.graphics, CellWidth: cw, CellHeight: ch,
				SourceX: c.offset, SourceY: r.offset, SourceWidth: c.count * cw, SourceHeight: r.count * ch})
		}
	}
	if s.graphics != tea.ImageKitty || len(rows) == 0 {
		return out
	}
	warm := 0
	for _, dr := range []int{1, -1, 2, -2} {
		row := rows[0].tile + dr
		if dr > 0 {
			row = rows[len(rows)-1].tile + dr
		}
		for _, c := range cols {
			if warm >= warmPlacements {
				return out
			}
			t := s.shownTile(row, c.tile)
			if t == nil || t.image == nil || seen[t.image.ID()] {
				continue
			}
			seen[t.image.ID()] = true
			warm++
			out = append(out, tea.ImagePlacement{Image: t.image, Columns: 1, Rows: 1, Protocol: s.graphics,
				CellWidth: cw, CellHeight: ch, SourceWidth: cw, SourceHeight: ch})
		}
	}
	return out
}

// placeholder returns the cell text that shows cell (row, col) of a
// placement of image id.
func (s *Screen) placeholder(id uint32, row, col int) string {
	const stride = maxTileCells + 1
	m := s.markers[id]
	if m == nil {
		if len(s.markers) > 4*maxShownTiles {
			clear(s.markers)
		}
		m = make([]string, stride*stride)
		s.markers[id] = m
	}
	i := row*stride + col
	if row >= stride || col >= stride {
		return rendering.ImagePlaceholder(id, row, col)
	}
	if m[i] == "" {
		m[i] = rendering.ImagePlaceholder(id, row, col)
	}
	return m[i]
}

// Paint draws the toolbar row, the pages and the scrollbar.
func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() {
		return
	}
	bg := s.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	ox, oy = ox+r.X, oy+r.Y
	s.paintTopRow(buf, ox, oy)
	v := s.viewport
	if v.Empty() {
		return
	}
	pad, inner := ui.ContentInset(r.W, s.tokens.PadLR())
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
	s.paintPages(buf, ox+v.X, oy+v.Y)
	s.paintScrollbar(buf, ox, oy)
	if s.outlineOpen {
		s.paintOutline(buf, ox, oy)
	}
	_ = ctx
}

// paintPages paints the view: tile placeholders where a tile is drawn,
// blank paper where it is still drawing, and the background around pages.
func (s *Screen) paintPages(buf *surface.CellBuffer, x0, y0 int) {
	rows, cols := s.visibleSpans()
	bg := s.tokens.Color(ui.ColorBg)
	paper := rendering.ImagePixelToCell(color.White, bg)
	native := s.native()
	l := s.layout
	sx, sy := s.view()
	for _, r := range rows {
		for _, c := range cols {
			t := s.shownTile(r.tile, c.tile)
			if t != nil && native && t.image != nil {
				id := t.image.ID()
				fg := rendering.ImagePlaceholderColor(id)
				for i := range r.count {
					for j := range c.count {
						buf.Set(x0+c.first+j, y0+r.first+i, cell.NewClusterCell(s.placeholder(id, i, j), 1, fg, bg, 0))
					}
				}
				continue
			}
			if t != nil && t.pixels != nil {
				s.paintPreview(buf, x0, y0, r, c, t)
				continue
			}
			// Not drawn yet: paper where a page is, so the layout shows
			// at once.
			for i := range r.count {
				py := float64(sy + (r.first+i)*l.cellH + l.cellH/2)
				for j := range c.count {
					px := float64(sx + (c.first+j)*l.cellW + l.cellW/2)
					if _, _, _, ok := l.toPage(px, py); ok {
						buf.Set(x0+c.first+j, y0+r.first+i, cell.BlankCell(paper))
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

func (s *Screen) paintScrollbar(buf *surface.CellBuffer, ox, oy int) {
	if s.barX < 0 {
		return
	}
	v := s.viewport
	sm := ui.NewScrollModel()
	ch := max(1, s.layout.cellH)
	sm.SetContent((s.layout.height + ch - 1) / ch)
	sm.SetViewport(v.H)
	sm.ScrollTo(int(math.Round(s.scrollY / float64(ch))))
	bg := s.tokens.Color(ui.ColorBg)
	for row := range v.H {
		buf.Set(ox+s.barX, oy+v.Y+row, ui.ScrollbarCellState(sm, v.H, row, s.tokens, bg, s.barDrag))
	}
}

// paintTopRow paints the status and, in an entry mode, its entry.
func (s *Screen) paintTopRow(buf *surface.CellBuffer, ox, oy int) {
	r := s.Bounds()
	pad, inner := ui.ContentInset(r.W, s.tokens.PadLR())
	bg := s.tokens.Color(ui.ColorBg)
	fg, muted := s.tokens.Color(ui.ColorFg), s.tokens.Color(ui.ColorMuted)
	accent := s.tokens.Color(ui.ColorAccent)
	if inner <= 0 {
		return
	}
	entry := func(label, value, note string) {
		x := ox + pad
		buf.WriteString(x, oy, label, muted, bg, 0)
		x += rendering.VisibleWidth(label)
		room := inner - rendering.VisibleWidth(label) - rendering.VisibleWidth(note) - 2
		shown := value + "▏"
		if w := rendering.VisibleWidth(shown); w > room && room > 1 {
			shown = "…" + keepEnd(shown, room-1)
		}
		buf.WriteString(x, oy, shown, fg, bg, 0)
		if note != "" {
			buf.WriteString(ox+pad+inner-rendering.VisibleWidth(note), oy, note, muted, bg, 0)
		}
	}
	switch {
	case s.askPassword:
		entry("Password: ", strings.Repeat("•", len([]rune(s.password))), "Enter opens")
		return
	case s.jumping:
		entry("Go to page: ", s.jumpText, fmt.Sprintf("1 to %d", len(s.info.Pages)))
		return
	case s.finding:
		entry(ui.SearchGlyph(s.tokens), s.query.Text, s.findNote())
		return
	}
	if s.statusW <= 0 || s.statusRow >= r.H {
		return
	}
	text := s.status
	if s.notice != "" {
		text = s.notice
	}
	buf.WriteString(ox+pad, oy+s.statusRow, rendering.TruncateVisual(text, s.statusW, "…"), muted, bg, 0)
	_ = accent
}

// findNote is the right side of the find row: the matches and the options.
func (s *Screen) findNote() string {
	var parts []string
	switch {
	case s.searchErr != nil && len(s.matches) == 0 && s.query.Text != "":
		parts = append(parts, usertext.ReasonOr(s.searchErr, "Cannot search"))
	case s.query.Text == "":
	case len(s.matches) == 0 && s.searchDone:
		parts = append(parts, "No match")
	case len(s.matches) == 0:
		parts = append(parts, "Searching…")
	default:
		n := strconv.Itoa(len(s.matches))
		if s.searchCapped {
			n += "+"
		}
		if !s.searchDone {
			n += "…"
		}
		parts = append(parts, fmt.Sprintf("%d of %s", s.current+1, n))
	}
	var opts []string
	if s.query.CaseSensitive {
		opts = append(opts, "Aa")
	}
	if s.query.WholeWord {
		opts = append(opts, "Word")
	}
	if s.query.Regex {
		opts = append(opts, ".*")
	}
	if len(opts) > 0 {
		parts = append(parts, strings.Join(opts, " "))
	}
	return strings.Join(parts, "  ")
}

func (s *Screen) refreshStatus() {
	var parts []string
	title := s.info.Title
	if title == "" {
		title = s.name
	}
	parts = append(parts, title)
	if n := len(s.info.Pages); n > 0 {
		page := s.layout.currentPage(s.scrollY)
		label := fmt.Sprintf("Page %d of %d", page+1, n)
		if l := s.info.Pages[min(page, n-1)].Label; l != "" && l != strconv.Itoa(page+1) {
			label = fmt.Sprintf("Page %s (%d of %d)", l, page+1, n)
		}
		parts = append(parts, label)
		parts = append(parts, fmt.Sprintf("%d%%", int(math.Round(s.scale/actualSize*100))))
	}
	if s.doc != nil && !s.native() && s.graphics != tea.ImageNone {
		parts = append(parts, "Reduced detail")
	}
	if len(s.matches) > 0 && !s.finding {
		parts = append(parts, fmt.Sprintf("Match %d of %d", s.current+1, len(s.matches)))
	}
	s.status = strings.Join(parts, " · ")
	enabled := s.doc != nil && len(s.info.Pages) > 0
	for _, b := range s.buttons {
		b.SetDisabled(!enabled)
	}
	if len(s.info.Outline) == 0 {
		s.buttons[1].SetDisabled(true)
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
		b[16] = byte(m.kind)
		_, _ = h.Write(b[:])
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
	for page, r := range s.matchPages {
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
	if s.hasSel {
		from, to := orderPos(s.selFrom, s.selTo)
		for page := from.page; page <= to.page; page++ {
			pt := s.texts[page]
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
	if len(s.pageMarks) == 0 {
		return nil
	}
	var out []mark
	first, last := s.layout.visiblePages(float64(rect.Min.Y), float64(rect.Max.Y))
	for p := first; p <= last; p++ {
		for _, m := range s.pageMarks[p] {
			if image.Rect(m.x0, m.y0, m.x1, m.y1).Overlaps(rect) {
				out = append(out, m)
			}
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
	return ui.Semantics{Role: ui.RoleGroup, Label: "PDF " + s.name, Value: s.status,
		Description: "Wheel, arrows, Page Up and Page Down scroll. Plus and minus zoom; W fits the width, F fits the page. " +
			"Ctrl+F finds text; Enter and " + ui.FormatShortcut(ui.PreviousMatchChord) +
			" go to the next and previous match. Drag to select text and Ctrl+C copies it. " +
			"Type a page number to go to that page. O shows the contents."}
}

// HelpSegments are the footer hints of a focused PDF.
func HelpSegments() []ui.HintSegment {
	return []ui.HintSegment{ui.ChordSeg("Ctrl+F", "find"), ui.ChordSeg("+/-", "zoom"), ui.ChordSeg("W", "fit width"),
		ui.ChordSeg("O", "contents"), ui.ChordSeg("Ctrl+C", "copy")}
}

// keepEnd drops runes from the start of s until it fits in w columns.
func keepEnd(s string, w int) string {
	r := []rune(s)
	for len(r) > 0 && rendering.VisibleWidth(string(r)) > w {
		r = r[1:]
	}
	return string(r)
}
