package viewmodel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/insight/catalog"
	"crude/tui/editor"
	"crude/tui/imagepreview"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/pdfview"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/control"
	"crude/workspace"
	"crude/workspace/promptrefs"
)

// An agent works in the document that the user reads: it sees what is on
// screen and selected, reads and finds text, looks at pictures, shows a place
// and annotates. The document's own view does each of these (pdfview/agent.go
// for a PDF). This file picks the tab, checks the fences, keeps file work off
// Update and gives pictures to the agent as attachments of its session.
// Text in Markdown, Typst and other files is edited with the agent's file
// tools, which share the open document and its undo.

const (
	readerTimeout      = 40 * time.Second
	readerTextBytes    = 40 << 10 // of page text in one result
	readerSelectedText = 8 << 10
	readerMaxDrawings  = 24
	readerMaxPictures  = 3
	readerWarm         = 60 * time.Second // the first formula starts an engine
)

// readerDoc is an open document tab.
type readerDoc struct {
	tab   window.Tab
	pdf   *pdfview.Screen
	view  *mainPaneView
	ed    *editor.Editor
	kind  string
	shown bool
}

type readerTabInfo struct {
	Tab   window.TabID `json:"tab_id,omitempty"`
	Kind  string       `json:"kind,omitempty"`
	Path  string       `json:"path,omitempty"`
	Title string       `json:"title,omitempty"`
	Shown bool         `json:"shown"`
}

// readerDocument reports what document a tab shows, if any.
func (m *App) readerDocument(tab window.Tab) (readerDoc, bool) {
	d := readerDoc{tab: tab}
	if m.panes.layout != nil {
		d.view = m.panes.layout.views[tab.ID]
	}
	switch {
	case isPDFTab(&tab):
		d.kind, d.pdf = "pdf", m.panes.pdfView(tab.ID)
	case isImageTab(&tab):
		d.kind = "image"
	case isModelTab(&tab):
		d.kind = "model"
	case isLargeTab(&tab):
		d.kind = "large_text"
	default:
		if d.ed = m.editorForTab(tab.ID); d.ed == nil || !d.ed.IsOpen() {
			return d, false
		}
		switch d.ed.DocumentPreview() {
		case catalog.PreviewMarkdown:
			d.kind = "markdown"
		case catalog.PreviewTypst:
			d.kind = "typst"
		case catalog.PreviewSVG:
			d.kind = "svg"
		case catalog.PreviewNotebook:
			d.kind = "notebook"
		default:
			d.kind = "text"
		}
	}
	if active := m.Win.GroupActiveTab(m.Win.GroupOf(tab.ID)); active != nil {
		d.shown = active.ID == tab.ID
	}
	return d, true
}

func (d readerDoc) info() readerTabInfo {
	out := readerTabInfo{Tab: d.tab.ID, Kind: d.kind, Path: d.path(), Shown: d.shown}
	if out.Path == "" {
		out.Title = d.tab.DisplayTitle
	}
	return out
}

// path is empty for a document that has no file, such as an attachment.
func (d readerDoc) path() string {
	path := d.tab.Resource.ID
	if d.ed != nil {
		path = d.ed.FilePath()
	}
	if isAttachmentWindowPath(path) {
		return ""
	}
	return path
}

// fence changes when the document or its annotations change, and is never
// the same for two tabs.
func (d readerDoc) fence() (revision, epoch uint64) {
	epoch = 1
	switch {
	case d.pdf != nil:
		revision, epoch = d.pdf.Fence()
	case d.ed != nil:
		revision = d.ed.Revision()
	}
	return revision, uint64(d.tab.ID)<<20 | epoch&(1<<20-1)
}

// pickReader finds the document that a request means: the exact tab, or the
// one the user reads. A chat can cover the document in a narrow window, so
// the last one used counts when none is shown.
func (m *App) pickReader(id window.TabID) (readerDoc, error) {
	if m.Win == nil {
		return readerDoc{}, errors.New("this window has no documents")
	}
	if id != 0 {
		if tab := m.Win.TabByID(id); tab != nil {
			if d, ok := m.readerDocument(*tab); ok {
				return d, nil
			}
		}
		return readerDoc{}, errors.New("this tab is closed or does not show a document. Use reader.inspect to list the documents")
	}
	var shown *readerDoc
	last := m.Win.LastUsed(func(tab window.Tab) bool {
		d, ok := m.readerDocument(tab)
		if ok && d.shown && (shown == nil || tab.Group == m.Win.ActiveGroup()) {
			shown = &d
		}
		return ok
	})
	switch {
	case shown != nil:
		return *shown, nil
	case last != nil:
		d, _ := m.readerDocument(*last)
		return d, nil
	}
	return readerDoc{}, errors.New("no document is open here. Use file.open to open one")
}

