package gitdiff

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestGitDiffDragKeepsReadableSyntax(t *testing.T) {
	const source = "var greeting = \"hello\"\n"
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("example.go", "", source, gitrepo.AreaWorking),
	}))
	document.Layout(ui.LayoutContext{}, ui.Rect{W: 80, H: 12})
	lexInView(t, document)
	buf := surface.NewCellBuffer(80, 12)
	document.Paint(buf, 0, 0, ui.PaintContext{})
	x, y := -1, -1
	for row := range 12 {
		for col := range 60 {
			if buf.Get(col, row).Char == 'v' && buf.Get(col+1, row).Char == 'a' && buf.Get(col+2, row).Char == 'r' {
				x, y = col, row
			}
		}
	}
	if x < 0 {
		t.Fatal("fixture source was not painted")
	}
	col := strings.Index(source, "hello")
	if buf.Get(x, y).FG == buf.Get(x+col, y).FG {
		t.Fatal("fixture lacks distinct syntax")
	}
	document.Handle(ui.EventContext{LocalX: x, LocalY: y}, ui.Event{Kind: ui.EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}})
	document.Handle(ui.EventContext{LocalX: x + len(source) - 1, LocalY: y}, ui.Event{Kind: ui.EventMouseMotion, MouseMotion: tea.MouseMotionMsg{Button: tea.MouseLeft}})
	document.Paint(buf, 0, 0, ui.PaintContext{})
	a, b := buf.Get(x, y), buf.Get(x+col, y)
	bg := document.tokens.Color(ui.ColorTextSelection)
	if a.BG != bg || b.BG != bg || a.FG == b.FG || cell.ContrastRatio(a.FG, bg) < 4.5 || cell.ContrastRatio(b.FG, bg) < 4.5 {
		t.Fatalf("drag selection flattened or obscured syntax: %+v %+v", a, b)
	}
	if got := document.SelectedText(); got != strings.TrimSuffix(source, "\n") {
		t.Fatalf("drag selected %q", got)
	}
}

// lexInView runs the syntax jobs a shown document queues, as its owner does.
func lexInView(t *testing.T, document *Document) {
	t.Helper()
	for _, result := range Highlight(t.Context(), document.SyntaxJobs(64)) {
		result.Apply()
	}
}

// Preparing a change set lexes nothing: the diff shows at once, and only the
// files in view are queued for colours, each once.
func TestDocumentLexesOnlyFilesInView(t *testing.T) {
	const source = "var greeting = \"hello\"\n"
	var items []gitrepo.ChangeComparison
	for i := range 40 {
		items = append(items, comparisonItem(fmt.Sprintf("f%02d.go", i), "", source, gitrepo.AreaWorking))
	}
	files := PrepareChanges(items)
	for _, file := range files {
		if file.spans(false) != nil || !file.needsSyntax() {
			t.Fatalf("%s was lexed during preparation", file.Path())
		}
	}
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(files)
	if jobs := document.SyntaxJobs(64); len(jobs) != 0 {
		t.Fatal("a document that is not laid out queued syntax work")
	}
	// Folded files show only their headers and need no colours.
	document.SetAllCollapsed(false)
	document.Layout(ui.LayoutContext{}, ui.Rect{W: 80, H: 12})
	jobs := document.SyntaxJobs(64)
	first, last := document.VisibleFileRange(document.scroll.Viewport())
	if len(jobs) == 0 || len(jobs) != last-first+1 || len(jobs) >= len(files) {
		t.Fatalf("queued %d jobs for files %d..%d of %d", len(jobs), first, last, len(files))
	}
	if again := document.SyntaxJobs(64); len(again) != 0 {
		t.Fatal("queued files were queued again")
	}
	for _, result := range Highlight(t.Context(), jobs) {
		result.Apply()
	}
	if document.files[0].spans(false) == nil || document.files[len(files)-1].spans(false) != nil {
		t.Fatal("colours did not follow the files in view")
	}
	// A cancelled job releases its file for a later pass.
	document.scroll.ScrollTo(document.headerRows[len(files)-1])
	late := document.SyntaxJobs(64)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, result := range Highlight(ctx, late) {
		result.Apply()
	}
	if len(late) == 0 || len(document.SyntaxJobs(64)) != len(late) {
		t.Fatal("a cancelled job kept its files queued")
	}
}

