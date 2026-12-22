package largeview

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/text/fileindex"
	"crude/tui/cell"
	"crude/tui/largetext"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/textsource"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/usertext"
	"crude/workspace/fileio"
)

// Files reads and saves the file on the core host.
type Files interface {
	largetext.Reader
	largetext.Writer
}

// Msg is the result of a worker of a screen.
type Msg struct {
	ID    ui.ComponentID
	owner *Screen
	gen   uint64

	page    int64
	data    []byte
	version string
	err     error
	isPage  bool

	reloadDue bool
	reload    *coreprotocol.FileRange
	staged    *largetext.Doc
	pumpOnly  bool
	search    *searchRun
	percent   int

	progress *largetext.Progress
	save     *largetext.Save
	saved    coreprotocol.FileSpliceResult
}

// SavedAction is the action of a save that ended; its payload is the
// error or nil.
const SavedAction = "largeview.saved"

// GoToAction opens the shell's shared line prompt for this screen.
const GoToAction = "largeview.goto"

// CompareAction opens a read-only comparison of this part and the disk.
const CompareAction = "largeview.compare"

// Screen is the view of one large file.
type Screen struct {
	ui.Base
	th      *theme.Theme
	tokens  *ui.TokenSet
	live    *markdownlive.View
	strip   panelchrome.ViewerStrip
	doc     *largetext.Doc
	files   Files
	deliver func(tea.Msg)

	ctx       context.Context
	cancel    context.CancelFunc
	stopIndex context.CancelFunc
	gen       uint64

	scanned     int64
	indexDone   bool
	indexFailed bool
	notice      string
	noticeErr   bool

	pumpQueued               bool
	refreshing, refreshAgain bool
	nextCheck                time.Time
	conflict                 string

	search   *searchRun
	finding  bool
	tools    []*panelchrome.ViewerButton
	query    string
	findNote string
}

// New returns the screen of a file from its first page. syntax is how the
// file reads; lexer names the chroma lexer that colors source code.
func New(th *theme.Theme, id ui.ComponentID, files Files, first coreprotocol.FileRange, external bool, syntax fileindex.Syntax, lexer string, deliver func(tea.Msg)) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Screen{Base: ui.NewBase(id), th: th, tokens: ui.NewTokenSet(th), files: files, deliver: deliver, ctx: ctx, cancel: cancel}
	s.live = markdownlive.New(th, id+"/live", deliver)
	s.live.SetSyntax(liveSyntax(syntax), lexer)
	s.bind(largetext.Open(first, external, syntax))
	for _, spec := range [][5]string{
		{"find", "Find", "Ctrl+F", "\uf002", "/"},
		{"goto", "Go to line", "Ctrl+G", "\uf0cb", "#"},
		{"compare", "Compare this section with disk", "Ctrl+Shift+D", "\uf440", "D"},
		{"next", "Next match", "Enter", "\uf078", "↓"},
		{"previous", "Previous match", ui.FormatShortcut(ui.PreviousMatchChord), "\uf077", "↑"},
		{"done", "Close Find", "Esc", "\uf00d", "×"},
	} {
		s.tools = append(s.tools, panelchrome.NewViewerButton(ui.NewID(id, spec[0]), s.ID(), "largeview."+spec[0], spec[1], spec[2], spec[3], spec[4]))
	}
	s.startIndex(0)
	s.pump()
	return s
}

func (s *Screen) bind(d *largetext.Doc) {
	s.doc = d
	s.doc.SetNotify(func() {
		// Pages wanted during a paint are read after it.
		if !s.pumpQueued {
			s.pumpQueued = true
			id, gen := s.ID(), s.gen
			go s.send(Msg{ID: id, gen: gen, pumpOnly: true})
		}
	})
	s.live.BindText(s.doc)
}

// Doc is the document.
func (s *Screen) Doc() *largetext.Doc { return s.doc }

// Live is the live view.
func (s *Screen) Live() *markdownlive.View { return s.live }

