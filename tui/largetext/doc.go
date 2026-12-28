// Package largetext holds a text file of any size for editing. Only the
// parts of the file in use are in memory: the file is read in pages, and
// edits are kept as a list of pieces of the file and of new text. The
// document shows one part of the text at a time as a textsource.Window.
package largetext

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"
	"unicode/utf8"

	"crude/core/coreprotocol"
	"crude/text/fileindex"
	"crude/text/textencoding"
	"crude/tui/textsource"
	"crude/types/usertext"
	"crude/workspace/document"
)

const (
	// PageSize is the size of one read from the file.
	PageSize = coreprotocol.MaxRangeRead
	// partSize is how much of the text the view lays out at a time.
	partSize = textsource.WindowBytes
	// maxPages is how many pages stay in memory.
	maxPages = MaxCopy/PageSize + 1
	// maxUndo is how many edits undo goes back.
	maxUndo = 2000
	// coalesce is how soon a typed character joins the edit before it in
	// one undo step.
	coalesce = time.Second
)

// ErrBusy is the error of a change while the document reads or saves.
var ErrBusy error = Message("Wait until the file finishes loading or saving.")

// ErrTooLarge is the error of a file that no large tab can show.
var ErrTooLarge error = Message("The file is too large for the editor.")

// Message is an error whose text is a full sentence for the user.
type Message string

func (m Message) Error() string { return string(m) }

// UserText marks the document owner's messages as safe to show in notices.
func (m Message) UserText() string { return string(m) }

// piece is a run of the file or of the added text.
type piece struct {
	add    bool
	off, n int64
}

// state is what undo restores.
type state struct {
	at, remove    int64 // replace this logical range with pieces
	pieces        []piece
	length        int64
	anchor, caret int64
}

type page struct {
	data []byte
	used uint64
}

// Doc is a large text file open for editing. It is owned by one goroutine.
type Doc struct {
	path     string
	external bool
	version  string
	prefix   string
	size     int64 // the size of the file on the disk

	pages    map[int64]*page
	tick     uint64
	wanted   map[int64]bool
	inflight map[int64]bool

	pieces []piece
	add    []byte
	length int64

	undo, redo []state
	lastEdit   time.Time
	joinable   bool

	// The part on show: text is the bytes from start.
	start         int64
	text          []byte
	rev           uint64
	stale         bool  // the text changed and the part waits for pages
	want          int64 // the offset the next part must hold, or -1
	jump          int64 // the offset the caret goes to when ready, or -1
	jumpAnchor    int64
	anchor, caret int64

	syntax      fileindex.Syntax
	index       []fileindex.Checkpoint
	resume      Continuation
	definitions []fileindex.Definition
	ends        []int64 // cumulative newline counts, one per indexed disk page
	seek        *lineSeek
	pivot       *fileindex.Checkpoint // exact line known at the last requested landing
	// startLine is the line where the part starts, when lineKnown.
	startLine int64
	lineKnown bool
	find      *findState
	saving    *Save
	err       error
	notify    func()
}

// CheckFirstPage distinguishes unsupported content from a size routing decision.
func CheckFirstPage(first coreprotocol.FileRange) error {
	if len(first.Data) != int(min(first.Total, int64(PageSize))) || first.Offset != 0 || first.Version == "" {
		return ErrChanged
	}
	unsupported := func(reason string) error {
		return coreprotocol.NewFault(coreprotocol.FaultFileNotEditable, usertext.InputError(reason))
	}
	data := first.Data
	if enc, _ := textencoding.DetectBOM(data); enc != textencoding.UTF8 && enc != textencoding.UTF8BOM {
		return unsupported("Large text files must use UTF-8. Save a UTF-8 copy to open it.")
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return unsupported("Crude does not support this binary file.")
	}
	// A page may end in the middle of a valid UTF-8 sequence.
	if int64(len(data)) < first.Total {
		for i := max(0, len(data)-utf8.UTFMax+1); i < len(data); i++ {
			if utf8.RuneStart(data[i]) && !utf8.FullRune(data[i:]) {
				data = data[:i]
				break
			}
		}
	}
	if !utf8.Valid(data) {
		return unsupported("Crude does not support this file as UTF-8 text.")
	}
	return nil
}

