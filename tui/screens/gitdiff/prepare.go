package gitdiff

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"crude/workspace/gitrepo"

	"crude/internal/logger"
	"crude/text/textdiff"
	"crude/tui/screens/diffview"
	"crude/tui/ui"
)

// ContextLines is how many unchanged lines surround each change.
const ContextLines = 3

// syntaxByteLimit skips lexing very large sources; they paint as plain text.
const syntaxByteLimit = 256 << 10

type lineKind uint8

const (
	lineContext lineKind = iota
	lineDeleted
	lineAdded
)

// A unified line stores both cumulative source counts. They stay monotone
// through runs of insertions and deletions, so a resize can find either line.
// rowIndex.At hides the absent number when projecting a display row.
type line struct {
	kind     lineKind
	old, new int
}

// pair is one split-presentation row; either side may be absent.
type pair struct {
	old, new int
	changed  bool
	// lone is a change that has lines on one side only.
	lone bool
	// oldAt and newAt are the lines of each side above this row.
	oldAt, newAt int
}

// block is one display hunk: changes plus surrounding context.
type block struct {
	oldStart, newStart int // zero-based first line shown
	oldEnd, newEnd     int // zero-based exclusive end
	// oldBase and newBase are added to a line to get its number in the whole
	// text. They are 0 unless the file is a part of one (PatchFiles).
	oldBase, newBase int
	lines            []line
	pairs            []pair
	// oldWords and newWords are the changed words of an edited line, by its
	// one-based number. A line that is new as a whole has none.
	oldWords, newWords map[int][]span
}

// File is one prepared file section. Construct with Prepare*; it is immutable.
type File struct {
	Key        string
	Change     gitrepo.Change
	Comparison gitrepo.Comparison
	Historical bool
	// Reading shows one version of a file, and compares nothing.
	Reading bool
	// ExtractFrom identifies a single commit whose changes can be taken out.
	ExtractFrom gitrepo.CommitSummary
	changes     []gitrepo.HunkRange
	drift       int    // largest change of line offset between two edits
	Note        string // replaces the body: binary, conflict, unreadable
	Added       int
	Removed     int

	before, after             []string
	beforeSource, afterSource diffview.SourceLines
	blocks                    []block
	// syntax is lexed after the file is shown (see SyntaxJob). Copies of a
	// File share it, so every document showing the file gains colours at
	// once. Nil when the file has no lexable text.
	syntax *fileSyntax
	// pending marks a placeholder for a change whose comparison is still
	// loading (PendingFile).
	pending bool
}

// fileSyntax holds both sides' syntax spans once lexed. Only the update
// goroutine writes it: workers return SyntaxResults that Apply installs.
type fileSyntax struct {
	before, after [][]diffview.SyntaxSpan
	ready, queued bool
}

// PendingFile is a placeholder for a listed change whose comparison has not
// loaded yet. Documents show its header and a loading note.
func PendingFile(change gitrepo.Change) File {
	return File{Key: ChangeKey(change), Change: change, Note: "Loading changes…", pending: true}
}

// Pending reports a PendingFile placeholder.
func (file *File) Pending() bool { return file.pending }

// Bytes is the size of the retained comparison, for memory budgets.
func (file *File) Bytes() int {
	return len(file.Comparison.Before) + len(file.Comparison.After)
}

func (file *File) spans(before bool) [][]diffview.SyntaxSpan {
	if file.syntax == nil || !file.syntax.ready {
		return nil
	}
	if before {
		return file.syntax.before
	}
	return file.syntax.after
}

// needsSyntax reports a file whose colours are neither lexed nor queued.
func (file *File) needsSyntax() bool {
	return file.syntax != nil && !file.syntax.ready && !file.syntax.queued
}

// SyntaxJob lexes one shown file off the update goroutine. Documents queue
// jobs for the files in view, so a large change set never lexes files nobody
// looks at.
type SyntaxJob struct {
	slot       *fileSyntax
	path       string
	comparison gitrepo.Comparison
}