// Dirty reports unsaved changes.
func (s *Screen) Dirty() bool { return s.doc.Dirty() }

// Close stops the workers.
func (s *Screen) Close() {
	s.cancel()
	s.live.Close()
}

// SetTokens replaces the theme tokens.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	if tokens != nil {
		s.tokens = tokens
		s.live.SetTokens(tokens)
	}
}

// SetTheme replaces the theme.
func (s *Screen) SetTheme(th *theme.Theme) {
	if th != nil {
		s.th = th
		s.live.SetTheme(th)
		s.tokens = ui.NewTokenSet(th)
	}
}

func (s *Screen) send(msg Msg) {
	if s.deliver != nil && s.ctx.Err() == nil {
		msg.owner = s
		s.deliver(msg)
	}
}

// startIndex reads the file from the start to find where parts can begin.
func (s *Screen) startIndex(delay time.Duration) {
	s.stopFind()
	s.gen++
	s.pumpQueued = false
	gen, id, d := s.gen, s.ID(), s.doc
	s.scanned, s.indexDone, s.indexFailed = 0, false, false
	path, external, version := d.Path(), d.External(), d.Version()
	if s.stopIndex != nil {
		s.stopIndex()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.stopIndex = cancel
	syntax, resume := d.Syntax(), d.Continuation()
	go func() {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		resume.Index(ctx, s.files, path, external, version, syntax, func(p largetext.Progress) { s.send(Msg{ID: id, gen: gen, version: version, progress: &p}) })
	}()
}

// pump reads the pages that the document asked for.
func (s *Screen) pump() {
	reqs := s.doc.Requests()
	if len(reqs) == 0 {
		return
	}
	gen, id, d, ctx := s.gen, s.ID(), s.doc, s.ctx
	path, external, version := d.Path(), d.External(), d.Version()
	go func() {
		for _, off := range reqs {
			got, err := s.files.ReadFileRange(ctx, coreprotocol.FileRangeRequest{Path: path, External: external, Offset: off, Limit: largetext.PageSize, Version: version})
			if ctx.Err() != nil {
				return
			}
			if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok && fault.Code == coreprotocol.FaultFileChanged {
				err = largetext.ErrChanged
			}
			s.send(Msg{ID: id, gen: gen, page: off, data: got.Data, version: got.Version, err: err, isPage: true})
		}
	}()
}

// Apply takes a worker's result. It reports whether the screen should
// paint again.
func (s *Screen) Apply(msg Msg) (bool, *ui.Action) {
	if msg.owner != s || msg.ID != s.ID() || s.ctx.Err() != nil {
		return false, nil
	}
	switch {
	case msg.save != nil:
		err := s.doc.Saved(msg.save, msg.saved, msg.err)
		if err != nil {
			if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok && fault.Code == coreprotocol.FaultFileChanged {
				err = largetext.ErrChanged
			}
			s.setNotice(usertext.Join("Could not save the file", usertext.ReasonOr(err, "Try again")), true)
		} else {
			s.conflict = ""
			s.setNotice("Saved", false)
			s.startIndex(0)
		}
		s.pump()
		return true, &ui.Action{ID: SavedAction, Payload: err}
	case msg.reloadDue:
		s.refreshAgain = false
		if msg.gen != s.gen || s.doc.Saving() {
			s.refreshing = false
		} else {
			s.probeDisk()
		}
		return false, nil
	case msg.reload != nil:
		return s.applyReload(msg), nil
	case msg.gen != s.gen:
		return false, nil
	case msg.search != nil:
		return s.applyFind(msg), nil
	case msg.pumpOnly:
		s.pumpQueued = false
		wasLoading := s.doc.Loading()
		s.advanceSeek()
		search := s.finding && s.findNote == "Searching…"
		if search {
			s.findStatus(s.doc.FindStep())
		}
		s.pump()
		return wasLoading && !s.doc.Loading() || search && s.findNote != "Searching…", nil
	case msg.progress != nil:
		p := msg.progress
		s.doc.AddIndex(msg.version, *p)
		s.advanceSeek()
		s.pump()
		s.scanned = p.Scanned
		s.indexDone = p.Done
		if p.Err != nil {
			if fileChanged(p.Err) {
				s.Refresh()
				return true, nil
			}
			s.indexFailed = true
			s.setNotice(usertext.Join("Could not index the file", usertext.ReasonOr(p.Err, "Open the file again")), true)
		}
		return true, nil
	case msg.isPage:
		if fileChanged(msg.err) && !s.Dirty() {
			s.Refresh()
			return true, nil
		}
		s.doc.ApplyPage(msg.page, msg.data, msg.version, msg.err)
		s.advanceSeek()
		if s.finding && s.findNote == "Searching…" && msg.err == nil {
			s.findStatus(s.doc.FindStep())
		}
		s.pump()
		return true, nil
	}
	return false, nil
}

// Place returns a clean file's last viewport, never an edited offset on disk.
func (s *Screen) Place() textsource.Place {
	if s.doc.Dirty() {
		return textsource.Place{}
	}
	_, at := s.doc.Caret()
	return textsource.Place{Length: s.doc.Len(), Prefix: s.doc.Prefix(), Version: s.doc.Version(), Top: s.live.WindowTop(), Caret: at}
}

// Restore keeps an offset for the same version or a longer file with the same prefix.
func (s *Screen) Restore(p textsource.Place) {
	grew := p.Length > 0 && p.Length < s.doc.Len() && p.Prefix != "" && p.Prefix == s.doc.Prefix()
	if p.Version == "" || !fileio.SameChangeVersion(p.Version, s.doc.Version()) && !grew || s.doc.Dirty() || p.Top < 0 || p.Caret < 0 || max(p.Top, p.Caret) > s.doc.Len() {
		return
	}
	if grew && p.Top == p.Length {
		p.Top, p.Caret = s.doc.Len(), s.doc.Len()
	}
	s.live.RestoreWindow(p.Top, p.Caret)
	s.pump()
}

// GoToLine lands on a zero-based source position, including in rendered text.
func (s *Screen) GoToLine(line, column int64) error {
	if s.indexFailed {
		return usertext.InputError("Cannot read the line numbers. Enter a percentage instead.")
	}
	s.live.CancelLanding()
	s.finding = false
	s.stopFind()
	s.setNotice("", false)
	if err := s.doc.SeekLine(line, column); err != nil {
		return err
	}
	s.live.CenterLanding()
	s.pump()
	return nil
}

func (s *Screen) advanceSeek() {
	if err := s.doc.AdvanceSeek(); err != nil {
		s.setNotice(err.Error(), true)
	}
}

// GoToPercent navigates without waiting for a line count or an index.
func (s *Screen) GoToPercent(percent int) {
	s.live.CancelLanding()
	s.finding = false
	s.stopFind()
	n := s.doc.Len()
	p := int64(min(100, max(0, percent)))
	s.doc.Jump(n/100*p + n%100*p/100)
	s.live.CenterLanding()
	s.pump()
}

// Save starts a save. It reports false when nothing needs saving.
func (s *Screen) Save() bool {
	if !s.doc.Dirty() {
		return false
	}
	save, err := s.doc.StartSave()
	if err != nil {
		s.setNotice(usertext.Join("Could not save the file", usertext.ReasonOr(err, "Try again")), true)
		return true
	}
	id, ctx := s.ID(), s.ctx
	s.setNotice("Saving…", false)
	go func() {
		// A save copies the whole file, so it gets more time than a call.
		ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		res, err := save.Write(ctx, s.files)
		s.send(Msg{ID: id, save: save, saved: res, err: err})
	}()
	return true
}

func (s *Screen) setNotice(text string, isErr bool) { s.notice, s.noticeErr = text, isErr }

// Children returns the format controls and the editable document.
func (s *Screen) Children() []ui.Component {
	return append(slices.Clip(s.strip.Children()), s.live)
}

// HandleAction applies a Markdown edit to the current document window.
func (s *Screen) HandleAction(ctx ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case "largeview.find":
		return s.key(ctx, tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	case GoToAction, CompareAction:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: action.ID, Payload: s.ID()}}
	case "largeview.next":
		return s.findKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	case "largeview.previous":
		return s.findKey(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	case "largeview.done":
		return s.findKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	}
	result := s.live.FormatAction(action)
	if result.Handled {
		s.pump()
	}
	return result
}

