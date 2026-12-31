package markdownlive

import (
	"bytes"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"

	"crude/text/mdsyntax"
	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/textsource"
	"crude/tui/theme"
	"crude/tui/ui"
)

// View shows the text of an editor as rendered Markdown that the user edits
// in place. The editor owns the text, the caret, the selection, undo and
// saving; the view lays the text out, moves the caret through what it
// shows and makes the edits that Markdown structure needs.
type View struct {
	ui.Base
	th     *theme.Theme
	tokens *ui.TokenSet
	pal    *palette
	palKey paletteKey
	links  rendering.MarkdownLinks

	ed   textsource.Text
	tree *mdsyntax.Tree
	// syntax is how the text parses; lexer colors source code.
	syntax Syntax
	lexer  chroma.Lexer
	// lines numbers the lines of source code.
	lines lineIndex
	// winStart is where a window's part started when the tree was built,
	// and topAbs is the document offset of the top row, or -1.
	winStart, topAbs int64
	wantTop          bool
	requestedTop     int64
	atFileEnd        bool
	centerPending    bool
	restoreCaret     *int64
	setupCount       int
	windowRules      string
	// src and srcBytes are the text the tree describes; srcBytes is the
	// editor's buffer of that revision, which the editor never changes.
	src      string
	srcBytes []byte
	rev      uint64
	// layouts holds the laid-out rows of each top-level block, and of the
	// lines after the last block at index tree.Len(). nil entries are laid
	// out when needed.
	layouts []*blockLayout
	cached  int
	scratch []item // empty, cleared inline storage shared by successive layouts

	pics              *pictureCache
	headings          string
	tools, tableTools []panelchrome.ViewerTool
	// following means the source editor, not this view, has the keyboard.
	following bool
	editing   bool // live input, not a passive preview or a dismissed edit

	// The content area: width columns from x, height rows. pad is the
	// blank margin on each side.
	width, height, pad int
	phone              bool // the text stands on the phone margins (Layout)

	top viewPos
	// caret is the caret offset of the last frame; a change scrolls the
	// caret into view.
	caret       int64
	forceReveal bool
	// goal is the column that vertical motion keeps, or -1.
	goal int

	blink     ui.CursorBlinkState
	pointer   pointerState
	bar       *ui.ScrollModel
	measure   rowMeasures
	placed    []*ui.Picture
	cellLinks map[string]*cell.Link
	graphics  ui.ImageGraphics
	// shownMatch finds the matches of the open search for Paint, or is nil.
	shownMatch                     func(start, end int) (found, current bool)
	loading, pending, caretVisible bool
	place                          ui.ReadingPlace // through changes of size (resize)
	paintedTop                     viewPos
	paintedCaret, paintedY         int
	frame                          int
}

// viewPos is a row of a block.
type viewPos struct{ block, row int }

type paletteKey struct {
	tokens           *ui.TokenSet
	version          uint64
	direction, width uint64
	nerd             bool
}

// blockLayout is the rows of one block and what they depend on.
// waitingFor is a drawing that a layout waits for, and whether its text shows
// already.
type waitingFor struct {
	key  string
	late bool
}

type blockLayout struct {
	node *mdsyntax.Node
	// gap is where the block starts after its base, and end where it ends.
	gap, end       int
	key            layoutKey
	caretDependent bool
	exactCaret     bool
	rows           []row
	paragraphs     []listParagraph
	ordered        bool // the rows have disjoint caret stops in source order
	// pending is set when a picture was still being drawn.
	pending    bool
	waiting    []waitingFor
	progress   pictureProgress
	picVersion uint64
}

// A completion elsewhere in the viewport cannot change this block's rows.
// Check its own outstanding keys once per batch of arrivals. A discarded
// request needs a new lookup, just like a completed one.
func (l *blockLayout) picturesCurrent(p *pictureCache) bool {
	if !l.pending || l.picVersion == p.version {
		return true
	}
	for _, w := range l.waiting {
		if e := p.entries[w.key]; e == nil || !e.res.pending || e.res.late != w.late {
			return false
		}
	}
	l.picVersion = p.version
	return true
}

// layoutKey is everything besides the source that a layout depends on.
// The caret fields are relative to the block's base, or -1 when the caret
// is elsewhere.
type layoutKey struct {
	width, height      int
	pal                paletteKey
	revealLo, revealHi int
	caretLo, caretHi   int
	graphics           bool
	// line is the number of the block's first line, and gutter the width
	// of the line numbers, in source code.
	line, gutter int
}

