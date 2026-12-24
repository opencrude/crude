package pdfview

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/imagepreview"
	"crude/tui/pdfdoc"
	"crude/workspace/fileio"
)

// NoteStorage is the private client profile, never a writer to the source PDF.
type NoteStorage interface {
	Load(context.Context, string) ([]byte, int64, error)
	Save(context.Context, string, int64, []byte) error
}

// BindNotes scopes saved annotations to the path and the version that opens.
// The shell owns and joins I/O, including a save still in flight on tab close.
func (s *Screen) BindNotes(path string, store NoteStorage, run func(tea.Cmd)) {
	s.notePath, s.noteStore, s.noteRun = path, store, run
}

type noteKind string

const (
	bookmark      noteKind = "Bookmark"
	highlightNote noteKind = "Highlight"
	comment       noteKind = "Comment"
	textBox       noteKind = "Text box"
	drawing       noteKind = "Drawing"
)

// Positions are in PDF points. Start and End index the reflowed text, not
// terminal cells. Committed annotations never change under a worker.
type annotation struct {
	Kind       noteKind
	Page       int
	X, Y       float64
	Text       string       `json:",omitempty"`
	Boxes      []pdfdoc.Box `json:",omitempty"`
	Start, End int          `json:",omitempty"`
	// W and H size a drawing, and SVG is its finished vector picture. Typst
	// keeps the markup of a typeset one, so it opens without the compiler.
	W, H       float64 `json:",omitempty"`
	SVG, Typst string  `json:",omitempty"`
	// Own marks an illustration that keeps its colors on a dark page. Ink is
	// what the user drew; SVG is made from it.
	Own bool        `json:",omitempty"`
	Ink []inkStroke `json:",omitempty"`
	// Color is the crayon of a highlight, from one. Zero follows the theme.
	Color uint8 `json:",omitempty"`
	// Author is the agent that made the annotation, or empty for the user.
	Author string `json:",omitempty"`
	// ID names the annotation in its book. Edits and moves keep it.
	ID string `json:",omitempty"`

	art string // content key of SVG, set before the note is published
}

type noteEdit struct {
	index         int
	before, after []*annotation
}

type notebook struct {
	key            string
	views          map[*Screen]bool
	store          NoteStorage
	run            func(tea.Cmd)
	ready, failed  bool
	items          []*annotation
	pages          map[int][]*annotation
	undo, redo     []noteEdit
	version, saved uint64
	lastID         int
	writer         noteWriter
}

// Only the writer touches the storage revision after load. At most one save
// runs and one newest immutable snapshot waits, even during rapid Undo.
type noteWriter struct {
	mu       sync.Mutex
	running  bool
	revision int64
	pending  *noteSnapshot
}

type noteSnapshot struct {
	version uint64
	items   []*annotation
}

// NoteResult belongs to a document, not whichever tab happened to start I/O.
type NoteResult struct {
	book     *notebook
	version  uint64
	revision int64
	items    []*annotation
	err      error
}

func (s *Screen) attachNotes() {
	// A version made soon after a write carries a digest that a later read
	// of the same revision lacks. Key the notes by what both share.
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(s.notePath+"\x00"+fileio.ChangeVersionIdentity(s.version))))
	persistent := s.noteStore != nil && s.noteRun != nil && s.version != "" && s.notePath != ""
	if !persistent {
		key = fmt.Sprintf("temporary:%p:%d", s, s.openGen)
	}
	if s.library.books == nil {
		s.library.books = make(map[string]*notebook)
	}
	b := s.library.books[key]
	if b == nil {
		b = &notebook{key: key, views: make(map[*Screen]bool), ready: !persistent}
		s.library.books[key] = b
		if persistent {
			b.store, b.run = s.noteStore, s.noteRun
			b.load(len(s.info.Pages))
		}
	}
	b.views[s] = true
	s.notes = b
}

func (s *Screen) detachNotes() {
	if b := s.notes; b != nil {
		delete(b.views, s)
		s.library.forgetNotes(b)
		s.notes = nil
	}
	s.editing, s.originalNote, s.moving = nil, nil, nil
	s.noteField.SetValue("")
	s.placing, s.asking, s.asked, s.queued = "", asking{}, nil, nil
	s.ink.cancel()
	s.ink.id = ""
	s.noteMarks = nil
	s.noteHits = nil
	s.noteBoxes = nil
	s.selectedPages = nil
}

func (l *Library) forgetNotes(b *notebook) {
	if len(b.views) == 0 && b.saved == b.version && l.books[b.key] == b {
		delete(l.books, b.key)
	}
}

func (b *notebook) load(pages int) {
	b.run(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		data, rev, err := b.store.Load(ctx, b.key)
		r := NoteResult{book: b, revision: rev, err: err}
		if err == nil && len(data) > 0 {
			r.err = json.Unmarshal(data, &r.items)
			for _, n := range r.items {
				if n == nil || n.Page < 0 || n.Page >= pages || n.Start < 0 || n.End < n.Start || len(n.Text) > 8192 || !n.valid() {
					r.err = errors.New("invalid annotation")
					break
				}
			}
		}
		return r
	})
}

