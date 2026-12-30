package editor

import (
	"bytes"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"crude/text/textdiff"
	"crude/tui/cell"
	"crude/tui/ui"
	"crude/workspace/document"
)

type GitLineKind uint8

const (
	GitLineUnchanged GitLineKind = iota
	GitLineAdded
	GitLineModified
	GitLineConflict
)

type GitBlameLine struct {
	Line                           int
	Hash, ShortHash, Author, Email string
	Recency                        float32 // 0 at the oldest commit in this file, 1 at the newest
	When                           time.Time
	Subject                        string
	Uncommitted                    bool
}

// SetGitAnnotation publishes an immutable HEAD baseline and revision-bound blame.
// Background refreshes of the same HEAD never replace the live hunk projection.
// Linked views share the primary's projection.
func (e *Editor) SetGitAnnotation(sourceRevision uint64, head string, hunks []textdiff.Hunk, blame []GitBlameLine, conflicted bool) {
	if e == nil || e.buf == nil {
		return
	}
	e = e.Primary()
	e.gitBlame = blame
	e.gitBlameHunks = append([]textdiff.Hunk(nil), hunks...)
	e.gitConflicted = conflicted
	if e.gitLoaded && e.gitHead == head {
		e.remapGitProjection()
		return
	}
	e.buf.ensureCache()
	e.gitHead = head
	e.gitHeadLines = textdiff.Lines(head)
	e.gitLoaded = true
	if sourceRevision == e.Revision() {
		e.gitHunks = append([]textdiff.Hunk(nil), hunks...)
	} else {
		e.gitHunks = textdiff.ContentHunks(head, string(e.buf.cachedBytes))
	}
	e.gitSnapshot = e.buf.snapshotText()
	e.gitLineOffsets = e.buf.lineOffsets
	e.gitRevision = e.Revision()
}

func (e *Editor) ClearGitAnnotation() {
	e.gitHead = ""
	e.gitHeadLines = nil
	e.gitHunks = nil
	e.gitBlame = nil
	e.gitBlameHunks = nil
	e.gitSnapshot = textSnapshot{}
	e.gitLineOffsets = nil
	e.gitLoaded = false
	e.gitConflicted = false
	e.gitRevision = 0
}

// remapGitProjection re-diffs only the exact changed line window plus touching
// hunks and one unchanged anchor on either side. Immutable piece spans locate
// the window without scanning the document or replaying a bounded edit log.
// Paint, inspection and navigation consume this same truthful projection.
func (e *Editor) remapGitProjection() {
	e = e.Primary()
	if e == nil || !e.gitLoaded || e.gitRevision == e.Revision() {
		return
	}
	e.buf.ensureCache()
	current := e.buf.snapshotText()
	prefix, suffix := e.gitSnapshot.matchingEdges(current)
	defer func() { e.gitSnapshot = current; e.gitLineOffsets = e.buf.lineOffsets; e.gitRevision = e.Revision() }()
	if prefix == current.size && prefix == e.gitSnapshot.size {
		return
	}
	oldOffsets, newOffsets := e.gitLineOffsets, e.buf.lineOffsets
	lineAt := func(offsets []int, offset int) int {
		return max(0, sort.Search(len(offsets), func(i int) bool { return offsets[i] > offset })-1)
	}
	lineCount := func(offsets []int, size int) int {
		count := len(offsets)
		if count > 0 && offsets[count-1] == size {
			count--
		}
		return count
	}
	oldCount, newCount := lineCount(oldOffsets, e.gitSnapshot.size), lineCount(newOffsets, current.size)
	from := max(0, min(oldCount, lineAt(oldOffsets, prefix))-1)
	to := min(oldCount, lineAt(oldOffsets, e.gitSnapshot.size-suffix)+2)
	first, deltaBefore := 0, 0
	for first < len(e.gitHunks) && e.gitHunks[first].NewStart+len(e.gitHunks[first].NewLines) < from {
		h := e.gitHunks[first]
		deltaBefore += len(h.OldLines) - len(h.NewLines)
		first++
	}
	last := first
	for last < len(e.gitHunks) && e.gitHunks[last].NewStart <= to {
		h := e.gitHunks[last]
		from = min(from, h.NewStart)
		to = max(to, h.NewStart+len(h.NewLines))
		last++
	}
	for first > 0 && e.gitHunks[first-1].NewStart+len(e.gitHunks[first-1].NewLines) >= from {
		first--
		h := e.gitHunks[first]
		deltaBefore -= len(h.OldLines) - len(h.NewLines)
		from = min(from, h.NewStart)
	}
	headFrom, headTo := from+deltaBefore, to+deltaBefore
	for i := first; i < last; i++ {
		headTo += len(e.gitHunks[i].OldLines) - len(e.gitHunks[i].NewLines)
	}
	delta := newCount - oldCount
	newTo := to + delta
	if headFrom < 0 || headTo < headFrom || headTo > len(e.gitHeadLines) || from < 0 || newTo < from || newTo > newCount {
		// An externally supplied annotation cannot establish this range. Rebuild
		// from the authoritative baseline rather than inventing a local marker.
		e.gitHunks = textdiff.ContentHunks(e.gitHead, string(e.buf.cachedBytes))
		return
	}
	byteAt := func(line int) int {
		if line >= len(newOffsets) {
			return current.size
		}
		return newOffsets[line]
	}
	changed := textdiff.ContentHunks(strings.Join(e.gitHeadLines[headFrom:headTo], ""), string(e.buf.cachedBytes[byteAt(from):byteAt(newTo)]))
	next := make([]textdiff.Hunk, 0, first+len(changed)+len(e.gitHunks)-last)
	next = append(next, e.gitHunks[:first]...)
	for _, h := range changed {
		h.OldStart += headFrom
		h.NewStart += from
		next = append(next, h)
	}
	for _, h := range e.gitHunks[last:] {
		h.NewStart += delta
		next = append(next, h)
	}
	e.gitHunks = next
}