// Measure takes all the room it is given.
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout gives the view all rows but the status row.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	// A child rect is relative to this screen.
	tools := s.tools[:3]
	if s.finding {
		tools = s.tools[3:]
		s.syncFindTools()
	}
	var format []panelchrome.ViewerTool
	if !s.finding {
		format = s.live.FormatButtons()
	}
	actions := make([]panelchrome.ViewerTool, 0, len(tools)+len(format))
	for _, b := range tools {
		b.SetTokens(s.tokens)
		actions = append(actions, b)
	}
	actions = append(actions, format...)
	body := s.strip.Layout(ctx, s.ID(), s.tokens, ui.Rect{W: r.W, H: max(0, r.H-1)}, actions)
	s.live.Layout(ctx, body)
}

// Paint draws the status row; the view paints itself.
func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := s.Bounds()
	if r.H <= 0 {
		return
	}
	bg := s.tokens.Color(ui.ColorSubPaneBg)
	y := r.H - 1
	ui.FillRect(buf, ox, oy, ui.Rect{X: r.X, Y: r.Y + y, W: r.W, H: 1}, cell.BlankCell(bg))
	pad, inner := ui.ContentInset(r.W, s.tokens.PadLR())
	left, right := s.statusText()
	muted, fg := s.tokens.Color(ui.ColorMuted), s.tokens.Color(ui.ColorFg)
	rightFg := muted
	if s.noticeErr || s.doc.Err() != nil {
		rightFg = s.tokens.Color(ui.ColorError)
	} else if s.doc.Dirty() {
		rightFg = s.tokens.Color(ui.ColorWarning)
	}
	rw := min(rendering.VisibleWidth(right), inner)
	right = rendering.TruncateVisual(right, rw, "…")
	leftW := max(0, inner-rw-2)
	leftFg := muted
	if s.finding {
		leftFg = fg
	}
	buf.WriteString(ox+r.X+pad, oy+r.Y+y, rendering.TruncateVisual(left, leftW, "…"), leftFg, bg, 0)
	buf.WriteString(ox+r.X+pad+inner-rendering.VisibleWidth(right), oy+r.Y+y, right, rightFg, bg, 0)
}

