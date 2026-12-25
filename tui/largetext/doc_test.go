package largetext

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"crude/core/coreprotocol"
	"crude/text/fileindex"
	"crude/tui/textsource"
	"crude/workspace/document"
)

var _ textsource.Window = (*Doc)(nil)

// disk is a file in memory with a version that changes on each save.
type disk struct {
	data    []byte
	version int
}

func (f *disk) ver() string { return fmt.Sprint(f.version) }

func (f *disk) ReadFileRange(_ context.Context, in coreprotocol.FileRangeRequest) (coreprotocol.FileRange, error) {
	if in.Version != "" && in.Version != f.ver() {
		return coreprotocol.FileRange{}, ErrChanged
	}
	if in.Index != nil {
		index, err := fileindex.Scan(context.Background(), bytes.NewReader(f.data), in.Offset, int64(len(f.data)), *in.Index)
		return coreprotocol.FileRange{Index: index, Offset: in.Offset, Total: int64(len(f.data)), Version: in.Version}, err
	}
	s := min(in.Offset, int64(len(f.data)))
	e := min(s+int64(in.Limit), int64(len(f.data)))
	return coreprotocol.FileRange{Path: in.Path, Offset: s, Data: bytes.Clone(f.data[s:e]), Total: int64(len(f.data)), Version: f.ver()}, nil
}

func (f *disk) SpliceFile(_ context.Context, in coreprotocol.FileSpliceRequest) (coreprotocol.FileSpliceResult, error) {
	if in.Version != f.ver() {
		return coreprotocol.FileSpliceResult{}, ErrChanged
	}
	var out []byte
	for _, p := range in.Pieces {
		if p.Length > 0 {
			out = append(out, f.data[p.Offset:p.Offset+p.Length]...)
		}
		out = append(out, p.Data...)
	}
	f.data = out
	f.version++
	return coreprotocol.FileSpliceResult{Path: in.Path, Total: int64(len(out)), Version: f.ver()}, nil
}

// settle feeds the document the pages it asks for.
func settle(t testing.TB, d *Doc, f *disk) {
	t.Helper()
	for range 1000 {
		reqs := d.Requests()
		if len(reqs) == 0 {
			return
		}
		for _, off := range reqs {
			got, err := f.ReadFileRange(context.Background(), coreprotocol.FileRangeRequest{Offset: off, Limit: PageSize, Version: d.Version()})
			d.ApplyPage(off, got.Data, got.Version, err)
		}
	}
	t.Fatal("the document kept asking for pages")
}

func sample(sections int) []byte {
	var b strings.Builder
	for i := range sections {
		fmt.Fprintf(&b, "## Section %d\n\nSome **bold** text in paragraph %d.\n\n```go\nfunc f%d() {}\n\n// still code\n```\n\n", i, i, i)
	}
	return []byte(b.String())
}

func openDisk(t testing.TB, f *disk) *Doc {
	t.Helper()
	first, err := f.ReadFileRange(context.Background(), coreprotocol.FileRangeRequest{Path: "big.md", Limit: PageSize})
	if err != nil {
		t.Fatal(err)
	}
	d := Open(first, false, Markdown)
	settle(t, d, f)
	return d
}

func whole(t *testing.T, d *Doc, f *disk) string {
	t.Helper()
	for range 100 {
		if b, ok := d.Read(0, d.Len()); ok {
			return string(b)
		}
		settle(t, d, f)
	}
	t.Fatal("the text did not load")
	return ""
}