func lines(n int, replace map[int]string) string {
	var text strings.Builder
	for line := 1; line <= n; line++ {
		if value, ok := replace[line]; ok {
			text.WriteString(value)
			text.WriteString("\n")
			continue
		}
		fmt.Fprintf(&text, "line %d\n", line)
	}
	return text.String()
}

func comparisonItem(path, before, after string, area gitrepo.ChangeArea) gitrepo.ChangeComparison {
	return gitrepo.ChangeComparison{
		Change: gitrepo.Change{Path: path, AbsolutePath: "/repo/" + path, Area: area, Code: "M"},
		Comparison: gitrepo.Comparison{Path: path, AbsolutePath: "/repo/" + path, Area: area, Before: []byte(before), After: []byte(after),
			BeforePresent: true, AfterPresent: true, Fingerprint: "fp:" + path},
	}
}

func paint(document *Document, width, height int) string {
	document.Layout(ui.LayoutContext{}, ui.Rect{W: width, H: height})
	buf := surface.NewCellBuffer(width, height)
	document.Paint(buf, 0, 0, ui.PaintContext{})
	var text strings.Builder
	for row := range height {
		for column := range width {
			current := buf.Get(column, row)
			switch {
			case current.Content != "":
				text.WriteString(current.Content)
			case current.Char == 0:
				text.WriteByte(' ')
			case current.Width > 0:
				text.WriteRune(current.Char)
			}
		}
		text.WriteByte('\n')
	}
	return text.String()
}

func TestBlocksKeepThreeContextLinesAndMergeTouchingChanges(t *testing.T) {
	files := PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("a.txt", lines(100, nil), lines(100, map[int]string{10: "ten", 15: "fifteen", 60: "sixty"}), gitrepo.AreaWorking),
	})
	file := files[0]
	if len(file.blocks) != 2 {
		t.Fatalf("blocks=%d want 2 (10 and 15 share context, 60 stands alone)", len(file.blocks))
	}
	first := file.blocks[0]
	if first.oldStart != 6 || first.oldEnd != 18 {
		t.Fatalf("first block old range=[%d,%d) want [6,18)", first.oldStart, first.oldEnd)
	}
	if file.Added != 3 || file.Removed != 3 {
		t.Fatalf("stats +%d -%d", file.Added, file.Removed)
	}
	if file.FirstChangedLine() != 10 {
		t.Fatalf("first changed line=%d", file.FirstChangedLine())
	}
}

func TestDocumentFoldsUnchangedRunsAndExpandsOnClick(t *testing.T) {
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("a.txt", lines(100, nil), lines(100, map[int]string{50: "fifty"}), gitrepo.AreaWorking),
	}))
	text := paint(document, 100, 30)
	for _, want := range []string{"a.txt", "+1 −1", "46 unchanged lines", "fifty", "47 unchanged lines"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "line 20") {
		t.Fatal("unchanged line outside context was painted")
	}
	// One row names the hidden lines and holds the actions of the change
	// after them. It was two rows, before the first line of code.
	rows := strings.Split(text, "\n")
	if !strings.Contains(rows[1], "46 unchanged lines") || !strings.Contains(rows[1], "Stage hunk") || !strings.Contains(rows[2], "line 47") {
		t.Fatalf("the rows above the first line:\n%s\n%s", rows[1], rows[2])
	}
	press := ui.Event{Kind: ui.EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}}
	if result := document.Handle(ui.EventContext{LocalX: 10, LocalY: 1}, press); result.Action != nil {
		t.Fatalf("the hidden lines ran %+v", result.Action)
	}
	text = paint(document, 100, 70)
	if !strings.Contains(text, "line 20") || strings.Contains(text, "line 60") {
		t.Fatalf("only the lines before the change must show:\n%s", text)
	}
	if !strings.Contains(text, "Lines 47–53") || !strings.Contains(text, "Stage hunk") {
		t.Fatalf("the change lost its row when the lines before it opened:\n%s", text)
	}
	document.Handle(ui.EventContext{LocalX: 10, LocalY: rowWith(t, strings.Split(text, "\n"), "47 unchanged lines")}, press)
	if text := paint(document, 100, 120); !strings.Contains(text, "line 90") {
		t.Fatalf("the lines after the change did not open:\n%s", text)
	}
}