// statusText is the text of the status row: where the view is and what
// runs on the left, and the state of the file on the right.
func (s *Screen) statusText() (string, string) {
	d := s.doc
	var right string
	switch {
	case s.conflict != "" && d.Dirty():
		right = "File changed on disk. Compare this section."
	case d.Err() != nil:
		right = usertext.ReasonOr(d.Err(), "The file cannot be read")
	case d.Saving():
		right = "Saving…"
	case s.noticeErr:
		right = s.notice
	case d.Dirty():
		right = "● Unsaved"
	case s.notice != "":
		right = s.notice
	}
	if s.finding {
		left := "Find: " + s.query + "▏"
		if s.findNote != "" {
			left += "  " + s.findNote
		}
		return left, right
	}
	parts := []string{filepath.Base(d.Path()), rendering.FormatBytes(d.Len())}
	if total := d.Len(); total > 0 {
		parts = append(parts, fmt.Sprintf("%d%%", min(100, int(float64(s.live.WindowTop())/float64(total)*100))))
	}
	switch {
	case !s.indexDone && d.SeekingLine():
		parts = append(parts, fmt.Sprintf("Locating line · %d%%", int(float64(s.scanned)*100/float64(max(1, d.Len())))))
	case d.Loading():
		parts = append(parts, "Reading…")
	case !s.indexDone && d.Len() > 0:
		parts = append(parts, fmt.Sprintf("Indexing %d%%", min(99, s.scanned*100/max(1, d.Len()))))
	}
	return strings.Join(parts, " · "), right
}