func (m *App) readerTabs() []readerTabInfo {
	out := []readerTabInfo{}
	if m.Win == nil {
		return out
	}
	for i := range m.Win.TabCount() {
		if tab, ok := m.Win.TabAt(i); ok {
			if d, ok := m.readerDocument(tab); ok && len(out) < control.MaxPageLimit {
				out = append(out, d.info())
			}
		}
	}
	return out
}

// readerInput is the union of the commands' arguments. The catalog's schema
// says which ones a command takes.
type readerInput struct {
	Tab     window.TabID   `json:"tab_id"`
	Page    int            `json:"page"`
	Area    pdfview.Area   `json:"area"`
	Grid    bool           `json:"grid"`
	Line    int            `json:"line"`
	EndLine int            `json:"end_line"`
	Find    string         `json:"find"`
	Offset  int            `json:"offset"`
	Zoom    int            `json:"zoom_percent"`
	Edits   []pdfview.Edit `json:"edits"`
}

// readerWork is a reading that ended on a worker. apply, when set, installs
// it on Update. look, when set, then runs on a worker and adds what the change
// looks like; it cannot fail the change.
type readerWork struct {
	result control.Result
	err    error
	apply  func() (control.Result, tea.Cmd, error)
	look   func(context.Context, *control.Result)
}

func (m *App) handleReaderControl(msg shellport.ControlRequestMsg, d control.Descriptor, target control.Target) tea.Cmd {
	r := msg.Envelope.Request
	fail := func(code control.FaultCode, err error) tea.Cmd {
		return m.failShellControl(msg, code, readerSentence(err))
	}
	var in readerInput
	if err := decodeShellInput(r.Input, &in); err != nil {
		return fail(control.Invalid, err)
	}
	doc, err := m.pickReader(in.Tab)
	if err != nil {
		if r.CommandID == "reader.inspect" && in.Tab == 0 {
			return m.replyReader(msg, readerInspection{Next: readerSentence(err), Tabs: m.readerTabs()}, nil)
		}
		return fail(control.Unavailable, err)
	}
	revision, epoch := doc.fence()
	if fault := r.ValidateAgainst(d, control.Current{Target: target, Preconditions: control.Preconditions{Revision: &revision, OpenEpoch: &epoch}}); fault != nil {
		if fault.Code == control.Stale {
			fault.Message = "The document or its annotations changed. Use reader.inspect again."
		}
		return m.replyShellControl(msg, control.Result{State: control.Failed, Fault: fault})
	}
	needPDF := func() error {
		if doc.pdf == nil {
			return fmt.Errorf("this tab shows a %s document. This command needs a PDF. Read and change text files with the file tools", strings.ReplaceAll(doc.kind, "_", " "))
		}
		return nil
	}
	switch r.CommandID {
	case "reader.inspect":
		out := m.inspectReader(doc)
		out.Tabs = m.readerTabs()
		return m.replyReader(msg, out, &revision)
	case "reader.annotations":
		if err := needPDF(); err != nil {
			return fail(control.Unavailable, err)
		}
		notes, next := doc.pdf.ListNotes(in.Page, in.Offset, control.MaxPageLimit)
		return m.replyReader(msg, struct {
			Annotations []pdfview.Note `json:"annotations"`
			Next        int            `json:"next,omitempty"`
			Revision    uint64         `json:"revision"`
			OpenEpoch   uint64         `json:"open_epoch"`
		}{notes, next, revision, epoch}, &revision)
	case "reader.text":
		if err := needPDF(); err != nil {
			return fail(control.Unavailable, err)
		}
		if in.Page > 0 {
			return tea.Batch(m.setGuest(r.Caller, doc, readerPlace{doing: "reads", page: in.Page}), m.readerText(msg, doc.pdf, in))
		}
		return m.readerText(msg, doc.pdf, in)
	case "reader.picture":
		place := readerPlace{doing: "looks at", page: in.Page, area: in.Area, line: in.Line, last: in.EndLine}
		return tea.Batch(m.setGuest(r.Caller, doc, place), m.readerPicture(msg, doc, in))
	case "reader.go":
		if err := m.showReader(doc, in); err != nil {
			return fail(control.Unavailable, err)
		}
		cmd := m.setGuest(r.Caller, doc, readerPlace{doing: "shows", page: in.Page, area: in.Area, line: in.Line})
		return tea.Batch(cmd, m.replyReader(msg, m.inspectReader(doc), &revision))
	case "reader.annotate":
		if err := needPDF(); err != nil {
			return fail(control.Unavailable, err)
		}
		return m.annotateReader(msg, doc, in.Edits)
	}
	return fail(control.Unavailable, errors.New("unsupported reader command"))
}