// A new file has one change: all of it. A row for that change would repeat the
// file and its actions.
func TestWholeFileChangeHasNoHunkRow(t *testing.T) {
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{comparisonItem("new.txt", "", "one\ntwo\n", gitrepo.AreaUntracked)}))
	rows := strings.Split(paint(document, 100, 10), "\n")
	if !strings.Contains(rows[0], "Stage") || !strings.Contains(rows[1], "one") {
		t.Fatalf("the first line does not follow the header:\n%s\n%s", rows[0], rows[1])
	}
	key := ui.KeyEvent(tea.KeyPressMsg{Code: '+', Text: "+"})
	if result := document.Handle(ui.EventContext{}, key); result.Action == nil || result.Action.Payload.(FileIntent).Op != OpStageHunk {
		t.Fatalf("the hunk key lost its target: %+v", result.Action)
	}
}

// The owner of a lone file shows its name and actions, so the lines start on
// the first row. The commands must still act on the file and its hunks.
func TestOwnerShowsTheTitleOfALoneFile(t *testing.T) {
	document := twoHunkDocument(t, gitrepo.AreaWorking)
	document.SetOwnerChrome(true, true)
	text := paint(document, 100, 12)
	rows := strings.Split(text, "\n")
	if strings.Contains(text, "a.txt") || !strings.Contains(rows[0], "6 unchanged lines") || !strings.Contains(rows[1], "line 7") {
		t.Fatalf("the document still has a header:\n%s", text)
	}
	var labels []string
	for _, action := range document.FileActions() {
		labels = append(labels, action.Label)
	}
	if strings.Join(labels, " ") != "Stage Discard Open" {
		t.Fatalf("actions %q", labels)
	}
	if intent := document.RunFileAction(OpStage).Payload.(FileIntent); intent.Op != OpStage || intent.Comparison.Fingerprint != "fp:a.txt" {
		t.Fatalf("stage intent %+v", intent)
	}
	paint(document, 100, 6)
	if !document.NavigateHunk(1) || document.scroll.Offset() != document.hunkRows[1] {
		t.Fatalf("the next change is at row %d, want %d", document.scroll.Offset(), document.hunkRows[1])
	}
	if document.NavigateHunk(1) || !document.NavigateHunk(-1) || document.scroll.Offset() != 0 {
		t.Fatal("the way back does not end at the first change")
	}
	// Selected lines change what the owner has to show.
	first := rowOf(t, document, "ten")
	click(document, document.unifiedGutter(), first)
	result := document.Handle(ui.EventContext{LocalX: document.unifiedGutter() + 2, LocalY: first}, ui.MouseReleaseEvent(tea.MouseReleaseMsg{Button: tea.MouseLeft}))
	if result.Invalidate&ui.InvalidateLayout == 0 || document.FileActions()[0].Label != "Stage lines" {
		t.Fatalf("a selection of lines asks for no new actions: %v %+v", result.Invalidate, document.FileActions())
	}
}

