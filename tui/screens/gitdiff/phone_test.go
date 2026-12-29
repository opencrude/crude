package gitdiff

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

const phoneProse = "// Handler answers one request and records how long the work took for the dashboard."

func phoneDocument(t *testing.T) *Document {
	t.Helper()
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("server.go", lines(40, nil), lines(40, map[int]string{20: phoneProse}), gitrepo.AreaWorking),
	}))
	return document
}

func paintPhone(document *Document, width, height int) []string {
	document.Layout(ui.LayoutContext{Touch: true, Compact: true}, ui.Rect{W: width, H: height})
	buf := surface.NewCellBuffer(width, height)
	document.Paint(buf, 0, 0, ui.PaintContext{})
	rows := make([]string, height)
	for y := range rows {
		var row strings.Builder
		for x := range width {
			if char := buf.Get(x, y).Char; char != 0 {
				row.WriteRune(char)
			} else {
				row.WriteByte(' ')
			}
		}
		rows[y] = strings.TrimRight(row.String(), " ")
	}
	return rows
}

func rowWith(t *testing.T, rows []string, text string) int {
	t.Helper()
	for y, row := range rows {
		if strings.Contains(row, text) {
			return y
		}
	}
	t.Fatalf("no row shows %q:\n%s", text, strings.Join(rows, "\n"))
	return -1
}

func click(document *Document, x, y int) ui.EventResult {
	return document.Handle(ui.EventContext{LocalX: x, LocalY: y}, ui.Event{Kind: ui.EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}})
}

// A phone shows every word of a long line without panning: the line breaks
// between words, inside the margins, and copying it gives the source back.
func TestPhoneWrapsLongLinesAtWords(t *testing.T) {
	document := phoneDocument(t)
	const width = 45
	rows := paintPhone(document, width, 40)
	first := rowWith(t, rows, "// Handler")
	var words []string
	last := first
	for y := first; y < len(rows) && strings.Contains(rows[y], "+"); y++ {
		if len([]rune(rows[y])) > width-ui.PhoneMargin {
			t.Fatalf("row %q passes the margin", rows[y])
		}
		_, text, _ := strings.Cut(rows[y], "+")
		words = append(words, strings.Fields(text)...)
		last = y
	}
	if got := strings.Join(words, " "); got != phoneProse || last == first {
		t.Fatalf("the wrapped rows read %q", got)
	}

	// A drag from the first part to the last selects one source line.
	body := document.sourceRect(sideUnified)
	click(document, body.X, first)
	document.Handle(ui.EventContext{LocalX: width - 1, LocalY: last}, ui.Event{Kind: ui.EventMouseMotion, MouseMotion: tea.MouseMotionMsg{Button: tea.MouseLeft}})
	if got := document.SelectedText(); got != phoneProse {
		t.Fatalf("the drag copied %q", got)
	}

	// The same line is one row again where it fits, and a desktop pans it.
	document.Layout(ui.LayoutContext{}, ui.Rect{W: width, H: 40})
	if document.rows.At(document.rows.Len()-1).sub != 0 || document.wrapW != 0 {
		t.Fatal("a desktop document kept the phone's rows")
	}
}

// Find steps to the part of a wrapped line that holds the match.
func TestPhoneFindRevealsTheWrappedPart(t *testing.T) {
	document := phoneDocument(t)
	paintPhone(document, 45, 12)
	document.SetQuery("dashboard")
	settleDocumentSearch(t, document)
	rowWith(t, paintPhone(document, 45, 12), "dashboard")
}