// SyntaxResult is one lexed file. Apply it on the update goroutine.
type SyntaxResult struct {
	slot          *fileSyntax
	before, after [][]diffview.SyntaxSpan
	done          bool
}

// Apply installs the spans. An unfinished result (cancelled or failed) only
// releases the file so a later pass can queue it again.
func (result SyntaxResult) Apply() {
	result.slot.queued = false
	if result.done {
		result.slot.before, result.slot.after, result.slot.ready = result.before, result.after, true
	}
}

// Highlight lexes jobs in order until ctx ends. It shares the comparison
// preparation workers, so lexing never competes with more than one other
// source-sized job. Every job has a result, finished or not.
func Highlight(ctx context.Context, jobs []SyntaxJob) []SyntaxResult {
	results := make([]SyntaxResult, len(jobs))
	for i, job := range jobs {
		results[i].slot = job.slot
	}
	release, err := diffview.AcquirePreparation(ctx)
	if err != nil {
		return results
	}
	defer release()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.RecoveredPanic("git diff syntax", recovered)
		}
	}()
	for i, job := range jobs {
		before, after, _, _, err := job.comparison.TextVersions()
		if err != nil || ctx.Err() != nil {
			// Undecodable text stays plain; it never asks for lexing again.
			results[i].done = err != nil && ctx.Err() == nil
			continue
		}
		if results[i].before, err = diffview.PrepareSyntaxContext(ctx, job.path, before); err != nil {
			continue
		}
		if results[i].after, err = diffview.PrepareSyntaxContext(ctx, job.path, after); err != nil {
			continue
		}
		results[i].done = true
	}
	return results
}

// lastNumber is the highest line number that the file can show.
func (file *File) lastNumber() int {
	last := max(len(file.before), len(file.after))
	for _, b := range file.blocks {
		last = max(last, b.oldBase+b.oldEnd, b.newBase+b.newEnd)
	}
	return last
}

// numbers are the line numbers that a row shows for its two sides.
func (file *File) numbers(r row) (oldNumber, newNumber int) {
	if r.inGap || r.block >= len(file.blocks) {
		return r.old, r.new
	}
	b := &file.blocks[r.block]
	return r.old + b.oldBase, r.new + b.newBase
}

// Path is the repository-relative path shown for the file.
func (file *File) Path() string {
	if file.Comparison.Path != "" {
		return file.Comparison.Path
	}
	return file.Change.Path
}

// Code is the one-letter status shown beside the path.
func (file *File) Code() string {
	if file.Reading {
		return ""
	}
	if file.Change.Code != "" {
		return file.Change.Code
	}
	switch {
	case file.Comparison.Deleted:
		return "D"
	case !file.Comparison.BeforePresent:
		return "A"
	case file.Comparison.OriginalPath != "":
		return "R"
	}
	return "M"
}

func (file *File) SourceGeometry() []diffview.SourceLines {
	return []diffview.SourceLines{file.beforeSource, file.afterSource}
}

// FirstChangedLine is the one-based new-side line of the first change, for
// opening the file where the change is.
func (file *File) FirstChangedLine() int {
	for _, block := range file.blocks {
		for _, line := range block.lines {
			if line.kind == lineAdded {
				return line.new
			}
			if line.kind == lineDeleted {
				return max(1, min(line.old, len(file.after)))
			}
		}
	}
	return 1
}

// ChangeKey is the identity of a working-tree change across snapshots.
func ChangeKey(change gitrepo.Change) string {
	return fmt.Sprintf("%d:%s", change.Area, change.Path)
}

// PrepareChanges derives presentation for a batched comparison. Call it off
// the UI goroutine: it diffs and lexes every file.
func PrepareChanges(items []gitrepo.ChangeComparison) []File {
	files, _ := PrepareChangesContext(context.Background(), items)
	return files
}