func TestDocumentStacksFilesWithStickyHeaderAndFold(t *testing.T) {
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("one.txt", lines(30, nil), lines(30, map[int]string{5: "a", 12: "b", 20: "c"}), gitrepo.AreaWorking),
		comparisonItem("two.txt", "x\n", "y\n", gitrepo.AreaStaged),
	}))
	if document.files[0].Key != ChangeKey(gitrepo.Change{Path: "two.txt", Area: gitrepo.AreaStaged}) {
		t.Fatal("staged files must lead the document, matching the Git panel")
	}
	if !document.AllCollapsed() || document.rows.Len() != 2 {
		t.Fatal("initial document should show only its two file headers")
	}
	document.SetAllCollapsed(false)
	document.RevealFile(document.files[1].Key)
	document.scroll.ScrollBy(3)
	text := paint(document, 100, 6)
	if rows := strings.SplitN(text, "\n", 3); !strings.Contains(rows[1], "one.txt") {
		t.Fatalf("scrolled body lost its sticky file header: %q", rows[1])
	}
	document.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventKey, Key: tea.KeyPressMsg{Code: 'z', Text: "z"}})
	if !document.fileCollapsed(1) {
		t.Fatal("z did not fold the current file")
	}
	if text := paint(document, 100, 20); strings.Contains(text, "line 5") || !strings.Contains(text, "one.txt") {
		t.Fatalf("folded file still shows its body:\n%s", text)
	}
}

func TestDoubleClickOpensTheExactLine(t *testing.T) {
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("a.txt", lines(20, nil), lines(20, map[int]string{10: "ten"}), gitrepo.AreaWorking),
	}))
	paint(document, 100, 30)
	target := -1
	for index, r := range document.rows.All() {
		if r.kind == rowLine && r.lk == lineAdded {
			target = index
		}
	}
	click := ui.Event{Kind: ui.EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}}
	if result := document.Handle(ui.EventContext{LocalX: 20, LocalY: target}, click); result.Action != nil {
		t.Fatal("single click must not open the editor")
	}
	result := document.Handle(ui.EventContext{LocalX: 20, LocalY: target}, click)
	intent, ok := result.Action.Payload.(FileIntent)
	if !ok || intent.Op != OpOpen || intent.Line != 10 || intent.Change.AbsolutePath != "/repo/a.txt" {
		t.Fatalf("double click intent=%+v", result.Action)
	}
	document.lastClickAt = time.Time{}
}

func TestHeaderActionsMatchAreaAndReadOnly(t *testing.T) {
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("w.txt", "a\n", "b\n", gitrepo.AreaWorking),
	}))
	text := paint(document, 100, 10)
	if !strings.Contains(text, "Stage") || !strings.Contains(text, "Discard") || !strings.Contains(text, "Open") {
		t.Fatalf("working header actions:\n%s", text)
	}
	actions, _ := document.headerLayout(0, 100)
	stage := actions[0]
	result := document.Handle(ui.EventContext{LocalX: stage.x + 1, LocalY: 0}, ui.Event{Kind: ui.EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}})
	if intent, ok := result.Action.Payload.(FileIntent); !ok || intent.Op != OpStage || intent.Comparison.Fingerprint != "fp:w.txt" {
		t.Fatalf("stage click=%+v", result.Action)
	}
	document.SetReadOnly(true)
	if text := paint(document, 100, 10); strings.Contains(text, "Discard") {
		t.Fatalf("read-only document offers mutations:\n%s", text)
	}
}

func TestDiffRowButtonsShareHoverAndExactTargets(t *testing.T) {
	const w, h = 100, 10
	th := theme.DefaultDark()
	document := twoHunkDocument(t, gitrepo.AreaWorking)
	host := ui.NewHost(th, document)
	host.Resize(w, h)
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	for _, step := range []struct {
		label string
		op    Op
	}{{" Stage ", OpStage}, {" Stage hunk ", OpStageHunk}} {
		x, y := -1, -1
		for i, line := range strings.Split(paint(document, w, h), "\n") {
			if at := strings.Index(line, step.label); at >= 0 {
				x, y = len([]rune(line[:at])), i
				break
			}
		}
		if x < 0 {
			t.Fatalf("no visible %s target", step.label)
		}
		host.Handle(tea.MouseMotionMsg{X: x + len(step.label) - 1, Y: y})
		host.Paint(buf)
		if c := buf.Get(x, y); c.BG != document.tokens.Color(ui.ColorHover) {
			t.Fatalf("%s hover does not cover its painted control: %+v", step.label, c)
		}
		result := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		if result.Action == nil {
			t.Fatalf("%s does not activate at its painted edge", step.label)
		}
		intent, ok := result.Action.Payload.(FileIntent)
		if !ok || intent.Op != step.op || intent.Comparison.Fingerprint != document.files[0].Comparison.Fingerprint {
			t.Fatalf("%s returned the wrong intent: %+v", step.label, result.Action)
		}
		host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	}
}