// New returns a view. deliver receives finished pictures from worker
// goroutines; the owner passes them back with Apply.
func New(th *theme.Theme, id ui.ComponentID, deliver func(tea.Msg)) *View {
	if th == nil {
		th = theme.DefaultDark()
	}
	v := &View{Base: ui.NewBase(id), th: th, tokens: ui.NewTokenSet(th), goal: -1, caret: -1, topAbs: -1, pics: newPictureCache(deliver)}
	return v
}

// SetTheme replaces the theme.
func (v *View) SetTheme(th *theme.Theme) {
	if th == nil || th == v.th {
		return
	}
	v.th = th
	v.SetTokens(ui.NewTokenSet(th))
}

// SetTokens replaces the theme tokens.
func (v *View) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	v.tokens = tokens
}

// SetPictures sets what draws the document's pictures. A new value draws
// every picture again.
func (v *View) SetPictures(p Pictures) {
	if v.pics.setSource(p) {
		v.dropLayouts()
	}
}

// Syntax is how the view reads its text.
type Syntax uint8

const (
	// Markdown shows the text as Markdown.
	Markdown Syntax = iota
	// Typst shows the text as Typst markup.
	Typst
	// Source shows the text as source code, with line numbers.
	Source
)

// SetSyntax sets how the view reads its text. lexer names the chroma lexer
// that colors source code; an empty or unknown name shows plain text.
func (v *View) SetSyntax(syntax Syntax, lexer string) {
	var lx chroma.Lexer
	if syntax == Source && lexer != "" {
		lx = lexers.Get(lexer)
		if lx != nil && lx.Config().Name == "fallback" {
			lx = nil
		}
	}
	if v.syntax != syntax || v.lexer != lx {
		v.syntax, v.lexer = syntax, lx
		v.tree = nil
	}
}

// options are the syntax the view parses.
func (v *View) options() mdsyntax.Options {
	switch v.syntax {
	case Typst:
		return mdsyntax.TypstMarkup
	case Source:
		return mdsyntax.SourceCode
	}
	return mdsyntax.Extended
}

// SetLinks sets how the document's relative links resolve.
func (v *View) SetLinks(links rendering.MarkdownLinks) {
	if v.links != links {
		v.links = links
		clear(v.cellLinks)
	}
}

// RevealCaret scrolls the caret into view at the next layout, even when it
// has not moved since the view last showed it.
func (v *View) RevealCaret() { v.forceReveal = true }

// FollowSource keeps a split preview rendered while the source editor edits
// delimiters, formulas and diagrams. Both panes still share the selection.
func (v *View) FollowSource(follow bool) {
	if v.following != follow {
		v.following = follow
		v.RevealCaret()
	}
}

// Apply takes a finished picture. It reports whether the view should
// paint again.
func (v *View) Apply(msg PictureMsg) bool {
	if !v.pics.apply(msg) {
		return false
	}
	// A finished picture can replace a much taller placeholder. Preserve
	// the painted insertion point unless the user has since scrolled,
	// changed the text or moved the caret.
	if v.caretVisible && v.tree != nil && v.ready() && v.ed.Revision() == v.rev && v.top == v.paintedTop && !v.forceReveal {
		if _, at := v.ed.CaretOffsets(); at == v.paintedCaret {
			v.anchorCaret(v.paintedY)
			v.paintedTop = v.top
		}
	}
	return true
}

// NeedsFrame reports a visible loading animation, not offscreen worker jobs.
func (v *View) NeedsFrame() bool { return v.loading && !v.Bounds().Empty() }

// PicturesPending reports unfinished work in blocks used for the last
// painted viewport. Unlike NeedsFrame, this also counts a part displaying
// its previous picture or its source without an animation.
func (v *View) PicturesPending() bool { return v.pending && !v.Bounds().Empty() }

// Close stops picture work.
func (v *View) Close() {
	v.pics.close()
	v.pics.source = nil
	v.dropLayouts()
	v.placed = nil
	v.loading, v.pending = false, false
}

func (v *View) palette() *palette {
	key := paletteKey{tokens: v.tokens, version: v.tokens.ColorVersion, nerd: v.tokens.NerdFont(), direction: bidi.Generation(), width: rendering.WidthProfileGeneration()}
	if v.pal == nil || key != v.palKey {
		v.pal = newPalette(v.th, v.tokens)
		if key != v.palKey {
			v.dropLayouts()
		}
		v.palKey = key
	}
	return v.pal
}