func TestLargeDocShowsPartsAndMoves(t *testing.T) {
	f := &disk{data: sample(120000)}
	d := openDisk(t, f)
	start, total := d.Span()
	if start != 0 || total != int64(len(f.data)) || len(d.SourceBytes()) == 0 || len(d.SourceBytes()) > partSize {
		t.Fatalf("span %d %d, part %d bytes", start, total, len(d.SourceBytes()))
	}
	if !bytes.Equal(d.SourceBytes(), f.data[:len(d.SourceBytes())]) {
		t.Fatal("the first part does not match the file")
	}
	s := *fileindex.NewScanner(Markdown)
	d.AddCheckpoints(d.Version(), s.Feed(f.data, nil))
	mid := total / 2
	rev := d.Revision()
	d.Reach(mid)
	settle(t, d, f)
	start, _ = d.Span()
	part := d.SourceBytes()
	if d.Revision() == rev || start > mid || start+int64(len(part)) < mid {
		t.Fatalf("part %d+%d does not hold %d", start, len(part), mid)
	}
	if !bytes.Equal(part, f.data[start:start+int64(len(part))]) || !bytes.HasSuffix(f.data[:start], []byte("\n\n")) || !bytes.HasPrefix(part, []byte("## ")) && !bytes.HasPrefix(part, []byte("Some **")) && !bytes.HasPrefix(part, []byte("```go")) {
		t.Fatalf("the part starts with %q", part[:min(40, len(part))])
	}
	d.Jump(total)
	settle(t, d, f)
	if _, c := d.Caret(); c != total {
		t.Fatalf("caret %d after a jump to the end %d", c, total)
	}
	if _, c := d.CaretOffsets(); c != len(d.SourceBytes()) {
		t.Fatalf("local caret %d, part %d", c, len(d.SourceBytes()))
	}
}

func TestLargeDocEditsUndoAndSave(t *testing.T) {
	f := &disk{data: sample(60000)}
	d := openDisk(t, f)
	ref := string(f.data)
	edit := func(s, e int, text string) {
		t.Helper()
		start, _ := d.Span()
		if err := d.ReplaceSources([]document.Edit{{Start: s, End: e, Text: text}}, s+len(text)); err != nil {
			t.Fatal(err)
		}
		ref = ref[:int(start)+s] + text + ref[int(start)+e:]
	}
	edit(0, 2, "#")
	edit(100, 120, "")
	d.Reach(d.Len() / 2)
	settle(t, d, f)
	edit(10, 10, "inserted text\n")
	if got := whole(t, d, f); got != ref {
		t.Fatal("the text does not match after edits")
	}
	afterEdits := ref
	if !d.Undo() {
		t.Fatal("undo did nothing")
	}
	settle(t, d, f)
	d.Redo()
	settle(t, d, f)
	if got := whole(t, d, f); got != afterEdits || !d.Dirty() {
		t.Fatal("redo did not bring the edit back")
	}
	save, err := d.StartSave()
	if err != nil {
		t.Fatal(err)
	}
	if !d.ReadOnly() {
		t.Fatal("the text can change while it saves")
	}
	res, err := save.Write(t.Context(), f)
	if err := d.Saved(save, res, err); err != nil {
		t.Fatal(err)
	}
	if string(f.data) != ref || d.Dirty() {
		t.Fatal("the saved file does not match the text")
	}
	settle(t, d, f)
	if got := whole(t, d, f); got != ref {
		t.Fatal("the text changed after the save")
	}
	// Undo after the save goes back over the old text.
	for d.Undo() {
		settle(t, d, f)
	}
	if got := whole(t, d, f); got != string(sample(60000)) {
		t.Fatal("undo after the save did not give the first text back")
	}
}

func TestLargeUndoAcrossSavepoints(t *testing.T) {
	f := &disk{data: []byte("original")}
	d := openDisk(t, f)
	for _, key := range []string{"a", "b", "c"} {
		if err := d.Type(key); err != nil {
			t.Fatal(err)
		}
	}
	if !d.Undo() || d.Dirty() || whole(t, d, f) != "original" {
		t.Fatal("typed text did not undo as a group to clean bytes")
	}
	if !d.Redo() || !d.Dirty() {
		t.Fatal("redo lost the changes")
	}
	save, err := d.StartSave()
	if err != nil {
		t.Fatal(err)
	}
	res, err := save.Write(t.Context(), f)
	if err := d.Saved(save, res, err); err != nil {
		t.Fatal(err)
	}
	if err := d.Type("d"); err != nil {
		t.Fatal(err)
	}
	if !d.Undo() {
		t.Fatal("no undo after saving")
	}
	settle(t, d, f)
	if d.Dirty() || whole(t, d, f) != "abcoriginal" {
		t.Fatal("undo crossed the savepoint")
	}
}