func TestSplitPresentationAlignsSidesAndFallsBackWhenNarrow(t *testing.T) {
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("a.txt", lines(10, nil), lines(10, map[int]string{5: "five"}), gitrepo.AreaWorking),
	}))
	document.SetPresentation(Split)
	text := paint(document, 140, 20)
	if document.Presented() != Split {
		t.Fatal("wide document did not split")
	}
	for row := range strings.SplitSeq(text, "\n") {
		if strings.Contains(row, "five") && !strings.Contains(row, "line 5") {
			t.Fatalf("split row does not pair old and new: %q", row)
		}
	}
	paint(document, 80, 20)
	if document.Presented() != Unified || document.Presentation() != Split {
		t.Fatal("narrow document must present unified while keeping the split preference")
	}
}

func TestSplitDocumentDividerMovesPaintAndHitTestingTogether(t *testing.T) {
	const width, height = 140, 20
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetReadOnly(true)
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("a.txt", "same\nold line\n", "same\nnew line\n", gitrepo.AreaWorking),
	}))
	document.SetPresentation(Split)
	host := ui.NewHost(theme.DefaultDark(), document)
	host.Resize(width, height)
	buf := surface.NewCellBuffer(width, height)
	host.Paint(buf)
	x, y := -1, -1
	for row := 0; row < height && y < 0; row++ {
		for col := range width {
			if buf.Get(col, row).Char == '│' {
				x, y = col, row
				break
			}
		}
	}
	if x < 0 {
		t.Fatal("no divider between aligned text")
	}
	host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: x - 15, Y: y, Button: tea.MouseLeft})
	host.Paint(buf)
	if buf.Get(x-15, y).Char != '│' || buf.Get(x, y).Char == '│' {
		t.Fatal("the comparison did not repaint its divider at the dragged position")
	}
	if document.sideAt(x-14) != sideNew || host.HitTest(x-15, 0) != document.ID() {
		t.Fatal("text hit testing did not follow the split or a full-width header was intercepted")
	}
}

func twoHunkDocument(t *testing.T, area gitrepo.ChangeArea) *Document {
	t.Helper()
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("a.txt", lines(60, nil), lines(60, map[int]string{10: "ten", 40: "forty"}), area),
	}))
	paint(document, 120, 40)
	return document
}

func rowOf(t *testing.T, document *Document, text string) int {
	t.Helper()
	for index := range document.rows.All() {
		if line, ok := document.lineText(index, sideUnified); ok && strings.TrimSpace(line) == text {
			if document.rows.At(index).lk != lineDeleted {
				return index
			}
		}
	}
	t.Fatalf("no row %q", text)
	return -1
}