// ApplyNotes installs only the current book's results, including after a
// split, reload or close during a save. Stale completions cannot clear errors.
func (l *Library) ApplyNotes(r NoteResult) bool {
	b := r.book
	if l == nil || b == nil || l.books[b.key] != b || r.version != b.version {
		return false
	}
	b.failed = r.err != nil
	if !b.failed {
		if !b.ready {
			b.ready = true
			b.items = r.items
			b.name(b.items...)
			b.writer.revision = r.revision
			b.indexPages()
		}
		b.saved = r.version
	}
	for s := range b.views {
		if r.version == 0 && !b.failed {
			s.notesChanged()
		}
		s.refreshStatus()
	}
	l.forgetNotes(b)
	return true
}

func (b *notebook) save() {
	if b.store == nil {
		b.saved = b.version
		return
	}
	w := &b.writer
	w.mu.Lock()
	w.pending = &noteSnapshot{b.version, b.items}
	start := !w.running
	w.running = true
	w.mu.Unlock()
	if start {
		b.run(b.write)
	}
}

func (b *notebook) write() tea.Msg {
	w := &b.writer
	for {
		w.mu.Lock()
		next := w.pending
		w.pending = nil
		w.mu.Unlock()
		data, err := json.Marshal(next.items)
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err = b.store.Save(ctx, b.key, w.revision, data)
			cancel()
			if err == nil {
				w.revision++
			}
		}
		w.mu.Lock()
		again := w.pending != nil
		w.running = again
		w.mu.Unlock()
		if !again {
			return NoteResult{book: b, version: next.version, err: err}
		}
	}
}

func (n *annotation) valid() bool {
	switch n.Kind {
	case bookmark, highlightNote, comment, textBox:
		return n.SVG == ""
	case drawing:
		return n.W > 0 && n.H > 0 && strings.HasPrefix(n.SVG, "<svg ") && len(n.SVG) <= imagepreview.MaxArtworkBytes
	}
	return false
}

// name gives new notes an ID and a drawing its picture key. Call it before
// the notes are published; a worker may read them after that.
func (b *notebook) name(notes ...*annotation) {
	for _, n := range notes {
		if i, err := strconv.Atoi(strings.TrimPrefix(n.ID, "n")); err == nil {
			b.lastID = max(b.lastID, i)
		}
	}
	for _, n := range notes {
		if n.ID == "" {
			b.lastID++
			n.ID = "n" + strconv.Itoa(b.lastID)
		}
		if n.SVG != "" && n.art == "" {
			n.art = imagepreview.TextKey(n.SVG)
		}
	}
}

func (b *notebook) indexPages() {
	b.pages = make(map[int][]*annotation)
	for _, n := range b.items {
		b.pages[n.Page] = append(b.pages[n.Page], n)
	}
}

func (b *notebook) apply(e noteEdit) {
	next := make([]*annotation, 0, len(b.items)-len(e.before)+len(e.after))
	next = append(next, b.items[:e.index]...)
	next = append(next, e.after...)
	next = append(next, b.items[e.index+len(e.before):]...)
	b.items = next
	// A single edit must not recreate every page bucket in a large book.
	if b.pages == nil {
		b.pages = make(map[int][]*annotation)
	}
	for _, old := range e.before {
		rows := b.pages[old.Page]
		if i := slices.Index(rows, old); i >= 0 {
			rows = slices.Delete(rows, i, i+1)
		}
		if len(rows) == 0 {
			delete(b.pages, old.Page)
		} else {
			b.pages[old.Page] = rows
		}
	}
	for _, n := range e.after {
		b.pages[n.Page] = append(b.pages[n.Page], n)
	}
	b.version++
	b.save()
	for s := range b.views {
		s.notesChanged()
	}
}

func (b *notebook) change(old *annotation, replacements ...*annotation) bool {
	e := noteEdit{index: len(b.items), after: replacements}
	if old != nil {
		e.index = slices.Index(b.items, old)
		if e.index < 0 {
			return false
		}
		e.before = []*annotation{old}
		if len(replacements) > 0 && replacements[0].ID == "" {
			replacements[0].ID = old.ID
		}
	}
	b.name(replacements...)
	b.record(e)
	return true
}

// record applies a new edit and makes it the next Undo.
func (b *notebook) record(e noteEdit) {
	b.undo = append(b.undo, e)
	if len(b.undo) > 100 {
		b.undo = slices.Clone(b.undo[len(b.undo)-100:])
	}
	b.redo = nil
	b.apply(e)
}

func (b *notebook) history(redo bool) {
	from, to := &b.undo, &b.redo
	if redo {
		from, to = to, from
	}
	if len(*from) == 0 {
		return
	}
	last := len(*from) - 1
	e := (*from)[last]
	(*from)[last] = noteEdit{}
	*from = (*from)[:last]
	*to = append(*to, e)
	if !redo {
		e.before, e.after = e.after, e.before
	}
	b.apply(e)
}