func (v *View) dropLayouts() {
	v.measure = rowMeasures{}
	clear(v.layouts)
	v.cached = 0
}

// ready reports whether the view has a document to show.
func (v *View) ready() bool { return v.ed != nil && v.ed.IsOpen() }

// sync brings the tree up to the editor's text. Only the blocks an edit
// touched parse and lay out again.
func (v *View) sync() {
	if !v.ready() {
		return
	}
	rev := v.ed.Revision()
	if v.tree != nil && rev == v.rev {
		return
	}
	v.measure = rowMeasures{}
	next := v.ed.SourceBytes()
	if w, ok := v.window(); ok && v.tree != nil {
		if start, _ := w.Span(); start != v.winStart || len(w.Definitions()) != v.setupCount {
			v.tree = nil
		}
	}
	if v.tree == nil {
		v.src = string(next)
		v.lines.built = false
		v.tree = mdsyntax.NewTree(v.src, v.options())
		v.windowSetup()
		v.layouts = make([]*blockLayout, v.tree.Len()+1)
		v.cached = 0
		v.rev, v.srcBytes = rev, next
		if w, ok := v.window(); ok {
			v.rebased(w)
		}
		return
	}
	start, oldEnd, newEnd := diffBytes(v.srcBytes, next)
	v.rev, v.srcBytes = rev, next
	if start == oldEnd && start == newEnd {
		return
	}
	v.src = string(next)
	v.lines.built = false
	oldLen := v.tree.Len()
	first, end := v.tree.Edit(v.src, start, oldEnd, newEnd)
	if v.setupCount > 0 && v.syntax == Markdown && first == 0 && end == v.tree.Len() {
		v.windowSetup()
	}
	newLen := v.tree.Len()
	if first == 0 && end == newLen {
		v.layouts = make([]*blockLayout, newLen+1)
		v.cached = 0
	} else {
		oldLast := end + oldLen - newLen
		for _, l := range v.layouts[first:oldLast] {
			if l != nil {
				v.cached--
			}
		}
		v.layouts = slices.Replace(v.layouts, first, oldLast, make([]*blockLayout, end-first)...)
		// The block after the edit may own gap lines that changed, and the
		// trailing lines always follow the last block.
		v.forget(end)
		v.forget(newLen)
	}
	v.top.block = min(v.top.block, newLen)
}

func (v *View) forget(i int) {
	if i >= 0 && i < len(v.layouts) && v.layouts[i] != nil {
		v.layouts[i] = nil
		v.cached--
	}
}

// diffBytes finds the one changed range between two texts: old bytes
// [start, oldEnd) became new bytes [start, newEnd).
func diffBytes(old, cur []byte) (start, oldEnd, newEnd int) {
	n := min(len(old), len(cur))
	const chunk = 4096
	for start+chunk <= n && bytes.Equal(old[start:start+chunk], cur[start:start+chunk]) {
		start += chunk
	}
	for start < n && old[start] == cur[start] {
		start++
	}
	oldEnd, newEnd = len(old), len(cur)
	for oldEnd-chunk >= start && newEnd-chunk >= start && bytes.Equal(old[oldEnd-chunk:oldEnd], cur[newEnd-chunk:newEnd]) {
		oldEnd -= chunk
		newEnd -= chunk
	}
	for oldEnd > start && newEnd > start && old[oldEnd-1] == cur[newEnd-1] {
		oldEnd--
		newEnd--
	}
	return start, oldEnd, newEnd
}

// blocks is the number of layout blocks: the top-level blocks and the
// lines after them.
func (v *View) blocks() int { return v.tree.Len() + 1 }

// base is where block i's rows start: the line after the block before it.
func (v *View) base(i int) int {
	if i == 0 {
		return 0
	}
	return lineAfter(v.src, v.tree.End(i-1))
}

// blockEnd is where block i ends.
func (v *View) blockEnd(i int) int {
	if i >= v.tree.Len() {
		return len(v.src)
	}
	return v.tree.End(i)
}

// blockOf returns the block that shows offset.
func (v *View) blockOf(offset int) int {
	return v.tree.Find(offset)
}

// selection returns the editor's selection, or the caret twice.
func (v *View) selection() (lo, hi, caret int) {
	anchor, caret := v.ed.CaretOffsets()
	return min(anchor, caret), max(anchor, caret), caret
}

