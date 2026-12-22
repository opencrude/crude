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
		if !menu.Current() || len(menu.Menu.Sections) != 2 || len(menu.Menu.Sections[1].Items) != 4 {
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

func TestNotesSaveAcrossCloseAndRejectReplacement(t *testing.T) {
	store, err := clientstate.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a, err := store.Acquire(t.Context(), "terminal", clientstate.AcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	profile := clientstate.DocumentNotes{Store: store, Attachment: a, Workspace: "project"}
	l := NewLibrary()
	defer l.Close()
	var work []tea.Cmd
	open := func(version string) *harness {
		in := make(inbox, 1024)
		s := l.NewScreen(nil, "pdf", "book.pdf", func(context.Context) (pdfdoc.Source, func(), error) {
			return stampedBook{bytes.NewReader(testpdf.Book(3).Bytes()), version}, nil, nil
		}, in.post)
		s.BindNotes("/book.pdf", profile, func(cmd tea.Cmd) { work = append(work, cmd) })
		h := &harness{t: t, s: s, host: ui.NewHost(nil, s), in: in, w: 52, h: 15}
		h.host.Resize(h.w, h.h)
		h.host.Layout()
		h.host.Focus(s.ID())
		h.opened()
		t.Cleanup(s.Close)
		return h
	}
	run := func() {
		t.Helper()
		cmd := work[0]
		work = work[1:]
		if !l.ApplyNotes(cmd().(NoteResult)) {
			t.Fatal("lost storage completion")
		}
	}
	h := open("v1")
	run()
	split := open("v1")
	h.key("b")
	if split.s.pageBookmark() == nil {
		t.Fatal("split diverged")
	}
	h.key("b")
	h.key("b")
	if len(work) != 1 {
		t.Fatal("rapid edits started parallel saves")
	}
	split.s.Close()
	h.s.Close()
	run()
	h = open("v1")
	run()
	if h.s.pageBookmark() == nil {
		t.Fatal("saved bookmark lost")
	}
	h.s.Close()
	h = open("v2")
	run()
	if h.s.pageBookmark() != nil {
		t.Fatal("different version inherited bookmark")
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