// Every control of the diff is one touch target: the file header folds the
// file, More lists what its buttons do on a desktop, a changed block opens
// its own menu and a gap unfolds.
func TestPhoneDiffControlsAreTouchTargets(t *testing.T) {
	document := phoneDocument(t)
	rows := paintPhone(document, 45, 40)
	header := rowWith(t, rows, "server.go")
	hunk := rowWith(t, rows, "Lines ")
	gap := rowWith(t, rows, "unchanged lines")
	for _, row := range []int{header, hunk, gap} {
		top := document.rows.At(row - 1)
		if end := document.rows.At(row + 1); top.kind != end.kind || top.sub != 0 || end.sub != 2 {
			t.Fatalf("row %d is not one %d-row target", row, ui.PhoneTargetRows)
		}
	}

	labels := func(result ui.EventResult) []string {
		t.Helper()
		if result.Action == nil || result.Action.ID != ActionMore {
			t.Fatalf("no menu: %+v", result.Action)
		}
		var labels []string
		for _, item := range result.Action.Payload.(More).Items {
			labels = append(labels, item.Label)
		}
		return labels
	}
	if got := labels(click(document, 42, header-1)); strings.Join(got, ",") != "Stage file,Discard changes,Open file" {
		t.Fatalf("file menu %v", got)
	}
	result := click(document, 10, hunk+1)
	if got := labels(result); strings.Join(got, ",") != "Stage this change,Discard this change" {
		t.Fatalf("change menu %v", got)
	}
	if more := result.Action.Payload.(More); more.Items[0].Intent.Op != OpStageHunk || more.Items[0].Intent.Comparison.Path != "server.go" {
		t.Fatalf("the menu stages %+v", more.Items[0].Intent)
	}

	before := document.rows.Len()
	click(document, 10, gap)
	if document.rows.Len() <= before {
		t.Fatal("the gap did not unfold")
	}
	click(document, 10, rowWith(t, paintPhone(document, 45, 40), "server.go"))
	if !document.fileCollapsed(0) {
		t.Fatal("the header did not fold its file")
	}
}

// The menu must retain the exact range even after its selection goes away.
func TestPhoneStageLinesKeepsTheSelectedRange(t *testing.T) {
	for _, tc := range []struct {
		area  gitrepo.ChangeArea
		label string
		op    Op
	}{{gitrepo.AreaWorking, "Stage lines", OpStageHunk}, {gitrepo.AreaStaged, "Unstage lines", OpUnstageHunk}} {
		t.Run(tc.label, func(t *testing.T) {
			doc := lineSelectionDocument(tc.area)
			rows := paintPhone(doc, 45, 16)
			x := doc.sourceRect(sideUnified).X
			if !doc.PickText(x, rowWith(t, rows, "one")) {
				t.Fatal("long press did not select a word")
			}
			doc.MovePicked(x+1, rowWith(t, rows, "two"), true, true)
			if got := doc.SelectedText(); got != "one\ntwo" {
				t.Fatalf("picked %q", got)
			}
			result := click(doc, 42, rowWith(t, rows, "a.txt"))
			if result.Action == nil || result.Action.ID != ActionMore {
				t.Fatal("no menu after the long press")
			}
			doc.ClearPicked()
			item := result.Action.Payload.(More).Items[0]
			if item.Label != tc.label || item.Op != tc.op {
				t.Errorf("menu offers %q (%s), want %q", item.Label, item.Op, tc.label)
			}
			checkLineSelection(t, item.Intent, tc.op)
		})
	}
}

func TestPhoneDoesNotStageAcrossHunks(t *testing.T) {
	doc := twoHunkDocument(t, gitrepo.AreaWorking)
	rows := paintPhone(doc, 45, 46)
	x := doc.sourceRect(sideUnified).X
	if !doc.PickText(x, rowWith(t, rows, "ten")) {
		t.Fatal("long press did not select a word")
	}
	doc.MovePicked(x+1, rowWith(t, rows, "forty"), true, true)
	for _, y := range []int{rowWith(t, rows, "a.txt"), rowWith(t, rows, "Lines ")} {
		result := click(doc, 42, y)
		if result.Action == nil || result.Action.ID != ActionMore {
			t.Fatal("no menu for selection across hunks")
		}
		item := result.Action.Payload.(More).Items[0]
		if item.Label != "Stage lines" || item.Op != OpSelectionHint || item.Intent.Op != OpSelectionHint {
			t.Fatalf("cross-hunk menu offered %q (%s)", item.Label, item.Op)
		}
	}
}

// Turning the phone wraps the lines anew and keeps the line at the top.
func TestPhoneTurnKeepsTheTopLine(t *testing.T) {
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{
		comparisonItem("server.go", lines(40, map[int]string{18: phoneProse}), lines(40, map[int]string{18: phoneProse, 20: "changed"}), gitrepo.AreaWorking),
	}))
	paintPhone(document, 45, 8)
	for index := range document.rows.Len() {
		if r := document.rows.At(index); r.kind == rowLine && r.new == 19 {
			document.scroll.ScrollTo(index)
		}
	}
	offset := document.scroll.Offset()
	if top := document.rows.At(offset); top.new != 19 {
		t.Fatalf("the fixture starts at line %d", top.new)
	}
	paintPhone(document, 90, 8)
	if top := document.rows.At(document.scroll.Offset()); top.new != 19 || document.scroll.Offset() >= offset {
		t.Fatalf("after the turn the view starts at line %d", top.new)
	}
}