// keyFor is the layout key of the block at base..end with selection lo..hi.
func (v *View) keyFor(base, end, lo, hi int) layoutKey {
	k := layoutKey{width: v.width, height: v.height, pal: v.palKey, revealLo: -1, revealHi: -1, caretLo: -1, caretHi: -1,
		graphics: v.pics.graphics()}
	if v.syntax == Source {
		k.line, k.gutter = v.lineNumber(base)
	}
	if v.following || v.syntax != Source && !v.editing || lo > end || hi < base {
		return k
	}
	rlo, rhi := lineStart(v.src, lo), lineEnd(v.src, hi)
	if rlo <= end && base <= rhi {
		k.revealLo, k.revealHi = max(rlo, base-1)-base, min(rhi, end+1)-base
	}
	if lo <= end && base <= hi {
		k.caretLo, k.caretHi = max(lo, base-1)-base, min(hi, end+1)-base
	}
	return k
}

// layout returns the rows of block i with the editor's selection.
func (v *View) layout(i int) *blockLayout {
	lo, hi, _ := v.selection()
	l := v.layoutWith(i, lo, hi)
	v.measure.observe(i, v.blocks(), l)
	return l
}

// layoutWith returns the rows of block i as they look with the selection
// lo..hi. The result is cached when it is how the block looks now.
func (v *View) layoutWith(i, lo, hi int) *blockLayout {
	pal := v.palette()
	base, end := v.base(i), v.blockEnd(i)
	var node *mdsyntax.Node
	gap := len(v.src) + 1 - base
	if i < v.tree.Len() {
		gap = v.tree.Start(i) - base
	}
	key := v.keyFor(base, end, lo, hi)
	l := v.layouts[i]
	if l != nil && !l.caretDependent {
		key.revealLo, key.revealHi = l.key.revealLo, l.key.revealHi
	}
	if l != nil && !l.exactCaret && l.key.revealLo == key.revealLo && l.key.revealHi == key.revealHi {
		key.caretLo, key.caretHi = l.key.caretLo, l.key.caretHi
	}
	if l != nil && l.key == key && l.gap == gap && l.end == end-base &&
		l.picturesCurrent(v.pics) {
		return l
	}
	if i < v.tree.Len() {
		node = v.tree.Block(i)
	}
	var progress pictureProgress
	if l != nil {
		progress = l.progress
	}
	c := layoutCtx{src: v.src, graphics: key.graphics, headings: v.headings, scratch: v.scratch, base: base, width: v.width, height: v.height, pal: pal,
		revealLo: -2, revealHi: -2, caretLo: lo, caretHi: hi, typst: v.syntax == Typst,
		source: v.syntax == Source, lexer: v.lexer, line: key.line, gutter: key.gutter}
	c.pics = func(req pictureRequest) pictureResult { return v.pics.measure(req, &progress) }
	if c.typst && node != nil {
		c.preamble = v.windowRules + v.tree.Preamble(i)
		c.numbering = v.tree.Numbering(i)
	}
	if key.revealLo >= 0 {
		c.revealLo, c.revealHi = base+key.revealLo, base+key.revealHi
	}
	if key.caretLo < 0 {
		c.caretLo, c.caretHi = -2, -2
	}
	if node != nil && node.Kind == mdsyntax.List && v.syntax == Markdown && len(node.Children) > 32 {
		if l != nil && l.node == node && l.gap == gap && l.end == end-base && l.reflowList(&c, key) {
			v.scratch = c.scratch
			return l
		}
		c.paragraphs = make([]listParagraph, 0, len(node.Children))
	}
	var rows []row
	if node == nil {
		c.gaps(base, len(v.src)+1, nil, &rows)
	} else {
		c.gaps(base, node.Start, nil, &rows)
		c.block(node, nil, nil, style{fg: pal.fg}, &rows)
	}
	v.scratch = c.scratch
	l = &blockLayout{node: node, gap: gap, end: end - base, key: key, caretDependent: c.caretDependent, exactCaret: c.exactCaret,
		rows: rows, pending: c.pending, waiting: c.waiting, picVersion: v.pics.version}
	if c.pending {
		l.progress = progress
	}
	l.ordered = len(rows) > 32 && orderedStops(rows)
	if l.ordered && !l.exactCaret && l.caretDependent && !l.pending {
		l.paragraphs = c.paragraphs
	}
	lo0, hi0, _ := v.selection()
	if lo == lo0 && hi == hi0 {
		if v.layouts[i] == nil {
			v.cached++
		}
		v.layouts[i] = l
		v.trimCache()
	}
	return l
}