// FocusID keeps the caret in the focused document except during Find.
// Keys bubble to Screen, which owns the file and search commands.
func (s *Screen) FocusID() ui.ComponentID {
	if s.finding {
		return s.ID()
	}
	return s.live.ID()
}

// AcceptsText lets a phone open its keyboard for the find row.
func (s *Screen) AcceptsText() bool { return s.finding }

// PasteActive prevents a late clipboard response from changing a closed file.
func (s *Screen) PasteActive() bool { return s.ctx.Err() == nil && (s.finding || !s.doc.ReadOnly()) }

// PasteText handles both clipboard and bracketed pastes through the same owner.
func (s *Screen) PasteText(text string) {
	if s.finding {
		s.stopFind()
		s.query += strings.ReplaceAll(ui.PastedLineBreaks(text), "\n", " ")
		s.syncFindTools()
		return
	}
	s.edit(s.doc.Type(text))
	s.pump()
}

// Semantics names the view for assistive tools.
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: syntaxLabel(s.doc.Syntax()) + filepath.Base(s.doc.Path())}
}

// Handle takes keys and pastes; the view takes the pointer.
func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	paint := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft && ctx.LocalY == s.Bounds().H-1 && !s.finding {
		paint.Action = &ui.Action{ID: GoToAction, Payload: s.ID()}
		return paint
	}
	switch evt.Kind {
	case ui.EventKey:
		res := s.key(ctx, evt.Key)
		if res.Handled {
			s.pump()
		}
		return res
	case ui.EventCustom:
		if p, ok := evt.Custom.(tea.PasteMsg); ok {
			s.PasteText(p.Content)
			return paint
		}
	default:
		ctx.LocalX -= s.live.Bounds().X
		ctx.LocalY -= s.live.Bounds().Y
		res := s.live.Handle(ctx, evt)
		s.pump()
		return res
	}
	return ui.EventResult{}
}

// edit shows why an edit could not be made.
func (s *Screen) edit(err error) {
	if err != nil {
		s.setNotice(usertext.ReasonOr(err, "The text cannot change now"), true)
		return
	}
	if s.notice != "" && !s.doc.Saving() {
		s.setNotice("", false)
	}
}

