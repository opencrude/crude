// Package largeview shows and edits a text file that is too large for the
// editor: the live view over a document that reads the file a part at a
// time (see largetext). Markdown and Typst show rendered and edit in
// place; other text shows as source code with line numbers. Reads, the index and saves run on
// worker goroutines and come back as messages that the owner passes to
// Apply on the UI goroutine.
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
	"crude/tui/cell"
	"crude/tui/largetext"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/usertext"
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

	pumpOnly bool

	progress *largetext.Progress
	save     *largetext.Save
	saved    coreprotocol.FileSpliceResult
}

// SavedAction is the action of a save that ended; its payload is the
// error or nil.
const SavedAction = "largeview.saved"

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

	scanned   int64
	indexDone bool
	notice    string
	noticeErr bool

	pumpQueued bool

	finding  bool
	query    string
	findNote string
}

// New returns the screen of a file from its first page. syntax is how the
// file reads; lexer names the chroma lexer that colors source code.
func New(th *theme.Theme, id ui.ComponentID, files Files, first coreprotocol.FileRange, external bool, syntax largetext.Syntax, lexer string, deliver func(tea.Msg)) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Screen{Base: ui.NewBase(id), th: th, tokens: ui.NewTokenSet(th), files: files, deliver: deliver, ctx: ctx, cancel: cancel}
	s.live = markdownlive.New(th, id+"/live", deliver)
	s.live.SetSyntax(liveSyntax(syntax), lexer)
	s.doc = largetext.Open(first, external, syntax)
	s.doc.SetNotify(func() {
		// Pages wanted during a paint are read after it.
		if !s.pumpQueued {
			s.pumpQueued = true
			id, gen := s.ID(), s.gen
			go s.send(Msg{ID: id, gen: gen, pumpOnly: true})
		}
	})
	s.live.BindText(s.doc)
	s.startIndex()
	s.pump()
	return s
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
func (s *Screen) startIndex() {
	s.gen++
	gen, id, d := s.gen, s.ID(), s.doc
	s.scanned, s.indexDone = 0, false
	path, external, version := d.Path(), d.External(), d.Version()
	if s.stopIndex != nil {
		s.stopIndex()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.stopIndex = cancel
	go largetext.Index(ctx, s.files, path, external, version, d.Syntax(), func(p largetext.Progress) {
		p.Points = append([]largetext.Checkpoint(nil), p.Points...)
		s.send(Msg{ID: id, gen: gen, version: version, progress: &p})
	})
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
			s.setNotice("Saved", false)
			s.startIndex()
		}
		s.pump()
		return true, &ui.Action{ID: SavedAction, Payload: err}
	case msg.pumpOnly:
		s.pumpQueued = false
		search := s.finding && s.findNote == "Searching…"
		if search {
			s.findStatus(s.doc.FindStep())
		}
		s.pump()
		return search && s.findNote != "Searching…", nil
	case msg.gen != s.gen:
		return false, nil
	case msg.progress != nil:
		p := msg.progress
		s.doc.AddCheckpoints(msg.version, p.Points)
		s.scanned = p.Scanned
		s.indexDone = p.Done
		if p.Err != nil {
			s.setNotice(usertext.Join("Could not index the file", usertext.ReasonOr(p.Err, "Open the file again")), true)
		}
		return true, nil
	case msg.isPage:
		s.doc.ApplyPage(msg.page, msg.data, msg.version, msg.err)
		if s.finding && s.findNote == "Searching…" && msg.err == nil {
			s.findStatus(s.doc.FindStep())
		}
		s.pump()
		return true, nil
	}
	return false, nil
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
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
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
	body := s.strip.Layout(ctx, s.ID(), s.tokens, ui.Rect{W: r.W, H: max(0, r.H-1)}, s.live.FormatButtons())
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
		start, _ := d.Span()
		parts = append(parts, fmt.Sprintf("%d%%", min(100, (start+int64(s.live.TopOffset()))*100/total)))
	}
	switch {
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
		s.findNote = ""
		s.query += strings.ReplaceAll(ui.PastedLineBreaks(text), "\n", " ")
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
	case "ctrl+s":
		s.Save()
		return paint
	case "ctrl+f":
		s.finding, s.findNote = true, ""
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
			s.setNotice("The selection is too large to copy, or it is still being read", true)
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

// findKey edits the query of the find row and searches.
func (s *Screen) findKey(k tea.KeyPressMsg) ui.EventResult {
	paint := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	switch k.String() {
	case "esc":
		s.finding, s.findNote = false, ""
		s.doc.Find("", true)
	case "enter", "f3":
		s.findStatus(s.doc.Find(s.query, true))
	case "shift+enter", "shift+f3":
		s.findStatus(s.doc.Find(s.query, false))
	case "backspace":
		if r := []rune(s.query); len(r) > 0 {
			s.query = string(r[:len(r)-1])
		}
		s.findNote = ""
	case "ctrl+f":
	default:
		if k.Text == "" || k.Mod&^tea.ModShift != 0 {
			return paint
		}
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
	return []ui.HintSegment{ui.ChordSeg("Ctrl+S", "save"), ui.ChordSeg("Ctrl+F", "find"), ui.ChordSeg("Ctrl+Z", "undo"),
		ui.ChordSeg("Ctrl+Home/End", "start/end")}
}

// liveSyntax is how the live view shows a file of syntax.
func liveSyntax(syntax largetext.Syntax) markdownlive.Syntax {
	switch syntax {
	case largetext.Markdown:
		return markdownlive.Markdown
	case largetext.Typst:
		return markdownlive.Typst
	}
	return markdownlive.Source
}

// syntaxLabel starts the screen's name for assistive technology.
func syntaxLabel(syntax largetext.Syntax) string {
	switch syntax {
	case largetext.Markdown:
		return "Large Markdown file "
	case largetext.Typst:
		return "Large Typst file "
	}
	return "Large file "
}
