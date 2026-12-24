package pdfview

import (
	"fmt"
	"strings"
	"unicode"
)

// A mark on text belongs to its words, not to a place on the paper. When the
// file changes, for example after a new build of a paper, a worker looks for
// the words of each mark in the new pages and moves the mark there. The
// profile keeps a fingerprint of the words, never the words. A mark whose
// words are gone stays in the list, off the page, and comes back with them.

// followReach is how many pages away a mark may move, each way.
const followReach = 40

// followed is the result of a worker: marks to replace, by their old value.
type followed struct {
	version string
	moved   map[*annotation]*annotation
}

// followNotes looks for the marks that are not checked in the open version.
func (s *Screen) followNotes() {
	b, r := s.notes, s.renderer
	if b == nil || !b.ready || r == nil || s.version == "" {
		return
	}
	var stale []*annotation
	for _, n := range b.items {
		if n.marksText() && n.Seen != s.version {
			stale = append(stale, n)
		}
	}
	if len(stale) == 0 {
		return
	}
	doc, version, pages, owner, post := s.doc, s.version, len(s.info.Pages), s, s.post
	go func() {
		if moved := r.follow(stale, version, pages); r.ctx.Err() == nil {
			post(Msg{owner: owner, doc: doc, followed: &followed{version, moved}})
		}
	}()
}

func (n *annotation) marksText() bool { return n.End > n.Start }

// follow finds each mark in the pages, the nearest place first. Pages that
// were added or removed move all later marks alike, so the search starts from
// where the mark before was found.
func (r *renderer) follow(stale []*annotation, version string, pages int) map[*annotation]*annotation {
	moved := make(map[*annotation]*annotation, len(stale))
	shift := 0
	for _, old := range stale {
		next := *old
		next.Seen, next.Lost = version, true
		for i := range 2*followReach + 1 {
			page := old.Page + shift + (i+1)/2
			if i%2 == 0 {
				page = old.Page + shift - i/2
			}
			if page < 0 || page >= pages {
				continue
			}
			found, print := r.findMark(old, page)
			if r.ctx.Err() != nil {
				return nil
			}
			if found == nil {
				continue
			}
			next.Page, next.X, next.Y = found.Page, found.X, found.Y
			next.Boxes, next.Start, next.End = found.Boxes, found.Start, found.End
			next.Print, next.Lost = print, false
			shift = page - old.Page
			break
		}
		moved[old] = &next
	}
	return moved
}

// findMark returns the words of a mark on one page.
func (r *renderer) findMark(n *annotation, page int) (*annotation, string) {
	text, err := r.loadText(r.ctx, page)
	if err != nil || text == nil {
		return nil, ""
	}
	start, end := flatToPDF(text.Text, n.Start), flatToPDF(text.Text, n.End)
	if n.Print == "" {
		// Saved for this exact file before marks had a fingerprint.
		if page != n.Page {
			return nil, ""
		}
		return highlightRange(page, text, start, end), textPrint(text.Text[start:end])
	}
	at, to, ok := findPrint(text.Text, n.Print, start)
	if !ok {
		return nil, ""
	}
	return highlightRange(page, text, at, to), n.Print
}

// The fingerprint of a text ignores where its lines break: it has the count
// and a rolling hash of the characters that are not spaces or hyphens.
const printBase = 1_000_003

func printed(c rune) bool {
	return !unicode.IsSpace(c) && !strings.ContainsRune("-\u00ad\u2010", c) && !unicode.IsControl(c)
}

func textPrint(text []rune) string {
	count, sum := 0, uint64(0)
	for _, c := range text {
		if printed(c) {
			count, sum = count+1, sum*printBase+uint64(c)
		}
	}
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("%d.%x", count, sum)
}

// findPrint returns the runes of text with the fingerprint, nearest to near.
func findPrint(text []rune, print string, near int) (start, end int, ok bool) {
	var count int
	var want uint64
	if n, _ := fmt.Sscanf(print, "%d.%x", &count, &want); n != 2 || count <= 0 || count > len(text) {
		return 0, 0, false
	}
	first := uint64(1) // the weight of the character that leaves the window
	for range count - 1 {
		first *= printBase
	}
	at := make([]int, 0, len(text)) // where each counted character is
	sum, best := uint64(0), -1
	for i, c := range text {
		if !printed(c) {
			continue
		}
		if len(at) >= count {
			sum -= uint64(text[at[len(at)-count]]) * first
		}
		at, sum = append(at, i), sum*printBase+uint64(c)
		if len(at) < count || sum != want {
			continue
		}
		if from := at[len(at)-count]; best < 0 || distance(from, near) < distance(start, near) {
			best, start, end = 0, from, i+1
		}
	}
	return start, end, best == 0
}

func distance(a, b int) int { return max(a-b, b-a) }

// follow installs the marks that a worker found. It is no edit: Undo keeps
// its steps, which refer to the marks where they are now.
func (b *notebook) follow(moved map[*annotation]*annotation) {
	swap := func(notes []*annotation) (changed bool) {
		for i, n := range notes {
			if next := moved[n]; next != nil {
				notes[i], changed = next, true
			}
		}
		return changed
	}
	items := append([]*annotation(nil), b.items...) // a save may read the old list
	if !swap(items) {
		return
	}
	b.items = items
	for _, steps := range [][]noteEdit{b.undo, b.redo} {
		for _, e := range steps {
			swap(e.before)
			swap(e.after)
		}
	}
	b.indexPages()
	b.version++
	b.save()
	for s := range b.views {
		for _, held := range []**annotation{&s.editing, &s.originalNote, &s.moving} {
			if next := moved[*held]; next != nil {
				*held = next
			}
		}
		s.notesChanged()
	}
}