// Prefix identifies the beginning of a growing file for viewport recovery.
// This hint must never authorize edits or a save on a new revision.
func (d *Doc) Prefix() string { return d.prefix }

// Open returns a document for a file from its first page. syntax is how
// the file's blocks start, which decides where a part can start.
func Open(first coreprotocol.FileRange, external bool, syntax fileindex.Syntax) *Doc {
	d := &Doc{path: first.Path, external: external, version: first.Version, size: first.Total, syntax: syntax,
		pages: map[int64]*page{}, wanted: map[int64]bool{}, inflight: map[int64]bool{}, want: -1, jump: -1, lineKnown: true}
	if first.Total > 0 {
		d.pieces = []piece{{off: 0, n: first.Total}}
	}
	sum := sha256.Sum256(first.Data[:min(4096, len(first.Data))])
	d.prefix = hex.EncodeToString(sum[:])
	d.length = first.Total
	d.storePage(first.Offset, first.Data)
	d.want = 0
	d.refresh()
	return d
}

// SetNotify sets a function that runs when the document starts to want
// pages that are not asked for yet. It runs on the owner's goroutine and
// must not call back into the document.
func (d *Doc) SetNotify(fn func()) { d.notify = fn }

// Path is the file's path.
func (d *Doc) Path() string { return d.path }

// External reports whether the file is outside the workspace.
func (d *Doc) External() bool { return d.external }

// Version is the version of the file on the disk.
func (d *Doc) Version() string { return d.version }

// Len is the length of the text.
func (d *Doc) Len() int64 { return d.length }

// Dirty reports whether the text has changes that are not saved.
func (d *Doc) Dirty() bool {
	// Saving remaps the written pieces to one run of the new file. Undo
	// restores the same runs, even across a save or a branched redo.
	if d.length != d.size {
		return true
	}
	if d.size == 0 {
		return false
	}
	return len(d.pieces) != 1 || d.pieces[0] != (piece{n: d.size})
}

// Err is the error that stopped the document, or nil.
func (d *Doc) Err() error { return d.err }

// Saving reports whether a save is running.
func (d *Doc) Saving() bool { return d.saving != nil }

// Loading reports whether the document waits for pages.
func (d *Doc) Loading() bool { return d.seek != nil || d.stale || d.want >= 0 || d.jump >= 0 }

// --- textsource.Window ---

// IsOpen reports true: a document is open from the start.
func (d *Doc) IsOpen() bool { return true }

// ReadOnly reports whether the text cannot change now.
func (d *Doc) ReadOnly() bool {
	return d.seek != nil || d.stale || d.jump >= 0 || d.Saving() || d.err != nil
}

// Revision changes each time the part on show changes.
func (d *Doc) Revision() uint64 { return d.rev }

// SourceBytes is the part on show.
func (d *Doc) SourceBytes() []byte { return d.text }

// Span is where the part starts and the length of the text.
func (d *Doc) Span() (start, total int64) { return d.start, d.length }

// CaretOffsets is the selection in the part on show.
func (d *Doc) CaretOffsets() (anchor, caret int) { return d.local(d.anchor), d.local(d.caret) }

// Caret is the selection in the whole text.
func (d *Doc) Caret() (anchor, caret int64) { return d.anchor, d.caret }

// StartLine is the line where the part on show starts, when it is known.
func (d *Doc) StartLine() (int64, bool) { return d.startLine, d.lineKnown }

// Syntax is how the file's blocks start.
func (d *Doc) Syntax() fileindex.Syntax { return d.syntax }

func (d *Doc) local(off int64) int {
	return int(max(0, min(off-d.start, int64(len(d.text)))))
}

// PlaceCaret moves the caret to an offset in the part on show.
func (d *Doc) PlaceCaret(offset int, extend bool) {
	d.caret = d.start + int64(max(0, min(offset, len(d.text))))
	if !d.stale {
		d.CancelReach()
	}
	if !extend {
		d.anchor = d.caret
	}
	d.joinable = false
}

// SelectOffsets selects from anchor to caret in the part on show.
func (d *Doc) SelectOffsets(anchor, caret int) {
	d.PlaceCaret(anchor, false)
	d.PlaceCaret(caret, true)
}