func (m *App) replyReader(msg shellport.ControlRequestMsg, output any, revision *uint64) tea.Cmd {
	raw, err := json.Marshal(output)
	if err != nil {
		return m.failShellControl(msg, control.OperationFailed, err.Error())
	}
	return m.replyShellControl(msg, control.Result{State: control.Applied, Output: raw, Revision: revision})
}

// awaitReader runs work on a worker. It ends with the workspace's pictures,
// at a deadline, or when the work is done.
func (m *App) awaitReader(msg shellport.ControlRequestMsg, limit time.Duration, work func(context.Context) readerWork) tea.Cmd {
	parent := m.images.pictures.ctx
	if parent == nil {
		parent = context.Background()
	}
	return m.awaitShellControl(msg, func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, limit)
		defer cancel()
		done := work(ctx)
		if done.err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			done.err = errors.New("this took too long. Ask for a smaller part")
		}
		return done
	}, nil)
}

func (m *App) finishReader(done shellControlDoneMsg, work readerWork) tea.Cmd {
	if done.generation != m.workspaces.switchGen.Load() {
		return m.failShellControl(done.request, control.Stale, "The workspace changed before this ended.")
	}
	var follow tea.Cmd
	result, err := work.result, work.err
	if err == nil && work.apply != nil {
		result, follow, err = work.apply()
		if err == nil && work.look != nil {
			return tea.Batch(follow, m.awaitReader(done.request, readerTimeout, func(ctx context.Context) readerWork {
				work.look(ctx, &result)
				return readerWork{result: result}
			}))
		}
	}
	if err != nil {
		code := control.OperationFailed
		if done.request.Envelope.Descriptor.Effect != control.Read {
			code = control.Invalid // nothing was changed; the agent can correct it
		}
		return m.failShellControl(done.request, code, readerSentence(err))
	}
	result.State = control.Applied
	return tea.Batch(follow, m.replyShellControl(done.request, result))
}

func readerSentence(err error) string {
	text := strings.TrimSpace(err.Error())
	if text == "" {
		return "The document could not be read."
	}
	text = strings.ToUpper(text[:1]) + text[1:]
	if !strings.HasSuffix(text, ".") {
		text += "."
	}
	return text
}

type readerInspection struct {
	readerTabInfo
	Revision  uint64             `json:"revision"`
	OpenEpoch uint64             `json:"open_epoch,omitempty"`
	PDF       *pdfview.ViewState `json:"pdf,omitempty"`
	Text      *readerTextState   `json:"text,omitempty"`
	Next      string             `json:"next,omitempty"`
	Tabs      []readerTabInfo    `json:"tabs,omitempty"`
}

// readerTextState is the user's place in a text file. Lines count from one,
// as in the agent's file tools.
type readerTextState struct {
	Lines    int             `json:"lines"`
	Visible  [2]int          `json:"visible_lines"`
	Caret    int             `json:"caret_line"`
	View     string          `json:"view,omitempty"`
	Unsaved  bool            `json:"unsaved,omitempty"`
	Selected *readerSelected `json:"selection,omitempty"`
}

type readerSelected struct {
	First int    `json:"first_line"`
	Last  int    `json:"last_line"`
	Text  string `json:"text"`
	Cut   bool   `json:"text_cut,omitempty"`
}