// maxCachedLayouts bounds the blocks that keep their rows.
const maxCachedLayouts = 4096

// trimCache drops the rows of blocks far from the screen.
func (v *View) trimCache() {
	if v.cached <= maxCachedLayouts {
		return
	}
	keep := maxCachedLayouts / 4
	for i := range v.layouts {
		if v.layouts[i] != nil && (i < v.top.block-keep || i > v.top.block+keep) {
			v.layouts[i] = nil
			v.cached--
		}
	}
}

// rows returns block i's rows.
func (v *View) rows(i int) []row { return v.layout(i).rows }

// next moves p one row down; it reports false at the end.
func (v *View) next(p viewPos) (viewPos, bool) {
	p, layout := v.nextLayout(p, v.layout(p.block))
	return p, layout != nil
}

// nextLayout carries the current block through a sequential paint. A tall
// picture, table or wrapped paragraph consults layout once, not per row.
func (v *View) nextLayout(p viewPos, layout *blockLayout) (viewPos, *blockLayout) {
	p.row++
	for p.row >= len(layout.rows) {
		if p.block+1 >= v.blocks() {
			return p, nil
		}
		p = viewPos{block: p.block + 1}
		layout = v.layout(p.block)
	}
	return p, layout
}

// prev moves p one row up; it reports false at the start.
func (v *View) prev(p viewPos) (viewPos, bool) {
	p.row--
	for p.row < 0 {
		if p.block == 0 {
			return viewPos{}, false
		}
		p.block--
		p.row = len(v.rows(p.block)) - 1
	}
	return p, true
}

// normalize puts p on a row that exists.
func (v *View) normalize(p viewPos) viewPos {
	p.block = max(0, min(p.block, v.blocks()-1))
	if p.row >= 0 && p.row < len(v.rows(p.block)) {
		return p
	}
	if q, ok := v.next(viewPos{block: p.block, row: -1}); ok {
		return q
	}
	if q, ok := v.prev(viewPos{block: p.block, row: len(v.rows(p.block))}); ok {
		return q
	}
	return viewPos{}
}

func (p viewPos) before(q viewPos) bool {
	return p.block < q.block || p.block == q.block && p.row < q.row
}

// scroll moves the top of the view n rows, down when n > 0.
func (v *View) scroll(n int) {
	v.CancelLanding()
	p := v.normalize(v.top)
	for ; n > 0; n-- {
		q, ok := v.next(p)
		if !ok {
			break
		}
		p = q
	}
	for ; n < 0; n++ {
		q, ok := v.prev(p)
		if !ok {
			break
		}
		p = q
	}
	v.top = p
	v.clampBottom()
}

// clampBottom keeps the view from scrolling past the end: the last row
// stays at the bottom when there is more text above.
func (v *View) clampBottom() {
	p := v.top
	for range v.height - 1 {
		q, ok := v.next(p)
		if !ok {
			// Fewer than height rows below the top: pull the top up.
			for range v.height - 1 - v.distance(v.top, p) {
				q, ok := v.prev(v.top)
				if !ok {
					break
				}
				v.top = q
			}
			return
		}
		p = q
	}
}

// distance counts the rows from p down to q, at most the view height.
func (v *View) distance(p, q viewPos) int {
	n := 0
	for p.before(q) && n <= v.height {
		next, ok := v.next(p)
		if !ok {
			break
		}
		p = next
		n++
	}
	return n
}

// caretPos finds the row and column of offset.
func (v *View) caretPos(offset int) (viewPos, int) {
	i := v.blockOf(offset)
	rel := int32(offset - v.base(i))
	rows, first := v.layout(i).near(rel)
	ri, col := caretIn(rows, rel)
	return viewPos{block: i, row: first + ri}, col
}

// EndEdit returns to the rendered reading view. It never undoes or saves
// the shared editor's changes. A second Escape can follow the usual Back path.
func (v *View) EndEdit() bool {
	if v.syntax == Source || !v.ready() || !v.editing || v.following {
		return false
	}
	v.editing = false
	v.goal = -1
	v.pointer = pointerState{}
	v.top = v.normalize(v.top)
	v.reveal()
	return true
}

