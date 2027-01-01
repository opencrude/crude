package gitdiff

import (
	"context"
	"path"
	"strconv"
	"strings"

	patchfile "github.com/bluekeyes/go-gitdiff/gitdiff"

	"crude/text/textdiff"
	"crude/tui/screens/diffview"
	"crude/workspace/gitrepo"
)

// PatchFiles prepares the files of a Git patch, for a review that has the
// patch and not the two whole texts. Such a file holds only the lines of its
// hunks, under their numbers in the whole text, and has no gap to expand.
func PatchFiles(patch string) ([]File, error) {
	parsed, _, err := patchfile.Parse(strings.NewReader(patch))
	if err != nil {
		return nil, err
	}
	files := make([]File, 0, len(parsed))
	for _, source := range parsed {
		e := &excerpt{name: patchName(source.NewName), code: "M"}
		switch {
		case source.IsNew:
			e.code = "A"
		case source.IsDelete:
			e.name, e.code = patchName(source.OldName), "D"
		}
		for _, fragment := range source.TextFragments {
			e.hunk(patchStart(fragment.OldPosition, fragment.OldLines), patchStart(fragment.NewPosition, fragment.NewLines))
			for _, l := range fragment.Lines {
				switch l.Op {
				case patchfile.OpDelete:
					e.add(lineDeleted, l.Line)
				case patchfile.OpAdd:
					e.add(lineAdded, l.Line)
				case patchfile.OpContext:
					e.add(lineContext, l.Line)
				}
			}
		}
		files = append(files, e.file())
	}
	return files, nil
}

// patchStart is the zero-based first line of one side of a hunk. A side with no
// lines names the line before it.
func patchStart(position, lines int64) int {
	if lines > 0 {
		position--
	}
	return int(max(0, position))
}

// patchName drops the "a/" or "b/" that a patch without a Git header keeps.
func patchName(name string) string {
	if rest, ok := strings.CutPrefix(name, "a/"); ok {
		return rest
	}
	return strings.TrimPrefix(name, "b/")
}

// HunkFile prepares one change of a file on its own.
func HunkFile(name string, hunk textdiff.Hunk) File {
	e := &excerpt{name: name, code: "M"}
	e.hunk(hunk.OldStart, hunk.NewStart)
	for _, line := range hunk.OldLines {
		e.add(lineDeleted, line)
	}
	for _, line := range hunk.NewLines {
		e.add(lineAdded, line)
	}
	return e.file()
}

// excerpt collects the lines of the hunks of one file.
type excerpt struct {
	name, code    string
	before, after []string
	blocks        []block
	added, gone   int
}

func (e *excerpt) hunk(oldStart, newStart int) {
	b := block{oldStart: len(e.before), newStart: len(e.after)}
	b.oldBase, b.newBase = oldStart-b.oldStart, newStart-b.newStart
	b.oldEnd, b.newEnd = b.oldStart, b.newStart
	e.blocks = append(e.blocks, b)
}

func (e *excerpt) add(kind lineKind, text string) {
	b := &e.blocks[len(e.blocks)-1]
	next := line{kind: kind, old: b.oldEnd, new: b.newEnd}
	if kind != lineAdded {
		e.before = append(e.before, text)
		next.old, b.oldEnd = len(e.before), len(e.before)
	}
	if kind != lineDeleted {
		e.after = append(e.after, text)
		next.new, b.newEnd = len(e.after), len(e.after)
	}
	switch kind {
	case lineAdded:
		e.added++
	case lineDeleted:
		e.gone++
	}
	b.lines = append(b.lines, next)
}

// pair puts the lines of a hunk side by side: every run of changed lines is
// one change.
func (e *excerpt) pair(b *block) {
	change := textdiff.Hunk{OldStart: b.oldStart, NewStart: b.newStart}
	flush := func() {
		b.pairHunk(change)
		change.OldStart, change.OldLines = change.OldStart+len(change.OldLines), nil
		change.NewStart, change.NewLines = change.NewStart+len(change.NewLines), nil
	}
	for _, l := range b.lines {
		switch l.kind {
		case lineDeleted:
			change.OldLines = append(change.OldLines, e.before[l.old-1])
		case lineAdded:
			change.NewLines = append(change.NewLines, e.after[l.new-1])
		default:
			flush()
			b.pairs = append(b.pairs, pair{old: l.old, new: l.new})
			change.OldStart++
			change.NewStart++
		}
	}
	flush()
}

func (e *excerpt) file() File {
	for i := range e.blocks {
		e.pair(&e.blocks[i])
	}
	before, after := strings.Join(e.before, ""), strings.Join(e.after, "")
	key := "patch:" + e.name
	if len(e.blocks) > 0 {
		key += ":" + strconv.Itoa(e.blocks[0].oldBase) + ":" + strconv.Itoa(e.blocks[0].newBase)
	}
	file := File{
		Key: key, Historical: true, Added: e.added, Removed: e.gone, before: e.before, after: e.after, blocks: e.blocks,
		Change:     gitrepo.Change{Path: e.name, Code: e.code},
		Comparison: gitrepo.Comparison{Path: e.name, Before: []byte(before), After: []byte(after), BeforePresent: e.code != "A", AfterPresent: e.code != "D", Deleted: e.code == "D", Historical: true},
	}
	if len(e.blocks) == 0 {
		file.Note = map[string]string{"A": "New empty file", "D": "Deleted empty file", "M": "No textual changes"}[e.code]
		return file
	}
	// Without a deadline the preparation of lines in memory cannot fail.
	file.beforeSource, _ = diffview.PrepareSourceLinesContext(context.Background(), file.before)
	file.afterSource, _ = diffview.PrepareSourceLinesContext(context.Background(), file.after)
	if len(before)+len(after) <= syntaxByteLimit && diffview.SyntaxAvailable(path.Base(e.name)) {
		file.syntax = &fileSyntax{}
	}
	return file
}
