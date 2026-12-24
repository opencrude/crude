package pdfview

import (
	"bytes"
	"context"
	"image"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/clientstate"
	"crude/internal/testpdf"
	"crude/tui/pdfdoc"
	"crude/tui/ui"
)

func TestAnnotationsInTextAndImage(t *testing.T) {
	for _, protocol := range []tea.ImageProtocol{tea.ImageNone, tea.ImageSixel, tea.ImageKitty} {
		h := mount(t, testpdf.Book(4).Bytes(), 92, 32)
		s := h.s
		s.SetImageGraphics(protocol, 9, 18)
		h.opened()
		h.until("text", func() bool { return s.texts[0] != nil && (s.reading.page != nil || h.visibleTilesDrawn()) })
		h.paint()
		h.key("b")
		if s.pageBookmark() == nil {
			t.Fatal("bookmark missing")
		}
		if s.reading.page != nil {
			s.reading.area.SetSelection(0, 7)
		} else {
			s.selFrom, s.selTo, s.hasSel = textPos{0, 0}, textPos{0, 7}, true
		}
		h.key("m")
		if len(s.savedMarks(0)) != 1 || s.HasActiveSelection() {
			t.Fatal("highlight lost")
		}
		if protocol != tea.ImageNone {
			h.until("patch", func() bool {
				tile := s.shownTile(0, 0)
				return tile != nil && tile.clean != nil && len(tile.patches) > 0
			})
		}
		h.key("c")
		h.key("enter")
		h.typeText("Look here")
		h.key("enter")
		h.key("x")
		h.send(tea.MouseClickMsg{X: 18, Y: 9, Button: tea.MouseLeft})
		h.typeText("Important")
		h.key("enter")
		if s.editing != nil || len(s.notes.items) != 4 || s.notes.items[2].Text != "Look here" {
			t.Fatalf("unsaved notes: %v %v %s", s.notes.items, s.editing, s.notice)
		}
		if !strings.Contains(screenText(h.paint()), "Important") {
			t.Fatal("box is not visible")
		}
		menu := h.key("a").Action.Payload.(NotesMenu)
		if !menu.Current() || len(menu.Menu.Sections) != 3 || len(menu.Menu.Sections[2].Items) != 4 {
			t.Fatal("menu does not include every mark")
		}
		h.send(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
		if menu.Current() || strings.Contains(screenText(h.paint()), "Important") {
			t.Fatal("undo did not retire the box and menu")
		}
		h.send(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl | tea.ModShift})
		if !strings.Contains(screenText(h.paint()), "Important") {
			t.Fatal("redo did not restore box")
		}
		h.key("+")
		if len(s.savedMarks(0)) != 1 {
			t.Fatal("zoom lost highlight")
		}
		h.key("b")
		if s.pageBookmark() != nil {
			t.Fatal("remove bookmark failed")
		}
	}
}

type stampedBook struct {
	*bytes.Reader
	version string
}

func (b stampedBook) Version() string { return b.version }

// noteShelf opens a file again and again over one saved profile, as a person
// does who builds a paper between two readings.
type noteShelf struct {
	t       *testing.T
	library *Library
	profile clientstate.DocumentNotes
	work    []tea.Cmd
	pages   []testpdf.Page
	version string
}