func (s *Screen) key(ctx ui.EventContext, k tea.KeyPressMsg) ui.EventResult {
	paint := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	k = ui.EditorClipboardKey(k)
	if ui.IsPasteChord(k) {
		paint.Action = &ui.Action{ID: ui.ActionTextPaste, Payload: ui.ClipboardPasteTarget(s)}
		return paint
	}
	if s.finding {
		return s.findKey(k)
	}
	d := s.doc
	switch k.String() {
	case "ctrl+shift+d":
		paint.Action = &ui.Action{ID: CompareAction, Payload: s.ID()}
		return paint
	case "ctrl+g":
		paint.Action = &ui.Action{ID: GoToAction, Payload: s.ID()}
		return paint
	case "ctrl+s":
		s.Save()
		return paint
	case "ctrl+f":
		s.live.CancelLanding()
		s.finding, s.findNote = true, ""
		paint.Invalidate = ui.InvalidateLayout
		if sel, ok := d.Selection(); ok && sel != "" && !strings.Contains(sel, "\n") && len(sel) < 200 {
			s.query = sel
		}
		return paint
	case "ctrl+z":
		d.Undo()
		return paint
	case "ctrl+y", "ctrl+shift+z":
		d.Redo()
		return paint
	case "ctrl+a":
		d.SelectAll()
		return paint
	case "ctrl+c", "ctrl+x", "ctrl+insert", "shift+delete":
		text, ok := d.Selection()
		if !d.HasSelection() {
			return paint
		}
		if !ok {
			a, c := d.Caret()
			if max(a, c)-min(a, c) > largetext.MaxCopy {
				s.setNotice("Select up to 64 MiB to copy.", true)
			} else {
				s.setNotice("Reading the selection. Copy it again when ready.", false)
			}
			return paint
		}
		if k.String() == "ctrl+x" || k.String() == "shift+delete" {
			s.edit(d.Type(""))
		}
		paint.Cmd = ctx.CopyText(text)
		return paint
	case "backspace", "delete":
		if handled, cmd := s.live.HandleKey(k); handled {
			paint.Cmd = cmd
			return paint
		}
		if k.Code == tea.KeyDelete {
			s.edit(d.DeleteForward())
		} else {
			s.edit(d.DeleteBack())
		}
		return paint
	case "esc":
		if d.Loading() {
			s.live.CancelLanding()
			return paint
		}
		if d.HasSelection() {
			_, c := d.Caret()
			d.JumpSelect(c, c)
			return paint
		}
		if s.live.EndEdit() {
			return paint
		}
		return ui.EventResult{}
	}
	if handled, cmd := s.live.HandleKey(k); handled {
		paint.Cmd = cmd
		return paint
	}
	switch {
	case k.String() == "enter":
		s.edit(d.Type("\n"))
		return paint
	case k.String() == "tab":
		s.edit(d.Type("\t"))
		return paint
	case k.Text != "" && k.Mod&^tea.ModShift == 0:
		s.edit(d.Type(k.Text))
		return paint
	}
	return ui.EventResult{}
}

func (s *Screen) syncFindTools() {
	s.tools[3].SetDisabled(s.query == "")
	s.tools[4].SetDisabled(s.query == "")
}

// findKey edits the query of the find row and searches.
func (s *Screen) findKey(k tea.KeyPressMsg) ui.EventResult {
	defer s.syncFindTools()
	paint := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	switch k.String() {
	case "esc":
		s.finding, s.findNote = false, ""
		paint.Invalidate = ui.InvalidateLayout
		s.stopFind()
	case "enter", "f3":
		s.find(true)
	case "shift+enter", "shift+f3":
		s.find(false)
	case "backspace":
		s.stopFind()
		if r := []rune(s.query); len(r) > 0 {
			s.query = string(r[:len(r)-1])
		}
		s.findNote = ""
	case "ctrl+f":
	default:
		if k.Text == "" || k.Mod&^tea.ModShift != 0 {
			return paint
		}
		s.stopFind()
		s.query += k.Text
		s.findNote = ""
	}
	return paint
}

func (s *Screen) findStatus(st largetext.FindStatus) {
	switch st {
	case largetext.FindRunning:
		s.findNote = "Searching…"
	case largetext.FindFound:
		s.findNote = ""
	case largetext.FindMissing:
		s.findNote = "No match"
	default:
		s.findNote = ""
	}
}

// HelpSegments are the footer hints of a focused large file.
func HelpSegments() []ui.HintSegment {
	return []ui.HintSegment{ui.ChordSeg("Ctrl+S", "save"), ui.ChordSeg("Ctrl+F", "find"), ui.ActionSeg("edit.gotoLine"), ui.ChordSeg("Ctrl+Z", "undo"),
		ui.ChordSeg("Ctrl+Home/End", "start/end")}
}

// liveSyntax is how the live view shows a file of syntax.
func liveSyntax(syntax fileindex.Syntax) markdownlive.Syntax {
	switch syntax {
	case largetext.Markdown:
		return markdownlive.Markdown
	case largetext.Typst:
		return markdownlive.Typst
	}
	return markdownlive.Source
}

// syntaxLabel starts the screen's name for assistive technology.
func syntaxLabel(syntax fileindex.Syntax) string {
	switch syntax {
	case largetext.Markdown:
		return "Large Markdown file "
	case largetext.Typst:
		return "Large Typst file "
	}
	return "Large file "
}