// anchorCaret holds the hit glyph on its original screen row when a block
// opens or closes above it. Walk at most one viewport, never the document.
func (v *View) anchorCaret(y int) {
	_, _, at := v.selection()
	p, _ := v.caretPos(at)
	if rows := v.rows(p.block); p.row >= len(rows) {
		return
	} else if rows[p.row].heading != nil {
		y = min(y, v.height-2)
	}
	for range y {
		prev, ok := v.prev(p)
		if !ok {
			break
		}
		p = prev
	}
	v.top = p
	// Do not introduce a scroll offset when the whole document fits.
	v.clampBottom()
	v.keepWindow()
}

// reveal scrolls so the caret is in view.
func (v *View) reveal() {
	_, _, caret := v.selection()
	p, _ := v.caretPos(caret)
	if p.before(v.top) {
		v.top = p
		return
	}
	available := v.height
	if rows := v.rows(p.block); p.row < len(rows) && rows[p.row].heading != nil {
		available-- // keep both halves of a scaled glyph on screen
	}
	if v.distance(v.top, p) < available {
		return
	}
	top := p
	for range available - 1 {
		q, ok := v.prev(top)
		if !ok {
			break
		}
		top = q
	}
	v.top = top
}

// prepare brings the view up to date before it paints or handles input.
func (v *View) prepare() {
	if !v.ready() {
		return
	}
	v.palette()
	_, _, caret := v.selection()
	if !v.following && v.tree != nil && (v.rev != v.ed.Revision() || v.caret >= 0 && v.winStart+int64(caret) != v.caret) {
		v.editing = true
	}
	v.sync()
	_, _, caret = v.selection() // rebasing may have moved the caret
	v.top = v.normalize(v.top)
	if v.centerPending {
		if w, ok := v.window(); ok && !w.Loading() {
			v.centerPending, v.forceReveal = false, false
			v.caret = v.winStart + int64(caret)
			v.anchorCaret(v.height / 2)
			return
		}
	}
	if abs := v.winStart + int64(caret); abs != v.caret || v.forceReveal {
		v.forceReveal = false
		v.blink.MarkActivity()
		v.caret = abs
		v.reveal()
	}
	v.keepWindow()
}

// Children returns nil: the view paints its own rows.
func (v *View) Children() []ui.Component { return nil }

// Measure takes all the room it is given.
func (v *View) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout sets the text width and brings the view up to date. A phone puts
// the text on its margins; the scrollbar sits in the right one.
func (v *View) Layout(ctx ui.LayoutContext, r ui.Rect) {
	v.SetBounds(r)
	pad, inner := ui.ContentInset(r.W-ui.ScrollbarWidth, v.tokens.PadLR())
	if inner < 24 {
		pad = 0
	}
	w := max(1, r.W-2*pad-ui.ScrollbarWidth)
	v.phone = ctx.Phone() && r.W > 4*ui.PhoneMargin
	if v.phone {
		pad = ui.PhoneMargin
		w = r.W - 2*pad
	}
	placed := v.resize(w, max(1, r.H)) || v.ready() && v.tree != nil && v.place.Holds(v.reading())
	v.pad = pad
	v.prepare()
	if placed && v.ready() && v.tree != nil {
		v.place.Settle(v.reading())
	}
}

// reading is where the view stands in the text.
func (v *View) reading() ui.Reading {
	_, _, caret := v.selection()
	return ui.Reading{Top: v.top.block, Row: v.top.row, Left: int(v.winStart) + v.TopOffset(), Caret: [2]int{int(v.winStart) + caret, 0}, Revision: v.rev}
}

// resize gives the view a new size. The same text stays at the top, and a
// caret that was in view stays in view.
func (v *View) resize(w, h int) bool {
	if w == v.width && h == v.height {
		return false
	}
	if v.width <= 0 || !v.ready() || v.tree == nil || v.rev != v.ed.Revision() || v.forceReveal {
		v.width, v.height = w, h
		v.dropLayouts()
		v.RevealCaret()
		return false
	}
	_, paged := v.window()
	end := paged && v.atFileEnd
	home, reveal, same := v.place.Resize(v.reading(), v.caretVisible, v.width, v.height, w, h)
	v.width, v.height = w, h
	v.dropLayouts()
	switch {
	case end:
		v.top, _ = v.caretPos(len(v.src))
	case same:
		v.top = viewPos{block: home.Top, row: home.Row}
	default:
		v.top, _ = v.caretPos(min(max(0, home.Left-int(v.winStart)), len(v.src)))
	}
	v.clampBottom()
	v.forceReveal = reveal
	return true
}