func newNoteShelf(t *testing.T) *noteShelf {
	t.Helper()
	store, err := clientstate.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := store.Acquire(t.Context(), "terminal", clientstate.AcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	f := &noteShelf{t: t, library: NewLibrary(), version: "v1", pages: testpdf.Book(3).Pages,
		profile: clientstate.DocumentNotes{Store: store, Attachment: a, Workspace: "project"}}
	t.Cleanup(func() { f.library.Close(); _ = store.Close() })
	return f
}

func (f *noteShelf) read(context.Context) (pdfdoc.Source, func(), error) {
	return stampedBook{bytes.NewReader(testpdf.Document{Pages: f.pages}.Bytes()), f.version}, nil, nil
}

func (f *noteShelf) open(path string) *harness {
	f.t.Helper()
	in := make(inbox, 1024)
	s := f.library.NewScreen(nil, "pdf", filepath.Base(path), f.read, in.post)
	s.BindNotes(path, f.profile, func(cmd tea.Cmd) { f.work = append(f.work, cmd) })
	h := &harness{t: f.t, s: s, host: ui.NewHost(nil, s), in: in, w: 60, h: 24}
	h.host.Resize(h.w, h.h)
	h.host.Layout()
	h.host.Focus(s.ID())
	h.opened()
	s.reading.choice = pageImage // the pages, not their text (toggleText)
	h.host.Layout()
	f.t.Cleanup(s.Close)
	return h
}

// run completes the next load or save.
func (f *noteShelf) run() {
	f.t.Helper()
	cmd := f.work[0]
	f.work = f.work[1:]
	r := cmd().(NoteResult)
	if r.err != nil || !f.library.ApplyNotes(r) {
		f.t.Fatalf("storage: %v", r.err)
	}
}

func (f *noteShelf) settle() {
	for len(f.work) > 0 {
		f.run()
	}
}

func TestNotesSaveAcrossCloseAndSplit(t *testing.T) {
	f := newNoteShelf(t)
	h := f.open("/book.pdf")
	f.run()
	split := f.open("/book.pdf")
	h.key("b")
	if split.s.pageBookmark() == nil {
		t.Fatal("split diverged")
	}
	h.key("b")
	h.key("b")
	if len(f.work) != 1 {
		t.Fatal("rapid edits started parallel saves")
	}
	split.s.Close()
	h.s.Close()
	f.run()
	h = f.open("/book.pdf")
	f.run()
	if h.s.pageBookmark() == nil {
		t.Fatal("saved bookmark lost")
	}
}

// A person marks words, then builds the paper again. The mark goes where the
// words went, and waits in the list while the paper does not have them.
func TestMarksFollowTheirWordsIntoANewBuild(t *testing.T) {
	f := newNoteShelf(t)
	h := f.open("/book.pdf")
	f.run()
	words := "Line 3 of page 2: the quick"
	h.s.goToPage(1, false)
	h.s.request()
	h.until("text", func() bool { return h.s.texts[1] != nil })
	at := strings.Index(string(h.s.texts[1].text.Text), words)
	h.s.selFrom, h.s.selTo, h.s.hasSel = textPos{1, at}, textPos{1, at + len(words)}, true
	h.key("m")
	marked := func(h *harness) (n *annotation, text string) {
		t.Helper()
		n = h.s.notes.items[0]
		if n.Lost {
			return n, ""
		}
		h.s.goToPage(n.Page, false)
		h.s.request()
		h.until("text", func() bool { return h.s.texts[n.Page] != nil })
		var b strings.Builder
		pt := h.s.texts[n.Page].text
		for i, r := range pt.Text {
			for _, box := range n.Boxes {
				if c := pt.Boxes[i]; !c.Empty() && box.Contains((c.X0+c.X1)/2, (c.Y0+c.Y1)/2) {
					b.WriteRune(r)
				}
			}
		}
		return n, strings.TrimSpace(b.String())
	}
	if n, text := marked(h); n.Page != 1 || text != words || strings.Contains(n.Print, "quick") {
		t.Fatalf("marked %q on page %d", text, n.Page+1)
	}
	f.settle()
	h.s.Close()

	// A new first page, and new lines above the words.
	old := f.pages
	f.pages = append([]testpdf.Page{testpdf.Lines(612, 792, "Preface")}, old...)
	second := testpdf.Lines(612, 792, "Chapter 2", "One new line.", "Another new line.", "Line 1 of page 2.", words+" brown fox")
	f.pages[2], f.version = second, "v2"
	h = f.open("/book.pdf")
	f.run()
	h.until("the mark to move", func() bool { return h.s.notes.items[0].Seen == "v2" })
	if n, text := marked(h); n.Page != 2 || text != words {
		t.Fatalf("the mark is on %q, page %d", text, n.Page+1)
	}

	// While the tab is open: the words go, and come back.
	f.settle()
	f.pages, f.version = []testpdf.Page{testpdf.Lines(612, 792, "Only this.")}, "v3"
	h.s.Reload(nil)
	h.until("v3", func() bool { return h.s.notes.items[0].Seen == "v3" })
	if len(h.s.savedMarks(0)) != 0 || !h.s.notes.items[0].Lost {
		t.Fatal("a mark stands on other words")
	}
	h.paint()
	menu := h.key("a").Action.Payload.(NotesMenu).Menu
	if label := menu.Sections[len(menu.Sections)-1].Items[0].Label; !strings.Contains(label, "its text is gone") {
		t.Fatalf("the list says %q", label)
	}
	f.pages, f.version = old, "v4"
	h.s.Reload(nil)
	h.until("v4", func() bool { return h.s.notes.items[0].Seen == "v4" })
	if n, text := marked(h); n.Page != 1 || text != words {
		t.Fatalf("the mark did not come back: %q, page %d", text, n.Page+1)
	}
}

// A build in the middle of a comment does not take the comment away.
func TestUnfinishedCommentOutlivesAReload(t *testing.T) {
	f := newNoteShelf(t)
	h := f.open("/book.pdf")
	f.run()
	h.until("text", func() bool { return h.s.texts[0] != nil })
	h.s.selFrom, h.s.selTo, h.s.hasSel = textPos{0, 0}, textPos{0, 9}, true
	h.key("c")
	h.typeText("Check this")
	f.version = "v2"
	h.s.Reload(nil)
	h.until("v2", func() bool { return h.s.version == "v2" && h.s.doc != nil })
	h.typeText(" again")
	h.key("enter")
	if items := h.s.notes.items; len(items) != 1 || items[0].Text != "Check this again" {
		t.Fatalf("notes %+v, notice %q", items, h.s.notice)
	}
}

// Notes move with a renamed file, and notes that were saved for one version
// of a file belong to the file from then on.
func TestNotesKeepTheirFile(t *testing.T) {
	f := newNoteShelf(t)
	h := f.open("/book.pdf")
	f.run()
	h.key("b")
	h.s.Rename("/thesis.pdf")
	f.settle()
	h.s.Close()
	h = f.open("/thesis.pdf")
	f.run()
	if h.s.pageBookmark() == nil {
		t.Fatal("the renamed file lost its notes")
	}
	h.s.Close()
	h = f.open("/book.pdf")
	f.run()
	if h.s.pageBookmark() != nil {
		t.Fatal("the old name kept the notes")
	}
	h.s.Close()

	saved := `[{"Kind":"Bookmark","Page":0,"X":0,"Y":0,"ID":"n1"}]`
	if err := f.profile.Save(t.Context(), noteKey("/older.pdf", "v1"), 0, []byte(saved)); err != nil {
		t.Fatal(err)
	}
	h = f.open("/older.pdf")
	f.run()
	if h.s.pageBookmark() == nil {
		t.Fatal("notes from before were not found")
	}
	h.s.Close()
	f.version = "v2"
	h = f.open("/older.pdf")
	f.run()
	if h.s.pageBookmark() == nil {
		t.Fatal("notes from before did not stay with the file")
	}
}

func BenchmarkSavedHighlightViewport(b *testing.B) {
	s := &Screen{notes: &notebook{pages: map[int][]*annotation{}}, layout: docLayout{pages: make([]pageBox, 10000), scale: 1}, pageMarks: map[int][]mark{}}
	for i := range s.layout.pages {
		s.layout.pages[i] = pageBox{y: i * 900, w: 600, h: 800}
		s.notes.pages[i] = []*annotation{{Kind: highlightNote, Page: i, Boxes: []pdfdoc.Box{{X0: 10, Y0: 18, X1: 410, Y1: 41}}}}
	}
	r := image.Rect(0, 0, 600, 300)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if len(s.tileMarks(r)) != 1 {
			b.Fatal("missing annotation")
		}
	}
}