func TestLargeSaveRebasesBothHistoryStacks(t *testing.T) {
	f := &disk{data: []byte(strings.Repeat("0123456789", 60))}
	d := openDisk(t, f)
	versions := []string{string(f.data)}
	for i := range 120 {
		before := versions[i]
		lo := (i * 197) % (len(before) - 7)
		hi := lo + i%7
		text := fmt.Sprintf("[%d]", i)
		d.SelectOffsets(lo, hi)
		if err := d.Type(text); err != nil {
			t.Fatal(err)
		}
		versions = append(versions, before[:lo]+text+before[hi:])
	}
	at := len(versions) - 1
	move := func(to int) {
		t.Helper()
		for at != to {
			if at > to {
				if !d.Undo() {
					t.Fatalf("no undo at %d", at)
				}
				at--
			} else {
				if !d.Redo() {
					t.Fatalf("no redo at %d", at)
				}
				at++
			}
			settle(t, d, f)
			if whole(t, d, f) != versions[at] || d.Dirty() != (versions[at] != string(f.data)) {
				t.Fatalf("wrong bytes or savepoint at step %d", at)
			}
		}
	}
	for _, target := range []int{90, 30, 120} {
		move(target)
		save, err := d.StartSave()
		if err != nil {
			t.Fatal(err)
		}
		res, err := save.Write(t.Context(), f)
		if err := d.Saved(save, res, err); err != nil {
			t.Fatal(err)
		}
		if d.Dirty() || string(f.data) != versions[target] {
			t.Fatalf("wrong save at step %d", target)
		}
		move(0)
		move(120)
	}
}

func TestLargeSaveRetainsOverlappingDeletesOnce(t *testing.T) {
	const changes = 256
	original := strings.Repeat("abcde", 100)
	f := &disk{data: []byte(original)}
	d := openDisk(t, f)
	for range changes {
		if err := d.DeleteForward(); err != nil {
			t.Fatal(err)
		}
	}
	first, err := d.StartSave()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res, err := first.Write(ctx, f)
	if d.Saved(first, res, err) != context.Canceled || !d.Dirty() || string(f.data) != original {
		t.Fatal("cancellation changed the disk or savepoint")
	}
	save, err := d.StartSave()
	if err != nil {
		t.Fatal(err)
	}
	if d.Saved(first, res, nil) != ErrBusy || !d.Saving() {
		t.Fatal("a late result displaced the retry")
	}
	res, err = save.Write(t.Context(), f)
	if err := d.Saved(save, res, err); err != nil {
		t.Fatal(err)
	}
	if len(d.add) != changes || string(f.data) != original[changes:] {
		t.Fatalf("save retained %d bytes for %d removed bytes", len(d.add), changes)
	}
	for range changes {
		if !d.Undo() {
			t.Fatal("lost a deletion")
		}
		settle(t, d, f)
	}
	if whole(t, d, f) != original {
		t.Fatal("wrong text after undo")
	}
}

func TestLargePasteKeepsBoundedWindow(t *testing.T) {
	f := &disk{data: []byte("end")}
	d := openDisk(t, f)
	paste := strings.Repeat("a new paragraph\n\n", 100000)
	if err := d.Type(paste); err != nil {
		t.Fatal(err)
	}
	settle(t, d, f)
	if len(d.SourceBytes()) > partSize || whole(t, d, f) != paste+"end" {
		t.Fatal("paste overflowed the working window or lost text")
	}
	if !d.Undo() || d.Dirty() {
		t.Fatal("cannot undo the paste")
	}
}