// AcceptsText marks the view as a text target for touch and keyboard focus.
func (v *View) AcceptsText() bool { return v.ready() && !v.ed.ReadOnly() }

// HasActiveSelection lets the host offer copy help without reading the text.
func (v *View) HasActiveSelection() bool {
	if !v.ready() {
		return false
	}
	if w, ok := v.window(); ok {
		a, c := w.Caret()
		return a != c
	}
	a, c := v.ed.CaretOffsets()
	return a != c
}

// Semantics names the view as an editable document.
func (v *View) Semantics() ui.Semantics {
	label := "Markdown document"
	switch v.syntax {
	case Typst:
		label = "Typst document"
	case Source:
		label = "Source text"
	}
	return ui.Semantics{Role: ui.RoleTextInput, Label: label}
}

// Paint draws the visible rows, the selection, the caret and the
// scrollbar.
func (v *View) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	v.loading, v.pending, v.caretVisible, v.frame = false, false, false, ctx.Frame
	clear(v.placed)
	v.placed = v.placed[:0]
	defer v.pics.finishFrame()
	b := v.Bounds()
	if b.Empty() || buf == nil {
		return
	}
	pal := v.palette()
	ui.FillRect(buf, ox, oy, b, cell.BlankCell(pal.bg))
	if !v.ready() {
		return
	}
	v.prepare()
	v.graphics = ctx.Images
	v.shownMatch = nil
	if ed, ok := v.ed.(textsource.Searched); ok {
		v.shownMatch = ed.ShownMatches()
	}
	lo, hi, caret := v.selection()
	x0, y0 := ox+b.X+v.pad, oy+b.Y
	atEnd := false
	p := v.top
	caretX, caretY := -1, -1
	var caretRow *row
	cp, ccol := v.caretPos(caret)
	layout := v.layout(p.block)
	for y := 0; y < v.height; y++ {
		rows := layout.rows
		v.pending = v.pending || layout.pending
		if p.row >= len(rows) {
			break
		}
		r := &rows[p.row]
		base := int32(v.base(p.block))
		v.paintRow(buf, x0, y0+y, r, base, int32(lo), int32(hi))
		if p == cp {
			v.caretVisible = !v.following && (v.syntax == Source || v.editing)
			v.paintedTop, v.paintedCaret, v.paintedY = v.top, caret, y
			column := r.visualCol(ccol)
			caretRow = r
			if r.rtl && ccol == v.width && r.lineEnd {
				column = -1
			}
			caretX, caretY = x0+max(-v.pad, min(column, v.width+v.pad-1)), y0+y
		}
		p, layout = v.nextLayout(p, layout)
		if layout == nil {
			atEnd = true
			break
		}
	}
	if ctx.Caret() && v.caretVisible && lo == hi && caretY >= 0 && caretX >= ox+b.X && caretX < x0+v.width+v.pad && v.blink.Visible(ctx.Frame) {
		if caretY+1 >= y0+v.height || !v.paintRasterCursor(buf, caretX, caretY, caretRow, ccol) {
			ui.PaintBlockCursor(buf, caretX, caretY, pal.cursor, pal.bg)
		}
	}
	v.atFileEnd = atEnd && v.winStart+int64(len(v.src)) == v.docLen()
	v.paintScrollbar(buf, ox+b.X+b.W-1, y0, atEnd)
}

// matchFill is the fill of a cell that shows part of a search match.
func (v *View) matchFill(base int32, c *vcell) (cell.Color, bool) {
	if v.shownMatch == nil || c.src < 0 || c.end <= c.src {
		return cell.NoColor, false
	}
	found, current := v.shownMatch(int(base+c.src), int(base+c.end))
	if !found {
		return cell.NoColor, false
	}
	return v.tokens.FindMatchFill(current), true
}