func (m *App) inspectReader(d readerDoc) readerInspection {
	out := readerInspection{readerTabInfo: d.info()}
	out.Revision, out.OpenEpoch = d.fence()
	switch {
	case d.pdf != nil:
		state := d.pdf.State()
		out.PDF = &state
	case d.kind == "notebook":
		out.Next = "Use notebook.list and notebook.status for its cells."
	case d.kind == "large_text":
		out.Next = "Read the lines you need with the file tools."
	case d.ed == nil:
		out.Next = "Open the file with the file tools to see it."
	}
	if d.ed != nil {
		out.Text = d.textState()
	}
	return out
}

func (d readerDoc) textState() *readerTextState {
	ed := d.ed
	first, last := ed.VisibleLines()
	out := &readerTextState{Lines: ed.LineCount(), Caret: ed.CursorLine() + 1, Unsaved: ed.Modified()}
	if d.view != nil && d.view.markdown != nil {
		out.View = string(d.view.markdown.Mode())
		if live := d.view.markdown.Live(); live != nil && d.view.markdown.Mode() == markdownview.Preview {
			a, b := live.VisibleOffsets()
			first, last = lineAtOffset(ed, a), lineAtOffset(ed, b)
		}
	}
	out.Visible = [2]int{first + 1, last + 1}
	if ed.HasSelection() {
		a, _, b, _ := ed.SelectionRange()
		sel := &readerSelected{First: a + 1, Last: b + 1, Text: ed.SelectedText()}
		if len(sel.Text) > readerSelectedText {
			sel.Text, sel.Cut = strings.ToValidUTF8(sel.Text[:readerSelectedText], ""), true
		}
		out.Selected = sel
	}
	return out
}

func lineAtOffset(ed *editor.Editor, offset int) int {
	text := ed.SourceBytes()
	return bytes.Count(text[:min(max(0, offset), len(text))], []byte{'\n'})
}

func offsetOfLine(text string, line int) int {
	at := 0
	for range max(0, line-1) {
		i := strings.IndexByte(text[at:], '\n')
		if i < 0 {
			return len(text)
		}
		at += i + 1
	}
	return at
}

func (m *App) readerText(msg shellport.ControlRequestMsg, pdf *pdfview.Screen, in readerInput) tea.Cmd {
	if strings.TrimSpace(in.Find) != "" {
		find, err := pdf.FindPlaces(in.Find, in.Page)
		if err != nil {
			return m.failShellControl(msg, control.Invalid, readerSentence(err))
		}
		return m.awaitReader(msg, readerTimeout, func(ctx context.Context) readerWork {
			places, next, err := find(ctx)
			return readerOutput(struct {
				Places []pdfview.FoundPlace `json:"places"`
				Next   int                  `json:"next_page,omitempty"`
			}{places, next}, err)
		})
	}
	read, err := pdf.ReadLines(in.Page, in.Line, readerTextBytes)
	if err != nil {
		return m.failShellControl(msg, control.Invalid, readerSentence(err))
	}
	return m.awaitReader(msg, readerTimeout, func(ctx context.Context) readerWork {
		lines, err := read(ctx)
		if err == nil && len(lines.Lines) == 0 {
			return readerOutput(struct {
				pdfview.PageLines
				Note string `json:"note"`
			}{lines, "This page has no text. It can be a scan. Use reader.picture."}, nil)
		}
		return readerOutput(lines, err)
	})
}

func readerOutput(output any, err error) readerWork {
	if err != nil {
		return readerWork{err: err}
	}
	raw, err := json.Marshal(output)
	return readerWork{result: control.Result{Output: raw}, err: err}
}

// showReader brings a place into view. It selects the tab in its own pane
// and leaves the keyboard where it is.
func (m *App) showReader(d readerDoc, in readerInput) error {
	if m.workspaces.attachPending || m.sessionDecisionPending() {
		return errors.New("the user has a question to answer first. Try again later")
	}
	if d.pdf == nil && d.ed == nil {
		return errors.New("this tab has no pages or lines to show")
	}
	if d.ed != nil && (in.Line < 1 || in.Line > d.ed.LineCount()) {
		return fmt.Errorf("choose a line from 1 to %d", d.ed.LineCount())
	}
	if d.pdf != nil {
		page := in.Page
		if page == 0 {
			page = max(1, d.pdf.State().Page)
		}
		if err := d.pdf.Go(page, in.Area, in.Zoom); err != nil {
			return err
		}
		m.markScenePaint(d.pdf.ID())
	} else {
		// A few lines above keep the context of the place.
		d.ed.ScrollToLine(float64(max(0, in.Line-4)))
		if d.view != nil && d.view.markdown != nil {
			if live := d.view.markdown.Live(); live != nil {
				live.ScrollToOffset(offsetOfLine(d.ed.Value(), max(1, in.Line-2)))
			}
		}
	}
	if !d.shown && !m.showBesideChat(d.tab.ID) {
		m.showReaderTab(d.tab.ID)
	}
	m.forceFrame()
	return nil
}