// CancelReach drops only an uncommitted navigation. The page cache remains
// usable. Never abandon the refresh that publishes an edit or undo.
func (d *Doc) CancelReach() {
	if !d.stale && d.Loading() {
		d.seek, d.pivot = nil, nil
		d.jump, d.want = -1, -1
		clear(d.wanted)
	}
}

// Reach asks for a part that holds offset.
func (d *Doc) Reach(offset int64) {
	if d.stale || d.jump >= 0 || d.seek != nil {
		return
	}
	d.want = max(0, min(offset, d.length))
	d.refresh()
}

// Jump moves the caret to offset when its part is ready.
func (d *Doc) Jump(offset int64) {
	d.JumpSelect(offset, offset)
}

// JumpSelect selects from anchor to caret, offsets in the whole text, when
// their part is ready.
func (d *Doc) JumpSelect(anchor, caret int64) {
	d.CancelReach()
	d.joinable = false
	anchor, caret = max(0, min(anchor, d.length)), max(0, min(caret, d.length))
	if caret >= d.start && caret <= d.start+int64(len(d.text)) && !d.stale {
		d.placeJump(anchor, caret)
		d.jump, d.want = -1, -1
		return
	}
	d.jump, d.want = caret, caret
	d.jumpAnchor = anchor
	d.refresh()
}

// placeJump keeps a byte-ratio landing from splitting a UTF-8 character.
func (d *Doc) placeJump(anchor, caret int64) {
	single := anchor == caret
	for i := caret - d.start; i > 0 && i < int64(len(d.text)) && !utf8.RuneStart(d.text[i]); i-- {
		caret--
	}
	if single {
		anchor = caret
	}
	d.anchor, d.caret = anchor, caret
}

// ReplaceSources applies edits to the part on show and moves the caret
// there; a caret below zero keeps it.
func (d *Doc) ReplaceSources(edits []document.Edit, caret int) error {
	if d.ReadOnly() {
		return ErrBusy
	}
	if len(edits) == 0 {
		return nil
	}
	sorted := slices.Clone(edits)
	slices.SortFunc(sorted, func(a, b document.Edit) int { return a.Start - b.Start })
	prev := 0
	var inserted int64
	for _, e := range sorted {
		if e.Start < prev || e.End < e.Start || e.End > len(d.text) {
			return document.ErrRevision
		}
		prev = e.End
		inserted += int64(len(e.Text))
	}
	if len(sorted) == 1 {
		e := sorted[0]
		if string(d.text[e.Start:e.End]) == e.Text {
			if caret >= 0 {
				d.PlaceCaret(caret, false)
			}
			return nil
		}
		// A large paste belongs in the piece list, not in the window
		// being reparsed on every subsequent keystroke.
		if len(d.text)+len(e.Text)-(e.End-e.Start) > 2*partSize && caret == e.Start+len(e.Text) {
			return d.replaceFar(d.start+int64(e.Start), d.start+int64(e.End), e.Text)
		}
	}
	if !d.fitsSave(inserted, len(sorted)) {
		return ErrSaveFirst
	}
	d.record(sorted)
	text := make([]byte, 0, len(d.text)+len(sorted[0].Text))
	at := 0
	for _, e := range sorted {
		text = append(text, d.text[at:e.Start]...)
		text = append(text, e.Text...)
		at = e.End
	}
	text = append(text, d.text[at:]...)
	for _, e := range slices.Backward(sorted) {
		d.replace(d.start+int64(e.Start), d.start+int64(e.End), e.Text)
	}
	d.text = text
	d.rev++
	if caret >= 0 {
		d.caret = d.start + int64(max(0, min(caret, len(text))))
		d.anchor = d.caret
	} else {
		d.anchor, d.caret = d.shift(d.anchor, sorted), d.shift(d.caret, sorted)
	}
	return nil
}

// shift moves a text offset past edits of the part on show.
func (d *Doc) shift(off int64, edits []document.Edit) int64 {
	out := off
	for _, e := range edits {
		s, en := d.start+int64(e.Start), d.start+int64(e.End)
		switch {
		case off >= en:
			out += int64(len(e.Text)) - (en - s)
		case off > s:
			out += s - off + int64(len(e.Text))
		}
	}
	return out
}