func TestLargeFailedSaveKeepsUndoAfterWholeFileReplacement(t *testing.T) {
	f := &disk{data: sample(50000)}
	d := openDisk(t, f)
	d.SelectAll()
	settle(t, d, f)
	if err := d.Type("replacement"); err != nil {
		t.Fatal(err)
	}
	settle(t, d, f)
	save, err := d.StartSave()
	if err != nil {
		t.Fatal(err)
	}
	f.version++
	res, err := save.Write(t.Context(), f)
	f.version--
	if err := d.Saved(save, res, err); err != ErrChanged {
		t.Fatal(err)
	}
	if !d.Dirty() || !d.Undo() {
		t.Fatal("a failed save discarded the original file from undo")
	}
	settle(t, d, f)
	if d.Dirty() || whole(t, d, f) != string(f.data) {
		t.Fatal("undo did not restore the original bytes")
	}
}

func TestLargeScannerBoundsAnUnbrokenLine(t *testing.T) {
	s := fileindex.NewScanner(Markdown)
	page := bytes.Repeat([]byte("x"), PageSize)
	for range 6 {
		s.Feed(page, nil)
	}
	if cap(s.Partial) > 2*PageSize {
		t.Fatalf("scanner retained %d bytes for one line", cap(s.Partial))
	}
	points := s.Feed([]byte("\n\n# Next\n"), nil)
	if len(points) != 2 || points[0] != (fileindex.Checkpoint{}) || points[1].Offset != 6*PageSize+2 || points[1].Line != 2 {
		t.Fatalf("lost position: %v", points)
	}
}

func TestLargeJumpDoesNotEditOldPage(t *testing.T) {
	f := &disk{data: sample(60000)}
	d := openDisk(t, f)
	d.Jump(d.Len())
	if err := d.Type("wrong"); err != ErrBusy {
		t.Fatal("a pending jump wrote into the previous page")
	}
	settle(t, d, f)
	if d.Dirty() || d.Loading() {
		t.Fatal("late page altered the file or left the document busy")
	}
}

func TestLargeDocFind(t *testing.T) {
	f := &disk{data: sample(80000)}
	d := openDisk(t, f)
	needle := "paragraph 79990."
	st := d.Find(needle, false, caretOf(d, true), true)
	for st == FindRunning {
		settle(t, d, f)
		st = d.FindStep()
	}
	settle(t, d, f)
	a, c := d.Caret()
	if st != FindFound || string(f.data[a:c]) != needle {
		t.Fatalf("find gave %v at %d..%d", st, a, c)
	}
	st = d.Find("paragraph 5.", false, caretOf(d, false), false)
	for st == FindRunning {
		settle(t, d, f)
		st = d.FindStep()
	}
	if st != FindFound {
		t.Fatalf("a search back did not find the match: %v", st)
	}
	st = d.Find("no such text", false, caretOf(d, true), true)
	for st == FindRunning {
		settle(t, d, f)
		st = d.FindStep()
	}
	if st != FindMissing {
		t.Fatalf("a missing match gave %v", st)
	}
}

func TestScannerSkipsCode(t *testing.T) {
	var b strings.Builder
	b.WriteString("```\n")
	for range 20000 {
		b.WriteString("\ncode line\n")
	}
	b.WriteString("```\n\n$$\n\nx\n\n$$\n\nText after.\n")
	data := []byte(b.String())
	s := fileindex.NewScanner(Markdown)
	var points []fileindex.Checkpoint
	for i := 0; i < len(data); i += 1000 {
		points = s.Feed(data[i:min(len(data), i+1000)], points)
	}
	after := int64(bytes.Index(data, []byte("$$")))
	if len(points) != 2 || points[0].Offset != 0 || points[1].Offset != after {
		t.Fatalf("checkpoints %v, want 0 and %d", points, after)
	}
	if want := int64(bytes.Count(data[:after], []byte("\n"))); points[1].Line != want {
		t.Fatalf("line %d, want %d", points[1].Line, want)
	}
}