// showReaderTab selects a document in its own pane.
func (m *App) showReaderTab(id window.TabID) {
	group := m.Win.GroupOf(id)
	m.Win.SelectGroupTab(group, id)
	if group == m.Win.ActiveGroup() {
		m.unfocus()
		m.handleTabSwitch()
		m.releaseTabBarFocus()
	}
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
}

// showBesideChat opens a document that a chat covers in a pane next to it, so
// that the user sees the page and still reads the agent's reply. It needs the
// same room as Ask Crude, and the chat keeps the keyboard.
func (m *App) showBesideChat(id window.TabID) bool {
	group := m.Win.GroupOf(id)
	if m.askChatAgent(group, false) == "" || m.Win.IsFloating(group) {
		return false
	}
	rect, known := m.askGroupRect(group)
	scopes := m.Win.PaneScopes(group)
	if !known || len(scopes) == 0 || rect.W < askCodeMinColumns+askChatMinColumns+1 {
		return false
	}
	active := m.Win.ActiveGroup()
	if m.placeTabSplit(window.TabPlacement{Tab: id, Node: scopes[0].ID, Split: true, Direction: ui.Horizontal}) == 0 {
		return false
	}
	m.focusMainGroup(active)
	return true
}

func (m *App) annotateReader(msg shellport.ControlRequestMsg, d readerDoc, edits []pdfview.Edit) tea.Cmd {
	caller := msg.Envelope.Request.Caller
	prepare, err := d.pdf.PrepareEdits(edits, m.readerAuthor(caller), m.images.pictures.sources)
	if err != nil {
		return m.failShellControl(msg, control.Invalid, readerSentence(err))
	}
	screen, id := d.pdf, d.tab.ID
	// The page is in view before the change, so the user sees it arrive.
	place := readerPlace{doing: "writes on"}
	for _, e := range edits {
		if place.page = e.Page; e.Page > 0 {
			if e.X > 0 || e.Y > 0 {
				place.area = pdfview.Area{e.X, e.Y, e.X + max(1, e.Width), e.Y + max(1, e.Height)}
			}
			break
		}
	}
	follow := m.setGuest(caller, d, place)
	return tea.Batch(follow, m.awaitReader(msg, readerWarm, func(ctx context.Context) readerWork {
		batch, err := prepare(ctx)
		if err != nil {
			return readerWork{err: err}
		}
		out := struct {
			Results   []pdfview.EditResult `json:"results"`
			Revision  uint64               `json:"revision"`
			OpenEpoch uint64               `json:"open_epoch"`
			Picture   *readerPictured      `json:"picture,omitempty"`
		}{}
		var paint readerPaint
		apply := func() (_ control.Result, follow tea.Cmd, err error) {
			if m.panes.pdfView(id) != screen {
				return control.Result{}, nil, errors.New("the PDF is closed; nothing was changed")
			}
			if out.Results, err = screen.ApplyEdits(batch); err != nil {
				return control.Result{}, nil, err
			}
			for _, r := range out.Results {
				if r.Area != (pdfview.Area{}) {
					place.page, place.area = r.Page, r.Area
				}
			}
			follow = m.setGuest(caller, d, place)
			paint = m.pictureOfEdits(caller, d, out.Results)
			m.markScenePaint(screen.ID())
			m.forceFrame()
			out.Revision, out.OpenEpoch = d.fence()
			raw, err := json.Marshal(out)
			return control.Result{Output: raw, Revision: &out.Revision}, follow, err
		}
		look := func(ctx context.Context, result *control.Result) {
			if paint == nil {
				return
			}
			if ids, pictured, err := paint(ctx); err == nil {
				out.Picture = &pictured
				if raw, err := json.Marshal(out); err == nil {
					result.Output, result.Attachments = raw, ids
				}
			}
		}
		return readerWork{apply: apply, look: look}
	}))
}