// PrepareChangesContext prepares changed-file comparisons and preserves per-file failures.
func PrepareChangesContext(ctx context.Context, items []gitrepo.ChangeComparison) (files []File, err error) {
	release, err := diffview.AcquirePreparation(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.RecoveredPanic("git diff preparation", recovered)
			files, err = nil, fmt.Errorf("git diff preparation failed: %v", recovered)
		}
	}()
	files = make([]File, 0, len(items))
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file := File{Key: ChangeKey(item.Change), Change: item.Change}
		switch {
		case item.Change.Area == gitrepo.AreaConflict:
			file.Note = "Merge conflict · resolve the markers in the editor, then stage the file."
		case item.Err != nil:
			file.Note = "No comparison: " + item.Err.Error()
		default:
			file.Comparison = item.Comparison
			if err := prepareBody(ctx, &file); err != nil {
				return nil, err
			}
		}
		files = append(files, file)
	}
	// Display order matches the Git panel: conflicts, staged, then changes.
	sort.SliceStable(files, func(a, b int) bool { return areaRank(files[a].Change.Area) < areaRank(files[b].Change.Area) })
	return files, ctx.Err()
}

func areaRank(area gitrepo.ChangeArea) int {
	switch area {
	case gitrepo.AreaConflict:
		return 0
	case gitrepo.AreaStaged:
		return 1
	}
	return 2
}

// PrepareComparisons derives presentation for historical comparisons (a
// commit's files). They are read-only: no stage, unstage or discard.
func PrepareComparisons(comparisons []gitrepo.Comparison) []File {
	files, _ := PrepareComparisonsContext(context.Background(), comparisons)
	return files
}

// PrepareComparisonsContext prepares immutable comparison rows with cancellation.
func PrepareComparisonsContext(ctx context.Context, comparisons []gitrepo.Comparison) (files []File, err error) {
	release, err := diffview.AcquirePreparation(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.RecoveredPanic("commit diff preparation", recovered)
			files, err = nil, fmt.Errorf("commit diff preparation failed: %v", recovered)
		}
	}()
	files = make([]File, 0, len(comparisons))
	for _, comparison := range comparisons {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file := File{Key: "commit:" + comparison.Path, Comparison: comparison, Historical: true}
		file.Change = gitrepo.Change{Path: comparison.Path, AbsolutePath: comparison.AbsolutePath, Area: comparison.Area}
		if err := prepareBody(ctx, &file); err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, ctx.Err()
}