func TestIndexReportsProgress(t *testing.T) {
	f := &disk{data: sample(50000)}
	var got []fileindex.Checkpoint
	done := false
	Index(context.Background(), f, "big.md", false, f.ver(), Markdown, func(p Progress) {
		got = append(got, p.Points...)
		done = done || p.Done
	})
	if !done || len(got) < int(len(f.data))/(partSize/8)/2 {
		t.Fatalf("index done %v with %d checkpoints for %d bytes", done, len(got), len(f.data))
	}
	for _, c := range got {
		if !bytes.HasPrefix(f.data[c.Offset:], []byte("## ")) && !bytes.HasPrefix(f.data[c.Offset:], []byte("Some")) && !bytes.HasPrefix(f.data[c.Offset:], []byte("```go")) {
			t.Fatalf("checkpoint at %d starts %q", c.Offset, f.data[c.Offset:c.Offset+10])
		}
	}
}

// A search that ignores case keeps the byte offsets of text whose lower case
// has another length, and finds text in other scripts.
func TestFindFoldKeepsOffsets(t *testing.T) {
	f := &disk{data: []byte("İstanbul ΑΘΗΝΑ سلام Done\n")}
	d := openDisk(t, f)
	for _, q := range []string{"done", "αθηνα", "سلام"} {
		d.PlaceCaret(0, false)
		if st := d.Find(q, false, caretOf(d, true), true); st != FindFound {
			t.Fatalf("%q: find gave %v", q, st)
		}
		a, c := d.Caret()
		if got := strings.ToLower(string(f.data[a:c])); got != q {
			t.Fatalf("%q: the match is %q", q, f.data[a:c])
		}
	}
}

func TestScannerFollowsTypstAndPlainText(t *testing.T) {
	var b strings.Builder
	b.WriteString("#figure(\n")
	for range 20000 {
		b.WriteString("\n  [cell],\n")
	}
	b.WriteString(")\n\n/*\n\nnote\n\n*/\n\n```\n\nraw\n\n```\n\nText after.\n")
	data := []byte(b.String())
	scan := func(syntax fileindex.Syntax) []fileindex.Checkpoint {
		s := fileindex.NewScanner(syntax)
		var points []fileindex.Checkpoint
		for i := 0; i < len(data); i += 1000 {
			points = s.Feed(data[i:min(len(data), i+1000)], points)
		}
		return points
	}
	after := int64(bytes.Index(data, []byte("/*")))
	if points := scan(Typst); len(points) != 2 || points[0].Offset != 0 || points[1].Offset != after {
		t.Fatalf("Typst checkpoints %v, want 0 and %d", points, after)
	}
	points := scan(Plain)
	if len(points) < len(data)/(partSize/8)-1 {
		t.Fatalf("plain text has %d checkpoints in %d bytes", len(points), len(data))
	}
	for _, c := range points {
		if c.Offset > 0 && data[c.Offset-1] != '\n' || int64(bytes.Count(data[:c.Offset], newline)) != c.Line {
			t.Fatalf("checkpoint %+v is not a line start with its number", c)
		}
	}
}

// The part knows the line it starts on while it moves and after edits in
// it, and after an edit before it until the part moves back to the start.
func TestLargeDocKnowsTheStartLine(t *testing.T) {
	f := &disk{data: sample(120000)}
	d := openDisk(t, f)
	s := fileindex.NewScanner(Markdown)
	d.AddCheckpoints(d.Version(), s.Feed(f.data, nil))
	check := func(what string) {
		t.Helper()
		start, _ := d.Span()
		line, ok := d.StartLine()
		if want := int64(bytes.Count(f.data[:start], newline)); !ok || line != want {
			t.Fatalf("%s: start line %d %v, want %d", what, line, ok, want)
		}
	}
	check("at the start")
	for _, at := range []int64{int64(len(f.data)) / 3, int64(len(f.data))/3 + partSize/2, int64(len(f.data)) / 5, int64(len(f.data)) - 10} {
		d.Reach(at)
		settle(t, d, f)
		check(fmt.Sprintf("near %d", at))
	}
	d.Jump(int64(len(f.data)) / 2)
	settle(t, d, f)
	check("after a jump")
	if err := d.ReplaceSources([]document.Edit{{Start: 10, End: 10, Text: "\n\n"}}, 12); err != nil {
		t.Fatal(err)
	}
	check("after an edit in the part")
}