// paintRow paints one row at x, y.
func (v *View) paintRow(buf *surface.CellBuffer, x, y int, r *row, base, lo, hi int32) {
	pal := v.pal
	if h := r.heading; h != nil {
		if h.size != 0 {
			v.paintSizedText(buf, x, y, r, base, lo, hi)
			return
		}
		if pic := h.pic.Visible(); v.graphics.Native(pic) {
			v.paintHeading(buf, x, y, r, pic, base, lo, hi)
			return
		}
		if h.lower {
			return
		}
	}
	leading := 0
	if r.filled {
		leading = r.leading()
		ui.FillRect(buf, 0, 0, ui.Rect{X: x + leading, Y: y, W: v.width - leading, H: 1}, cell.BlankCell(r.fill))
	}
	col := 0
	for i := range r.cells {
		c := &r.cells[i]
		w := int(c.width)
		if w == 0 {
			continue
		}
		if col+w > v.width {
			break
		}
		bg := c.bg
		if bg.IsDefault() && r.filled && col >= leading {
			bg = r.fill
		}
		if bg.IsDefault() {
			bg = pal.bg
		}
		selected := lo < hi && c.src >= 0 && c.end > c.src && base+c.src < hi && base+c.end > lo
		fg := c.fg
		if fg.IsDefault() {
			fg = pal.fg
		}
		// Find selects its match, so the fill of a match comes first.
		if match, found := v.matchFill(base, c); found {
			fg, bg = cell.ContrastInk(match), match
		} else if selected {
			fg, bg = pal.selFg, pal.selBg
		}
		if c.loading {
			v.paintTide(buf, x+col, y, w, bg)
			col += w
			continue
		}
		if c.pic != nil {
			pic := c.pic.Visible()
			native := v.graphics.Native(pic)
			pic.PaintRow(buf, x+col, y, int(c.picRow), w, native, bg)
			if native && (len(v.placed) == 0 || v.placed[len(v.placed)-1] != pic) {
				v.placed = append(v.placed, pic)
			}
			col += w
			continue
		}
		out := cell.NewClusterCell(c.text, w, fg, bg, c.attr)
		if c.link != "" {
			out.Link = v.cellLink(c.link)
		}
		buf.Set(x+col, y, out)
		col += w
	}
	for _, s := range r.segs {
		buf.ApplyLine(x+s.col, y, s.line)
	}
}

// leading is the width of the row's prefix before a fill starts.
func (r *row) leading() int {
	w := 0
	for i := range r.cells {
		if r.cells[i].bg != cell.NoColor && !r.cells[i].bg.IsDefault() {
			return w
		}
		w += int(r.cells[i].width)
	}
	return 0
}

// cellLink resolves a link destination for painting.
func (v *View) cellLink(dest string) *cell.Link {
	if l, ok := v.cellLinks[dest]; ok {
		return l
	}
	if v.cellLinks == nil || len(v.cellLinks) > 1024 {
		v.cellLinks = map[string]*cell.Link{}
	}
	l := cell.NewLink(rendering.ResolveMarkdownLink(dest, v.links), "")
	v.cellLinks[dest] = l
	return l
}

// AppendImagePlacements appends the native pictures painted last.
func (v *View) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	return placements(out, v.graphics, v.placed)
}

var _ ui.ImagePlacer = (*View)(nil)

// TopOffset returns the source offset that the top row shows.
func (v *View) TopOffset() int {
	if !v.ready() || v.tree == nil || v.height <= 0 {
		return 0
	}
	p := v.normalize(v.top)
	base := v.base(p.block)
	if p.row == 0 {
		// The first row owns the hidden prefix as well as the first glyph.
		return base
	}
	if rows := v.rows(p.block); p.row < len(rows) && rows[p.row].stops {
		return base + int(rows[p.row].start)
	}
	return base
}

// VisibleOffsets is the part of the text that the view shows.
func (v *View) VisibleOffsets() (first, last int) {
	first = v.TopOffset()
	if !v.ready() || v.tree == nil || v.height <= 0 {
		return first, first
	}
	p := v.normalize(v.top)
	for range v.height - 1 {
		next, ok := v.next(p)
		if !ok {
			return first, len(v.src)
		}
		p = next
	}
	if rows := v.rows(p.block); p.row < len(rows) && rows[p.row].stops {
		return first, v.base(p.block) + int(rows[p.row].start)
	}
	return first, v.blockEnd(p.block)
}

// ScrollToOffset puts the row that shows offset at the top, as far as the
// end of the document allows. The caret does not move.
func (v *View) ScrollToOffset(offset int) {
	if !v.ready() || v.height <= 0 {
		return
	}
	v.palette()
	v.sync()
	_, _, caret := v.selection()
	v.caret = v.winStart + int64(caret)
	v.top, _ = v.caretPos(max(0, min(offset, len(v.src))))
	v.clampBottom()
}