func prepareBody(ctx context.Context, file *File) error {
	comparison := file.Comparison
	if comparison.MetadataOnly {
		kind := "Large file"
		if comparison.LFS {
			kind = "Git LFS file"
		}
		file.Note = fmt.Sprintf("%s · %d → %d bytes. Content is not loaded.", kind, comparison.BeforeSize, comparison.AfterSize)
		if !comparison.Historical {
			file.Note += " Use Stage or Unstage for the whole file."
		}
		return nil
	}
	if comparison.Binary {
		file.Note = fmt.Sprintf("Binary file · %s → %s", byteSize(len(comparison.Before)), byteSize(len(comparison.After)))
		return nil
	}
	before, after, beforeEncoding, afterEncoding, err := comparison.TextVersions()
	if err != nil {
		file.Note = err.Error()
		return nil
	}
	// File.Comparison retains exact bytes for stage/discard. Only this worker's
	// detached presentation uses decoded text.
	if err := diffview.ValidateComparison(before, after); err != nil {
		file.Note = err.Error()
		return nil
	}
	file.before, file.after = textdiff.Lines(before), textdiff.Lines(after)
	if before == after {
		switch {
		case !comparison.BeforePresent && comparison.AfterPresent:
			file.Note = "New empty file"
		case comparison.BeforePresent && !comparison.AfterPresent:
			file.Note = "Deleted empty file"
		case comparison.BeforeMode != comparison.AfterMode:
			file.Note = fmt.Sprintf("File mode changed %06o → %06o · contents identical", comparison.BeforeMode, comparison.AfterMode)
		case beforeEncoding != afterEncoding:
			file.Note = fmt.Sprintf("Encoding changed: %s to %s", beforeEncoding.Label(), afterEncoding.Label())
		case len(file.after) == 0 && comparison.Untracked:
			file.Note = "New empty file"
		case len(file.after) == 0:
			file.Note = "Empty file"
		default:
			file.Note = "No textual changes"
		}
		return nil
	}
	if file.beforeSource, err = diffview.PrepareSourceLinesContext(ctx, file.before); err != nil {
		return err
	}
	if file.afterSource, err = diffview.PrepareSourceLinesContext(ctx, file.after); err != nil {
		return err
	}
	// Lexing whole files was nine tenths of the preparation cost. Show the
	// diff now; documents lex the files in view (SyntaxJob).
	if len(before)+len(after) <= syntaxByteLimit && diffview.SyntaxAvailable(comparison.Path) {
		file.syntax = &fileSyntax{}
	}
	hunks := textdiff.ReviewHunks(before, after)
	file.blocks = buildBlocks(hunks, len(file.before), len(file.after))
	// These source ranges drive bands, check boxes and extraction. Keep them
	// independent of how nearby edits are grouped or paired on screen.
	file.changes = make([]gitrepo.HunkRange, len(hunks))
	low, high := 0, 0
	for i, h := range hunks {
		offset := h.NewStart + len(h.NewLines) - h.OldStart - len(h.OldLines)
		low, high = min(low, offset), max(high, offset)
		file.changes[i] = gitrepo.HunkRange{OldStart: h.OldStart, OldEnd: h.OldStart + len(h.OldLines), NewStart: h.NewStart, NewEnd: h.NewStart + len(h.NewLines)}
	}
	file.drift = high - low
	for _, block := range file.blocks {
		for _, line := range block.lines {
			if err := ctx.Err(); err != nil {
				return err
			}
			switch line.kind {
			case lineAdded:
				file.Added++
			case lineDeleted:
				file.Removed++
			}
		}
	}
	return ctx.Err()
}

// PrepareReading turns a comparison of a file with itself into the file to read.
func PrepareReading(ctx context.Context, files []File) error {
	for i := range files {
		file := &files[i]
		file.Reading = true
		if file.Comparison.Binary || file.Comparison.MetadataOnly || len(file.after) == 0 {
			continue
		}
		var err error
		if file.afterSource, err = diffview.PrepareSourceLinesContext(ctx, file.after); err != nil {
			return err
		}
		file.beforeSource, file.Note = file.afterSource, ""
		if diffview.SyntaxAvailable(file.Comparison.Path) && len(file.Comparison.After)*2 <= syntaxByteLimit {
			file.syntax = &fileSyntax{}
		}
		n := len(file.after)
		b := block{lines: make([]line, n), pairs: make([]pair, n), oldEnd: n, newEnd: n}
		for at := range n {
			b.lines[at] = line{kind: lineContext, old: at + 1, new: at + 1}
			b.pairs[at] = pair{old: at + 1, new: at + 1, oldAt: at, newAt: at}
		}
		file.blocks = []block{b}
	}
	return ctx.Err()
}