func (e *Editor) gitKindAt(line int) GitLineKind {
	e = e.Primary()
	if e == nil || !e.gitLoaded || line < 0 {
		return GitLineUnchanged
	}
	e.remapGitProjection()
	index := sort.Search(len(e.gitHunks), func(i int) bool { return e.gitHunks[i].NewStart > line }) - 1
	if index >= 0 {
		h := e.gitHunks[index]
		offset := line - h.NewStart
		if offset >= 0 && offset < len(h.NewLines) {
			if e.gitConflicted {
				return GitLineConflict
			}
			if offset < len(h.OldLines) {
				return GitLineModified
			}
			return GitLineAdded
		}
	}
	return GitLineUnchanged
}

func (e *Editor) gitDeletionMarkerAt(line, lineCount int) rune {
	e = e.Primary()
	e.remapGitProjection()
	if !e.gitLoaded {
		return ' '
	}
	for _, h := range e.gitHunks {
		if len(h.OldLines) <= len(h.NewLines) {
			continue
		}
		boundary := h.NewStart + len(h.NewLines)
		if boundary >= lineCount {
			if lineCount > 0 && line == lineCount-1 {
				return '▁'
			}
			continue
		}
		if line == boundary {
			return '▔'
		}
	}
	return ' '
}

// GitHunkAtLine returns the hunk that covers a line, with its index.
func (e *Editor) GitHunkAtLine(line int) (textdiff.Hunk, int, bool) {
	if e == nil {
		return textdiff.Hunk{}, -1, false
	}
	e = e.Primary()
	e.remapGitProjection()
	for index, h := range e.gitHunks {
		end := h.NewStart + len(h.NewLines)
		if line >= h.NewStart && line < end {
			return h, index, true
		}
		if len(h.OldLines) > len(h.NewLines) && (line == end || (end >= e.LineCount() && line == e.LineCount()-1)) {
			return h, index, true
		}
	}
	return textdiff.Hunk{}, -1, false
}

// GitHunks returns the working tree hunks in document order.
func (e *Editor) GitHunks() []textdiff.Hunk {
	if e == nil {
		return nil
	}
	e = e.Primary()
	e.remapGitProjection()
	return e.gitHunks
}