func TestDragSelectsAndCopiesSourceTextOnly(t *testing.T) {
	document := twoHunkDocument(t, gitrepo.AreaWorking)
	start, end := rowOf(t, document, "line 8"), rowOf(t, document, "ten")
	gutter := document.unifiedGutter()
	click := ui.Event{Kind: ui.EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}}
	document.Handle(ui.EventContext{LocalX: gutter + 5, LocalY: start}, click)
	document.Handle(ui.EventContext{LocalX: gutter + 3, LocalY: end}, ui.Event{Kind: ui.EventMouseMotion})
	if got := document.SelectedText(); got != "8\nline 9\nline 10\nten" {
		t.Fatalf("selection=%q", got)
	}
	result := document.Handle(ui.EventContext{LocalX: gutter + 3, LocalY: end}, ui.MouseReleaseEvent(tea.MouseReleaseMsg{Button: tea.MouseLeft}))
	if result.Cmd != nil || document.selection.dragging || document.SelectedText() != "8\nline 9\nline 10\nten" {
		t.Fatal("release must keep the source range without copying")
	}
	if got := document.SelectionForCopy(gutter+5, start); got != "8\nline 9\nline 10\nten" {
		t.Fatalf("context copy=%q", got)
	}
	if got := document.SelectionForCopy(gutter-1, start); got != "" {
		t.Fatalf("gutter exposed the text selection: %q", got)
	}
	if copy := document.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})); copy.Cmd == nil {
		t.Fatal("Ctrl+C did not copy the retained source text")
	}
}

func TestKeyboardSelectionAndCopyChord(t *testing.T) {
	document := twoHunkDocument(t, gitrepo.AreaWorking)
	document.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventKey, Key: tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModShift}})
	document.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventKey, Key: tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModShift}})
	if got := document.SelectedText(); strings.Count(got, "\n") != 1 {
		t.Fatalf("two whole lines expected, got %q", got)
	}
	result := document.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventKey, Key: tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}})
	if result.Cmd == nil {
		t.Fatal("Ctrl+C did not copy the selection")
	}
	document.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventKey, Key: tea.KeyPressMsg{Code: tea.KeyEsc}})
	if document.selection.active {
		t.Fatal("Esc kept the selection")
	}
}

func TestFindMatchesAcrossHunksAndSteps(t *testing.T) {
	document := twoHunkDocument(t, gitrepo.AreaWorking)
	document.SetQuery("FORTY")
	settleDocumentSearch(t, document)
	if got := document.FindState(); got != (ui.FindState{Count: 1}) {
		t.Fatalf("state=%+v", got)
	}
	document.SetQuery("line 1")
	settleDocumentSearch(t, document)
	total := len(document.search.Matches)
	if total < 3 {
		t.Fatalf("matches=%d", total)
	}
	document.NextMatch(false)
	document.NextMatch(true)
	document.NextMatch(true)
	if document.search.Active != total-1 {
		t.Fatalf("previous wrapped to %d, want %d", document.search.Active, total-1)
	}
	document.SetQuery("nothing here")
	settleDocumentSearch(t, document)
	if got := document.FindState(); got != (ui.FindState{Current: -1}) {
		t.Fatalf("state=%+v", got)
	}
}

func TestHunkKeysTargetTheCurrentHunkRange(t *testing.T) {
	document := twoHunkDocument(t, gitrepo.AreaWorking)
	paint(document, 120, 8)
	document.NavigateHunk(1)
	document.NavigateHunk(1)
	result := document.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventKey, Key: tea.KeyPressMsg{Code: '+', Text: "+"}})
	intent, ok := result.Action.Payload.(FileIntent)
	if !ok || intent.Op != OpStageHunk || intent.Hunk.OldStart != 36 || intent.Hunk.OldEnd != 43 {
		t.Fatalf("stage hunk intent=%+v", result.Action)
	}
	result = document.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventKey, Key: tea.KeyPressMsg{Code: 'x', Text: "x"}})
	if intent := result.Action.Payload.(FileIntent); intent.Op != OpDiscardHunk {
		t.Fatalf("discard hunk intent=%+v", intent)
	}
	staged := twoHunkDocument(t, gitrepo.AreaStaged)
	result = staged.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventKey, Key: tea.KeyPressMsg{Code: '+', Text: "+"}})
	if intent := result.Action.Payload.(FileIntent); intent.Op != OpUnstageHunk {
		t.Fatalf("staged + must unstage the hunk, got %s", intent.Op)
	}
	if result := staged.Handle(ui.EventContext{}, ui.Event{Kind: ui.EventKey, Key: tea.KeyPressMsg{Code: 'x', Text: "x"}}); result.Action != nil {
		t.Fatal("staged hunks cannot be discarded from the working tree")
	}
	if text := paint(document, 120, 8); !strings.Contains(text, "Stage hunk") || !strings.Contains(text, "Discard hunk") {
		t.Fatalf("hunk header actions missing:\n%s", text)
	}
}