// pictureOfEdits paints the place of what an agent wrote or drew, so that it
// sees a wrong place or an overlap without another request.
func (m *App) pictureOfEdits(caller control.Caller, d readerDoc, results []pdfview.EditResult) readerPaint {
	const margin = 40 // points
	page, area := 0, pdfview.Area{}
	for _, r := range results {
		if r.Area[0] == r.Area[2] { // a text box is a point and runs from there
			r.Area[2], r.Area[3] = r.Area[0]+240, r.Area[1]+120
		}
		switch {
		case !r.Drawn || page != 0 && r.Page != page:
		case page == 0:
			page, area = r.Page, r.Area
		default:
			area = pdfview.Area{min(area[0], r.Area[0]), min(area[1], r.Area[1]), max(area[2], r.Area[2]), max(area[3], r.Area[3])}
		}
	}
	if page == 0 {
		return nil
	}
	paint, err := m.paintReaderPage(caller, d, page, pdfview.Area{area[0] - margin, area[1] - margin, area[2] + margin, area[3] + margin}, false)
	if err != nil {
		return nil
	}
	return paint
}

// readerAuthor names the agent on its annotations, as its tab does.
func (m *App) readerAuthor(caller control.Caller) string {
	node := m.ws.AgentMgr().Node(caller.AgentID)
	if node == nil {
		return ""
	}
	if node.IsOrchestrator() && workspace.SessionIsErrand(m.ws.SessionsByAgent()[node.ID]) {
		return "Errand"
	}
	return workspace.AgentDisplayLabel(node)
}

// readerPictured says what a picture of a page shows.
type readerPictured struct {
	pdfview.PageArea
	Pixels [2]int  `json:"pixels"`
	Scale  float64 `json:"pixels_per_point"`
}

// readerPaint paints a page on a worker and returns the stored picture.
type readerPaint func(context.Context) ([]string, readerPictured, error)

var errNoReaderStore = errors.New("only an agent of this workspace can get a picture")

// readerStore keeps the pictures of the calling agent's session. name is the
// document as the user knows it.
func (m *App) readerStore(caller control.Caller, d readerDoc) (store promptrefs.SessionStore, name string) {
	name = filepath.Base(d.path())
	if d.path() == "" {
		name = d.tab.DisplayTitle
	}
	if owner := m.ws.SessionForAgent(caller.AgentID); owner != nil && owner.RefStore != nil {
		store = owner.RefStore
	}
	return store, name
}

func (m *App) paintReaderPage(caller control.Caller, d readerDoc, page int, area pdfview.Area, grid bool) (readerPaint, error) {
	store, name := m.readerStore(caller, d)
	if store == nil {
		return nil, errNoReaderStore
	}
	paint, err := d.pdf.Picture(page, area, grid)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) ([]string, readerPictured, error) {
		pic, at, err := paint(ctx)
		if err != nil {
			return nil, readerPictured{}, err
		}
		ids, err := storeReaderPictures(ctx, store, fmt.Sprintf("%s page %d", name, page), pic)
		return ids, readerPictured{at, [2]int{pic.Rect.Dx(), pic.Rect.Dy()}, float64(pic.Rect.Dx()) / (at.Area[2] - at.Area[0])}, err
	}, nil
}