// RevertChange puts the committed lines of one change back in the text. It is
// one edit, so Undo brings the change back.
func (e *Editor) RevertChange(revision uint64, hunk textdiff.Hunk) error {
	at := func(line int) int {
		if line >= e.LineCount() {
			return len(e.buf.cachedBytes)
		}
		return e.buf.positionToOffset(Position{Line: line})
	}
	text := strings.Join(hunk.OldLines, "")
	if !bytes.Contains(e.buf.cachedBytes, []byte("\r\n")) {
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	start, end := at(hunk.NewStart), at(hunk.NewStart+len(hunk.NewLines))
	if text != "" && end < len(e.buf.cachedBytes) && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return e.ApplySourceEdits(revision, []document.Edit{{Start: start, End: end, Text: text}})
}

func (e *Editor) NextChange(line, direction int) (int, bool) {
	hunks := e.GitHunks()
	if len(hunks) == 0 {
		return 0, false
	}
	if direction > 0 {
		for _, h := range hunks {
			if h.NewStart > line {
				return min(h.NewStart, e.LineCount()-1), true
			}
		}
		return min(hunks[0].NewStart, e.LineCount()-1), true
	}
	for _, hunk := range slices.Backward(hunks) {
		if hunk.NewStart < line {
			return min(hunk.NewStart, e.LineCount()-1), true
		}
	}
	return min(hunks[len(hunks)-1].NewStart, e.LineCount()-1), true
}

// Map unchanged live rows through HEAD into the blame snapshot. Edits never
// shift an entire per-line blame array on the UI thread.
func (e *Editor) BlameAtLine(line int) (GitBlameLine, bool) {
	if e == nil || line < 0 {
		return GitBlameLine{}, false
	}
	e = e.Primary()
	if e.gitKindAt(line) != GitLineUnchanged {
		return GitBlameLine{Line: line + 1, Uncommitted: true}, true
	}
	headLine := line
	index := sort.Search(len(e.gitHunks), func(i int) bool { return e.gitHunks[i].NewStart > line }) - 1
	if index >= 0 {
		h := e.gitHunks[index]
		headLine = h.OldStart + len(h.OldLines) + line - h.NewStart - len(h.NewLines)
	}
	sourceLine := headLine
	index = sort.Search(len(e.gitBlameHunks), func(i int) bool { return e.gitBlameHunks[i].OldStart > headLine }) - 1
	if index >= 0 {
		h := e.gitBlameHunks[index]
		if headLine < h.OldStart+len(h.OldLines) {
			return GitBlameLine{}, false
		}
		sourceLine = h.NewStart + len(h.NewLines) + headLine - h.OldStart - len(h.OldLines)
	}
	index = sort.Search(len(e.gitBlame), func(i int) bool { return e.gitBlame[i].Line >= sourceLine+1 })
	if index < len(e.gitBlame) && e.gitBlame[index].Line == sourceLine+1 {
		b := e.gitBlame[index]
		b.Line = line + 1
		return b, true
	}
	return GitBlameLine{}, false
}

func (e *Editor) CursorBlameSummary() string {
	if e == nil {
		return ""
	}
	b, ok := e.BlameAtLine(e.cursor.Line)
	if !ok {
		return ""
	}
	if b.Uncommitted {
		return "Not committed yet"
	}
	if b.Author == "" {
		return ""
	}
	when := ui.RelativeAge(b.When, time.Now())
	if b.ShortHash == "" {
		return fmt.Sprintf("%s · %s", b.Author, when)
	}
	if when == "" {
		return fmt.Sprintf("%s · %s", b.Author, b.ShortHash)
	}
	return fmt.Sprintf("%s · %s · %s", b.Author, b.ShortHash, when)
}

func (e *Editor) gitGutterCell(kind GitLineKind) (rune, cell.Color) {
	if e == nil || e.th == nil {
		return ' ', cell.NoColor
	}
	// A new file or a complete rewrite has no unchanged line to locate
	// against. Keep its exact hunks, deletion edges and blame. A single
	// changed line in a tracked file is a point, not a continuous stripe.
	if kind == GitLineAdded || kind == GitLineModified {
		p := e.Primary()
		if len(p.gitHunks) == 1 {
			h := p.gitHunks[0]
			if h.OldStart == 0 && h.NewStart == 0 && len(h.OldLines) == len(p.gitHeadLines) &&
				(len(h.OldLines) == 0 || len(h.NewLines) > 1) {
				return ' ', cell.NoColor
			}
		}
	}
	switch kind {
	case GitLineAdded:
		return '▌', e.cellColor(e.th.Tree.Colors.GitAdded)
	case GitLineModified:
		return '▌', e.cellColor(e.th.Tree.Colors.GitModified)
	case GitLineConflict:
		return '▌', e.cellColor(e.th.Tree.Colors.GitConflicted)
	default:
		return ' ', e.cellColor(e.th.Colors.Bg)
	}
}