func TestSelectedDiffLinesStayInsideOneHunk(t *testing.T) {
	doc := twoHunkDocument(t, gitrepo.AreaWorking)
	paint(doc, 80, 40)
	first := rowOf(t, doc, "ten")
	doc.selection = selection{anchor: point{row: first}, end: point{row: first, column: 3}, side: sideUnified, active: true}
	key := ui.Event{Kind: ui.EventKey, Key: tea.KeyPressMsg{Code: '+', Text: "+"}}
	result := doc.Handle(ui.EventContext{}, key)
	if result.Action == nil {
		t.Fatal("selected diff line did not produce an action")
	}
	intent := result.Action.Payload.(FileIntent)
	if !intent.SelectedLines || intent.Op != OpStageHunk || intent.Hunk != (gitrepo.HunkRange{OldStart: 10, OldEnd: 10, NewStart: 9, NewEnd: 10}) {
		t.Fatalf("stage selection intent = %+v", intent)
	}
	doc.selection.end = point{row: rowOf(t, doc, "forty"), column: 5}

	checkHint := func(result ui.EventResult) {
		t.Helper()
		if result.Action == nil || result.Action.ID != ActionFile || result.Action.Payload.(FileIntent).Op != OpSelectionHint || !doc.HasActiveSelection() {
			t.Fatalf("a selection across two hunks must only explain how to select: %+v", result.Action)
		}
	}
	checkHint(doc.Handle(ui.EventContext{}, key))
	actions, _ := doc.headerLayout(0, doc.actionEnd())
	checkHint(click(doc, actions[0].x, 0))
	hunk := doc.hunkLayout(0, 0, doc.actionEnd())
	checkHint(click(doc, hunk[0].x, rowWith(t, strings.Split(paint(doc, 80, 40), "\n"), "6 unchanged lines")))
}

// A drag to column zero of the third added line selects only the first two.
// Use the painted hit target, not a keyboard command after the click.
func TestDragStagesOnlyLinesTouchedByTheSelection(t *testing.T) {
	for _, tc := range []struct {
		area  gitrepo.ChangeArea
		label string
		op    Op
	}{{gitrepo.AreaWorking, "Stage lines", OpStageHunk}, {gitrepo.AreaStaged, "Unstage lines", OpUnstageHunk}} {
		for _, reverse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/reverse=%t", tc.label, reverse), func(t *testing.T) {
				doc := lineSelectionDocument(tc.area)
				paint(doc, 80, 12)
				start, end := rowOf(t, doc, "one"), rowOf(t, doc, "three")
				if reverse {
					start, end = end, start
				}
				x := doc.sourceRect(sideUnified).X
				click(doc, x, start)
				doc.Handle(ui.EventContext{LocalX: x, LocalY: end}, ui.MouseReleaseEvent(tea.MouseReleaseMsg{Button: tea.MouseLeft}))
				if got := doc.SelectedText(); got != "one\ntwo\n" {
					t.Fatalf("drag selected %q", got)
				}
				header, _, _ := strings.Cut(paint(doc, 80, 12), "\n")
				if !strings.Contains(header, tc.label) {
					t.Errorf("expected %q in %q", tc.label, header)
				}
				actions, _ := doc.headerLayout(0, doc.actionEnd())
				result := click(doc, actions[0].x+1, 0)
				if result.Action == nil || result.Action.ID != ActionFile {
					t.Fatalf("header did not act: %+v", result.Action)
				}
				checkLineSelection(t, result.Action.Payload.(FileIntent), tc.op)
				hunk := doc.hunkLayout(0, 0, doc.actionEnd())
				checkLineSelection(t, click(doc, hunk[0].x+1, 1).Action.Payload.(FileIntent), tc.op)
				keys := "+s"
				if tc.op == OpUnstageHunk {
					keys += "-u"
				}
				for _, k := range keys {
					result := doc.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: k, Text: string(k)}))
					checkLineSelection(t, result.Action.Payload.(FileIntent), tc.op)
				}
				doc.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: tea.KeyEsc}))
				if strings.Contains(paint(doc, 80, 12), tc.label) {
					t.Fatal("Esc kept a line action")
				}
				actions, _ = doc.headerLayout(0, doc.actionEnd())
				whole := click(doc, actions[0].x, 0).Action.Payload.(FileIntent)
				wantFile := OpStage
				if tc.op == OpUnstageHunk {
					wantFile = OpUnstage
				}
				if whole.SelectedLines || whole.Op != wantFile {
					t.Fatalf("Esc did not restore the file action: %s", whole.Op)
				}
			})
		}
	}
}