// record keeps the state before an edit for undo. Typing joins one step.
func (d *Doc) record(edits []document.Edit) {
	now := time.Now()
	typed := len(edits) == 1 && edits[0].Start == edits[0].End && len(edits[0].Text) <= 8 &&
		!bytes.ContainsRune([]byte(edits[0].Text), '\n')
	lo, hi := d.start+int64(edits[0].Start), d.start+int64(edits[len(edits)-1].End)
	if typed && d.joinable && len(d.undo) > 0 && now.Sub(d.lastEdit) < coalesce && lo == d.caret && lo == d.undo[len(d.undo)-1].at+d.undo[len(d.undo)-1].remove {
		d.undo[len(d.undo)-1].remove += int64(len(edits[0].Text))
		d.lastEdit = now
		return
	}
	n := hi - lo
	for _, e := range edits {
		n += int64(len(e.Text) - (e.End - e.Start))
	}
	d.pushUndo(lo, hi, n)
	d.joinable, d.lastEdit = typed, now
}

func (d *Doc) pushUndo(lo, hi, remove int64) {
	d.undo = append(d.undo, d.snapshot(lo, hi, remove))
	if len(d.undo) > maxUndo {
		d.undo = slices.Delete(d.undo, 0, len(d.undo)-maxUndo)
	}
	clear(d.redo)
	d.redo = d.redo[:0]
}

// Save only the inverse splice. An insertion retains no old pieces, even
// when the file already has tens of thousands of separate edited runs.
func (d *Doc) snapshot(lo, hi, remove int64) state {
	return state{at: lo, remove: remove, pieces: d.runs(nil, lo, hi), length: d.length, anchor: d.anchor, caret: d.caret}
}

func (d *Doc) runs(dst []piece, lo, hi int64) []piece {
	if lo >= hi {
		return dst
	}
	var pos int64
	for _, p := range d.pieces {
		next := pos + p.n
		if next > lo {
			start := max(pos, lo)
			dst = append(dst, piece{add: p.add, off: p.off + start - pos, n: min(next, hi) - start})
		}
		if next >= hi {
			break
		}
		pos = next
	}
	return dst
}

// Undo takes back the last edit. It reports whether there was one.
func (d *Doc) Undo() bool { return d.step(&d.undo, &d.redo) }

// Redo makes an edit that undo took back again.
func (d *Doc) Redo() bool { return d.step(&d.redo, &d.undo) }

func (d *Doc) step(from, to *[]state) bool {
	if d.ReadOnly() || len(*from) == 0 {
		return false
	}
	s := (*from)[len(*from)-1]
	*from = (*from)[:len(*from)-1]
	end := s.at + s.remove
	*to = append(*to, d.snapshot(s.at, end, s.length-(d.length-s.remove)))
	out := d.runs(make([]piece, 0, len(d.pieces)+len(s.pieces)+1), 0, s.at)
	out = append(out, s.pieces...)
	out = d.runs(out, end, d.length)
	if s.at < d.start {
		d.lineKnown = false
	}
	d.pivot = nil
	d.pieces, d.length = mergePieces(out), s.length
	d.joinable = false
	d.jumpAnchor = s.anchor
	d.jump, d.want, d.stale = s.caret, s.caret, true
	d.refresh()
	return true
}

// replace changes the text from s to e into text.
func (d *Doc) replace(s, e int64, text string) {
	d.pivot = nil
	if s < d.start {
		// The lines before the part changed.
		d.lineKnown = false
	}
	out := d.runs(make([]piece, 0, len(d.pieces)+2), 0, s)
	if text != "" {
		out = append(out, piece{add: true, off: int64(len(d.add)), n: int64(len(text))})
		d.add = append(d.add, text...)
	}
	out = d.runs(out, e, d.length)
	d.pieces = mergePieces(out)
	d.length += int64(len(text)) - (e - s)
}

// mergePieces joins pieces that follow on from each other.
func mergePieces(in []piece) []piece {
	out := in[:0]
	for _, p := range in {
		if p.n == 0 {
			continue
		}
		if n := len(out); n > 0 && out[n-1].add == p.add && out[n-1].off+out[n-1].n == p.off {
			out[n-1].n += p.n
			continue
		}
		out = append(out, p)
	}
	return out
}