// buildBlocks groups raw change hunks whose context would touch into display
// hunks, mapping unchanged lines old→new by the running offset.
func buildBlocks(hunks []textdiff.Hunk, beforeN, afterN int) []block {
	var blocks []block
	for start := 0; start < len(hunks); {
		end := start + 1
		for end < len(hunks) {
			previous := hunks[end-1]
			if hunks[end].OldStart-(previous.OldStart+len(previous.OldLines)) > 2*ContextLines {
				break
			}
			end++
		}
		group := hunks[start:end]
		first, last := group[0], group[len(group)-1]
		b := block{oldStart: max(0, first.OldStart-ContextLines)}
		b.newStart = first.NewStart - (first.OldStart - b.oldStart)
		oldCursor, newCursor := b.oldStart, b.newStart
		context := func(until int) {
			for oldCursor < until && newCursor < afterN {
				b.lines = append(b.lines, line{kind: lineContext, old: oldCursor + 1, new: newCursor + 1})
				b.pairs = append(b.pairs, pair{old: oldCursor + 1, new: newCursor + 1})
				oldCursor++
				newCursor++
			}
		}
		for _, hunk := range group {
			context(hunk.OldStart)
			oldCursor, newCursor = hunk.OldStart, hunk.NewStart
			for index := range hunk.OldLines {
				b.lines = append(b.lines, line{kind: lineDeleted, old: hunk.OldStart + index + 1, new: hunk.NewStart})
			}
			for index := range hunk.NewLines {
				b.lines = append(b.lines, line{kind: lineAdded, old: hunk.OldStart + len(hunk.OldLines), new: hunk.NewStart + index + 1})
			}
			first := len(b.pairs)
			b.pairHunk(hunk)
			for i := range b.pairs[first:] {
				b.pairs[first+i].lone = len(hunk.OldLines) == 0 || len(hunk.NewLines) == 0
			}
			oldCursor += len(hunk.OldLines)
			newCursor += len(hunk.NewLines)
		}
		context(min(beforeN, last.OldStart+len(last.OldLines)+ContextLines))
		b.oldEnd, b.newEnd = oldCursor, newCursor
		oldAt, newAt := b.oldStart, b.newStart
		for i := range b.pairs {
			p := &b.pairs[i]
			p.oldAt, p.newAt = oldAt, newAt
			if p.old > 0 {
				oldAt++
			}
			if p.new > 0 {
				newAt++
			}
		}
		blocks = append(blocks, b)
		start = end
	}
	return blocks
}

// pairHunk puts an edited line beside what it was, and the lines between two
// edited ones side by side in order.
func (b *block) pairHunk(hunk textdiff.Hunk) {
	removed, added := make([]wordLine, len(hunk.OldLines)), make([]wordLine, len(hunk.NewLines))
	if len(removed)*len(added) <= mateLimit {
		for i, text := range hunk.OldLines {
			removed[i] = newWordLine(text)
		}
		for i, text := range hunk.NewLines {
			added[i] = newWordLine(text)
		}
	}
	i, j := 0, 0
	until := func(oldEnd, newEnd int) {
		for i < oldEnd || j < newEnd {
			p := pair{changed: true}
			if i < oldEnd {
				i++
				p.old = hunk.OldStart + i
			}
			if j < newEnd {
				j++
				p.new = hunk.NewStart + j
			}
			b.pairs = append(b.pairs, p)
		}
	}
	for from, to := range mates(removed, added) {
		if to < 0 {
			continue
		}
		until(from, to)
		until(from+1, to+1)
		inOld, inNew := changedWords(&removed[from], &added[to])
		if b.oldWords == nil {
			b.oldWords, b.newWords = make(map[int][]span), make(map[int][]span)
		}
		b.oldWords[hunk.OldStart+from+1], b.newWords[hunk.NewStart+to+1] = inOld, inNew
	}
	until(len(removed), len(added))
}

func byteSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// BranchIcon is the branch glyph shared by the Git panel, review and header.
func BranchIcon(nerdFont bool) string {
	if nerdFont {
		return ui.BranchIcon.Nerd
	}
	return "@"
}

// SplitPath separates a repository path into its name and parent directory.
func SplitPath(p string) (name, dir string) {
	p = strings.TrimSuffix(p, "/")
	dir, name = path.Split(p)
	return name, strings.TrimSuffix(dir, "/")
}