// readerPicture gives the agent a picture of a page, or of how a part of a
// document draws. The picture is an attachment of the agent's own session, so
// the model's media rules apply and the user can open it from the chat.
func (m *App) readerPicture(msg shellport.ControlRequestMsg, d readerDoc, in readerInput) tea.Cmd {
	caller := msg.Envelope.Request.Caller
	if d.pdf != nil {
		page := in.Page
		if page == 0 {
			page = max(1, d.pdf.State().Page)
		}
		paint, err := m.paintReaderPage(caller, d, page, in.Area, in.Grid)
		if err != nil {
			return m.failShellControl(msg, control.Invalid, readerSentence(err))
		}
		return m.awaitReader(msg, readerTimeout, func(ctx context.Context) readerWork {
			ids, pictured, err := paint(ctx)
			done := readerOutput(pictured, err)
			done.result.Attachments = ids
			return done
		})
	}
	store, name := m.readerStore(caller, d)
	if store == nil {
		return m.failShellControl(msg, control.Unavailable, readerSentence(errNoReaderStore))
	}
	if d.ed == nil || d.kind != "markdown" && d.kind != "typst" && d.kind != "svg" {
		return m.failShellControl(msg, control.Unavailable, "This tab has no drawn pages. Read the file with the file tools.")
	}
	text := d.ed.Value()
	first, last := max(1, in.Line), in.EndLine
	if last == 0 {
		if last = d.ed.LineCount(); in.Line > 0 && d.kind != "svg" {
			last = in.Line
		}
	}
	if first > last || first > d.ed.LineCount() {
		return m.failShellControl(msg, control.Invalid, fmt.Sprintf("Choose lines from 1 to %d.", d.ed.LineCount()))
	}
	painter := readerPainter{sources: m.images.pictures.sources}
	if live, ok := m.livePictures(d.path()).(*livePictures); ok && live != nil {
		painter.imports = live.imports
	}
	kind := d.kind
	return m.awaitReader(msg, readerWarm, func(ctx context.Context) readerWork {
		var pics []image.Image
		out := struct {
			Lines [2]int           `json:"lines"`
			Parts []readerDrawPart `json:"parts,omitempty"`
			Cut   bool             `json:"cut,omitempty"`
		}{Lines: [2]int{first, last}}
		var err error
		switch kind {
		case "typst":
			pics, out.Cut, err = painter.typst(ctx, text, first, last)
		case "markdown":
			var pic image.Image
			pic, out.Parts, out.Cut, err = painter.markdown(ctx, text, first, last)
			if pic != nil {
				pics = append(pics, pic)
			}
		default:
			pics, err = painter.svg(ctx, text)
		}
		if err != nil {
			return readerWork{err: err}
		}
		ids, err := storeReaderPictures(ctx, store, fmt.Sprintf("%s lines %d-%d", name, first, last), pics...)
		done := readerOutput(out, err)
		done.result.Attachments = ids
		return done
	})
}

func encodePicture(pic image.Image) ([]byte, error) {
	var data bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	err := encoder.Encode(&data, pic)
	return data.Bytes(), err
}

func storeReaderPictures(ctx context.Context, store promptrefs.SessionStore, title string, pics ...image.Image) ([]string, error) {
	var ids []string
	for i, pic := range pics {
		data, err := encodePicture(pic)
		if err != nil {
			return ids, err
		}
		if err := ctx.Err(); err != nil {
			return ids, err
		}
		name := title
		if len(pics) > 1 {
			name = fmt.Sprintf("%s, part %d", title, i+1)
		}
		ref, err := store.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage,
			Label: sessiondb.NamedReferenceLabel(name), Title: name, Mime: "image/png", Data: data})
		if err != nil {
			return ids, err
		}
		ids = append(ids, ref.ID)
	}
	return ids, nil
}

// readerPainter draws parts of a text document in printed colors on white,
// without the theme, so a model sees plain ink.
type readerPainter struct {
	sources *imagepreview.Sources
	imports *imagepreview.TypstImports
}

type readerDrawPart struct {
	Line  int    `json:"line"`
	Kind  string `json:"kind"`
	Error string `json:"error,omitempty"`
}

func (p readerPainter) options() imagepreview.FitOptions {
	return imagepreview.FitOptions{Sources: p.sources, MaxCols: 120, MaxRows: 60, CellWidth: 10, CellHeight: 22, Ink: color.Black, Partial: true}
}

// typst compiles the lines after the rules before them. The whole document
// keeps its own pages.
func (p readerPainter) typst(ctx context.Context, text string, first, last int) (pics []image.Image, cut bool, err error) {
	start, end := offsetOfLine(text, first), offsetOfLine(text, last+1)
	part := imagepreview.TypstOptions{Display: true, Imports: p.imports}
	width := 0.0
	if start > 0 {
		part.Preamble, width = imagepreview.TypstFragment+markdownlive.TypstRules(text, start), 480
	}
	art, err := imagepreview.TypesetArtwork(ctx, p.sources, text[start:end], part, width, 0)
	if err != nil {
		return nil, false, err
	}
	scale := min(2, pdfview.MaxPictureSide/max(1, art.W))
	whole := image.Pt(max(1, int(art.W*scale)), max(1, int(art.H*scale)))
	for y := 0; y < whole.Y; y += pdfview.MaxPictureSide {
		if len(pics) == readerMaxPictures {
			return pics, true, nil
		}
		drawn, err := art.Draw(ctx, whole, image.Rect(0, y, whole.X, min(whole.Y, y+pdfview.MaxPictureSide)))
		if err != nil {
			return nil, false, err
		}
		pics = append(pics, onPaper(drawn))
	}
	return pics, false, nil
}