func TestIndexedJumpAcrossEditsAndUnicode(t *testing.T) {
	f := &disk{data: bytes.Repeat([]byte("世界 here\r\n"), 650000)}
	d := openDisk(t, f)
	Index(t.Context(), f, "big.md", false, d.Version(), Markdown, func(p Progress) {
		if p.Err != nil {
			t.Fatal(p.Err)
		}
		d.AddIndex(d.Version(), p)
	})
	jump := func(line, col, want int64) {
		t.Helper()
		if err := d.SeekLine(line, col); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 100 && d.Loading(); i++ {
			settle(t, d, f)
			if err := d.AdvanceSeek(); err != nil {
				t.Fatal(err)
			}
		}
		if _, at := d.Caret(); d.Loading() || at != want {
			t.Fatalf("%d:%d at %d want %d", line, col, at, want)
		}
	}
	jump(500000, 1, 500000*13+3)
	jump(0, 0, 0)
	if err := d.Type("abc\n"); err != nil {
		t.Fatal(err)
	}
	jump(500001, 2, 500000*13+4+6)
	jump(500001, 40, 500000*13+4+11)
	jump(1, 1, 7)
	d.Jump(5)
	if _, at := d.Caret(); at != 4 {
		t.Fatalf("byte jump split a rune at %d", at)
	}
}

func TestScatteredEditsRetainOnlyChangedRuns(t *testing.T) {
	f := &disk{data: bytes.Repeat([]byte("abcdef\n"), 9000)}
	d := openDisk(t, f)
	for i := range 1600 {
		d.Jump(int64(7 * i))
		if err := d.Type("!"); err != nil {
			t.Fatal(err)
		}
	}
	var held int
	for _, step := range d.undo {
		held += cap(step.pieces)
	}
	if held > 1600*4 {
		t.Errorf("%d stored piece slots for 1600 single-byte insertions", held)
	}
	save, err := d.StartSave()
	if err != nil {
		t.Fatal(err)
	}
	res, err := save.Write(t.Context(), f)
	if err = d.Saved(save, res, err); err != nil {
		t.Fatal(err)
	}
	for range 24 {
		if !d.Undo() {
			t.Fatal("missing undo")
		}
		settle(t, d, f)
	}
	for range 24 {
		if !d.Redo() {
			t.Fatal("missing redo")
		}
		settle(t, d, f)
	}
	if d.Dirty() || whole(t, d, f) != string(f.data) {
		t.Fatal("save-point lost across undo and redo")
	}
}

func TestSaveBudgetRejectsBeforeLosingEdits(t *testing.T) {
	f := &disk{data: bytes.Repeat([]byte("x"), coreprotocol.MaxSplicePieces/2)}
	d := openDisk(t, f)
	// The final valid alternating file and insertion runs are all saveable.
	d.pieces = nil
	d.add = bytes.Repeat([]byte("y"), len(f.data))
	for i := range f.data {
		d.pieces = append(d.pieces, piece{off: int64(i), n: 1}, piece{off: int64(i), n: 1, add: true})
	}
	d.length = int64(len(d.pieces))
	d.text = bytes.Repeat([]byte("xy"), len(f.data))
	if err := d.Type("z"); err != ErrSaveFirst {
		t.Fatalf("unsaveable edit accepted: %v", err)
	}
	save, err := d.StartSave()
	if err != nil {
		t.Fatal(err)
	}
	res, err := save.Write(t.Context(), f)
	if err = d.Saved(save, res, err); err != nil || !bytes.Equal(f.data, d.text) || d.Dirty() {
		t.Fatalf("existing edits not saveable: %v", err)
	}
}

// caretOf is where a step from the caret searches: after the selection, or
// before it.
func caretOf(d *Doc, forward bool) int64 {
	a, c := d.Caret()
	if forward {
		return max(a, c)
	}
	return min(a, c)
}