func lineSelectionDocument(area gitrepo.ChangeArea) *Document {
	doc := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	doc.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{comparisonItem("a.txt", lines(10, nil), lines(10, nil)+"one\ntwo\nthree\n", area)}))
	return doc
}

func checkLineSelection(t *testing.T, intent FileIntent, op Op) {
	t.Helper()
	want := gitrepo.HunkRange{OldStart: 10, OldEnd: 10, NewStart: 10, NewEnd: 12}
	if intent.Op != op || !intent.SelectedLines || intent.Hunk != want || intent.Comparison.Fingerprint != "fp:a.txt" {
		t.Fatalf("got %s, selected=%t, range=%+v; want %s %+v", intent.Op, intent.SelectedLines, intent.Hunk, op, want)
	}
}

func TestUnchangedRereadKeepsSelection(t *testing.T) {
	document := twoHunkDocument(t, gitrepo.AreaWorking)
	document.selectCurrentFile()
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("a.txt", lines(60, nil), lines(60, map[int]string{10: "ten", 40: "forty"}), gitrepo.AreaWorking),
	}))
	if !document.selection.active {
		t.Fatal("an identical re-read cleared the selection")
	}
}

// The headers of changed files are a table: each action and the end of the
// counts have one column, whatever a file can do.
func TestFileHeadersKeepTheirColumns(t *testing.T) {
	staged := comparisonItem("staged.txt", lines(3, nil), lines(3, map[int]string{2: "two"}), gitrepo.AreaStaged)
	working := comparisonItem("working.txt", lines(30, nil), lines(30, map[int]string{2: "two", 20: "twenty"}), gitrepo.AreaWorking)
	fresh := comparisonItem("fresh.txt", "", lines(12, nil), gitrepo.AreaUntracked)
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{staged, working, fresh}))
	document.SetAllCollapsed(true)
	text := paint(document, 100, 10)
	end := func(name, value string) int {
		t.Helper()
		for row := range strings.SplitSeq(text, "\n") {
			if before, _, ok := strings.Cut(row, value); ok && strings.Contains(row, name) {
				return rendering.VisibleWidth(before)
			}
		}
		t.Fatalf("no %q in the row of %s:\n%s", value, name, text)
		return 0
	}
	if a, b, c := end("staged", "Unstage"), end("working", "Stage"), end("fresh", "Stage"); a != b || b != c {
		t.Errorf("the first action starts at %d, %d and %d:\n%s", a, b, c, text)
	}
	if a, b, c := end("staged", "Open"), end("working", "Open"), end("fresh", "Open"); a != b || b != c {
		t.Errorf("Open starts at %d, %d and %d:\n%s", a, b, c, text)
	}
	if a, b := end("staged", "−1"), end("working", "−2"); a != b || strings.Contains(text, "−0") || strings.Contains(text, "+0") {
		t.Errorf("the counts end at %d and %d, or a zero shows:\n%s", a+2, b+2, text)
	}
}