// markdown draws the formulas and diagrams of the lines, one below the other.
// A part that does not draw reports why and does not hide the others.
func (p readerPainter) markdown(ctx context.Context, text string, first, last int) (image.Image, []readerDrawPart, bool, error) {
	found := markdownlive.Drawings(text, first, last)
	if len(found) == 0 {
		return nil, nil, false, errors.New("these lines have no formula or diagram; read their text with the file tools")
	}
	cut := len(found) > readerMaxDrawings
	const gap = 14
	var parts []readerDrawPart
	var drawn []*image.NRGBA
	w, h := 0, gap
	for _, d := range found[:min(len(found), readerMaxDrawings)] {
		part := readerDrawPart{Line: d.Line, Kind: string(d.Kind)}
		pic, err := p.draw(ctx, d)
		if ctx.Err() != nil {
			return nil, nil, false, ctx.Err()
		}
		switch {
		case err != nil:
			part.Error = err.Error()
		case pic == nil:
			part.Error = "it draws nothing"
		case h+pic.Rect.Dy()+gap > 2*pdfview.MaxPictureSide:
			return stackPictures(drawn, w, h, gap), parts, true, nil
		default:
			drawn = append(drawn, pic)
			w, h = max(w, pic.Rect.Dx()), h+pic.Rect.Dy()+gap
		}
		parts = append(parts, part)
	}
	if len(drawn) == 0 {
		return nil, parts, cut, nil
	}
	return stackPictures(drawn, w, h, gap), parts, cut, nil
}

func (p readerPainter) draw(ctx context.Context, d markdownlive.Drawing) (*image.NRGBA, error) {
	switch d.Kind {
	case markdownlive.DrawMermaid:
		options := p.options()
		options.Fill = true
		fitted, err := imagepreview.FitMermaid(ctx, d.Source, imagepreview.MermaidTheme{}, options)
		return fitted.Pixels, err
	case markdownlive.DrawTypst:
		fitted, err := imagepreview.FitTypst(ctx, d.Source, imagepreview.TypstOptions{Display: true}, p.options())
		return fitted.Pixels, err
	}
	fitted, err := imagepreview.FitMath(ctx, d.Source, imagepreview.MathOptions{Display: d.Display}, p.options())
	return fitted.Pixels, err
}

func (p readerPainter) svg(ctx context.Context, text string) ([]image.Image, error) {
	options := p.options()
	options.Fill = true
	fitted, err := imagepreview.Fit(ctx, []byte(text), options)
	if err != nil || fitted.Pixels == nil {
		return nil, errors.Join(err, ctx.Err())
	}
	return []image.Image{onPaper(fitted.Pixels)}, nil
}

func stackPictures(pics []*image.NRGBA, w, h, gap int) image.Image {
	if len(pics) == 0 {
		return nil
	}
	sheet := image.NewRGBA(image.Rect(0, 0, w+2*gap, h))
	draw.Draw(sheet, sheet.Rect, image.White, image.Point{}, draw.Src)
	y := gap
	for _, pic := range pics {
		draw.Draw(sheet, image.Rectangle{Min: image.Pt(gap, y), Max: image.Pt(gap, y).Add(pic.Rect.Size())}, pic, pic.Rect.Min, draw.Over)
		y += pic.Rect.Dy() + gap
	}
	return sheet
}

func onPaper(pic image.Image) image.Image {
	sheet := image.NewRGBA(image.Rectangle{Max: pic.Bounds().Size()})
	draw.Draw(sheet, sheet.Rect, image.White, image.Point{}, draw.Src)
	draw.Draw(sheet, sheet.Rect, pic, pic.Bounds().Min, draw.Over)
	return sheet
}