func TestAnnotationMultiPageCommentAndMove(t *testing.T) {
	h := mount(t, testpdf.Book(4).Bytes(), 50, 45)
	s := h.s
	s.SetImageGraphics(tea.ImageKitty, 8, 16)
	h.opened()
	h.until("two pages", func() bool { return s.texts[0] != nil && s.texts[1] != nil && h.visibleTilesDrawn() })
	h.paint()
	s.selFrom, s.selTo, s.hasSel = textPos{1, 7}, textPos{0, len(s.texts[0].text.Text) - 11}, true
	h.key("c")
	h.typeText("See both pages")
	h.key("enter")
	if len(s.savedMarks(0)) == 0 || len(s.savedMarks(1)) == 0 || s.notes.items[0].Text != "See both pages" {
		t.Fatal("a multi-page comment lost part of the selection")
	}
	h.send(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	if len(s.notes.pages) != 0 {
		t.Fatal("Undo left a partial selection")
	}
	h.key("x")
	h.key("enter")
	h.typeText("Original")
	h.key("enter")
	h.paint()
	if len(s.noteHits) == 0 {
		t.Fatal("no editable text box")
	}
	hit := s.noteHits[0]
	choose := func(label string) {
		t.Helper()
		res := h.send(tea.MouseClickMsg{X: hit.rect.X, Y: hit.rect.Y, Button: tea.MouseLeft})
		if res.Action == nil {
			t.Fatal("missing note menu")
		}
		menu := res.Action.Payload.(NotesMenu)
		for _, item := range menu.Menu.Sections[0].Items {
			if item.Label == label {
				item.Action()
				return
			}
		}
		t.Fatal(label)
	}
	choose("Edit")
	h.typeText("Changed")
	h.key("esc")
	if s.notes.items[0].Text != "Original" {
		t.Fatal("escape changed note")
	}
	h.paint()
	if len(s.noteHits) == 0 || hit.rect != s.noteHits[0].rect {
		t.Fatal("editing a visible text box moved the page")
	}
	hit = s.noteHits[0]
	choose("Move")
	h.send(tea.MouseClickMsg{X: 12, Y: 7, Button: tea.MouseLeft})
	h.paint()
	if len(s.noteHits) == 0 || s.noteHits[0].rect.X != 12 || s.noteHits[0].rect.Y != 7 {
		t.Fatal("box did not follow new page point")
	}
}
