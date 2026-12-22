package shellfooter

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// hintSegments is a realistic compact guidance group (editor focus): three
// ranked hints plus the Help entry, 61 columns wide.
func hintSegments() []Segment {
	return []Segment{
		{Text: "Ctrl+F find", Priority: 3},
		{Text: "Ctrl+] next tab", Priority: 3},
		{Text: "Ctrl+1 focus file tree", Priority: 3},
		{Text: "Help", Action: "help", Priority: 1},
	}
}

func paintFooter(t *testing.T, projection Projection, width int) (*Screen, string) {
	t.Helper()
	screen, _, buf := paintFooterBuffer(theme.DefaultDark(), projection, width)
	return screen, strings.TrimRight(rowText(buf, 1), " ")
}

// paintFooterBuffer paints the footer on its own buffer so tests can inspect the
// painted fills, not just the text.
func paintFooterBuffer(th *theme.Theme, projection Projection, width int) (*Screen, *ui.Host, *surface.CellBuffer) {
	screen := New(th, ui.DefaultRegistry())
	screen.SetProjection(projection)
	host := ui.NewHost(th, screen)
	host.Resize(width, 2)
	buf := surface.NewCellBuffer(width, 2)
	host.Paint(buf)
	return screen, host, buf
}

func rowText(buf *surface.CellBuffer, y int) string {
	var b strings.Builder
	for x := 0; x < buf.Width(); x++ {
		if c := buf.Get(x, y); c.Char != 0 {
			b.WriteRune(c.Char)
		} else {
			b.WriteRune(' ')
		}
	}
	return b.String()
}

func railColumns(width int) (int, int) {
	return ui.ShellContentRail(ui.NewTokenSet(theme.DefaultDark()), width)
}

func firstTextColumn(row string) int {
	for index, r := range []rune(row) {
		if r != ' ' {
			return index
		}
	}
	return -1
}

func lastTextColumn(row string) int {
	runes := []rune(row)
	for index, rune := range slices.Backward(runes) {
		if rune != ' ' {
			return index
		}
	}
	return -1
}

// The guidance group (contextual hints, then Help) owns the left rail and the
// quieter status group is right-aligned on the shared content rails.
func TestGuidanceGroupLeadsAndStatusGroupTrails(t *testing.T) {
	const width = 100
	projection := Projection{
		Left:  []Segment{{Text: "Ctrl+P attach file", Priority: 3}, {Text: "Help", Action: "help", Priority: 1}},
		Right: []Segment{{Text: "LSP 3", Action: "workspace", Priority: 4}, {Text: "Status", Action: "workspace", Priority: 5}},
	}
	_, row := paintFooter(t, projection, width)
	left, right := railColumns(width)
	if got := firstTextColumn(row); got != left {
		t.Fatalf("guidance group starts at column %d, want shared left rail %d: %q", got, left, row)
	}
	if got := lastTextColumn(row); got != right-1 {
		t.Fatalf("status group ends at column %d, want shared right rail %d: %q", got, right-1, row)
	}
	if !strings.HasPrefix(row[left:], "Ctrl+P attach file · Help") {
		t.Fatalf("left rail does not lead with the guidance group: %q", row)
	}
	if !strings.HasSuffix(row, "LSP 3 · Status") {
		t.Fatalf("right rail does not carry the status group: %q", row)
	}
}

// The status group owns at most half the row, so it can never truncate the
// guidance group: a full compact hint set stays readable beside a short
// status group even when that hint set is wider than half the row.
func TestStatusGroupNeverTruncatesTheGuidanceGroup(t *testing.T) {
	const width = 100 // inner row 96, half 48 < the 61-column hint set
	projection := Projection{
		Left:  hintSegments(),
		Right: []Segment{{Text: "Status", Action: "workspace", Priority: 5}},
	}
	_, row := paintFooter(t, projection, width)
	for _, text := range []string{"Ctrl+F find", "Ctrl+] next tab", "Ctrl+1 focus file tree", "Help"} {
		if !strings.Contains(row, text) {
			t.Fatalf("guidance hint %q dropped by the status group: %q", text, row)
		}
	}
	if !strings.HasSuffix(row, "Status") {
		t.Fatalf("status group not right-aligned: %q", row)
	}
}

// A demanding status group is capped at half the row and is right-aligned: it
// still ends on the shared right rail and never reaches into the guidance
// group's half.
func TestStatusGroupIsCappedAtHalfTheRow(t *testing.T) {
	const width = 100
	projection := Projection{
		Left: hintSegments(),
		Right: []Segment{
			{Text: "LSP 3 failed", Action: "workspace", Priority: 1},
			{Text: "Tests failing: 12", Action: "workspace", Priority: 1},
			{Text: "9 background agents", Action: "activity", Priority: 1},
			{Text: "Status", Action: "workspace", Priority: 5},
		},
	}
	_, row := paintFooter(t, projection, width)
	left, right := railColumns(width)
	if got := firstTextColumn(row); got != left {
		t.Fatalf("guidance group starts at column %d, want shared left rail %d: %q", got, left, row)
	}
	if got := lastTextColumn(row); got != right-1 {
		t.Fatalf("status group ends at column %d, want shared right rail %d: %q", got, right-1, row)
	}
	status := "LSP 3 failed · Tests failing: 12 · Status"
	if !strings.HasSuffix(row, status) {
		t.Fatalf("status group lost its own capacity (or order): %q", row)
	}
	if start := strings.Index(row, status); start < left+(right-left)/2 {
		t.Fatalf("status group starts at %d, inside the guidance group's half of the row: %q", start, row)
	}
}

// Both groups keep their hit targets after the move: the guidance group is
// hit-tested from the left rail, the status group from its right-aligned
// origin, and non-actionable hints stay inert.
func TestMovedGroupsKeepTheirHitTargets(t *testing.T) {
	const width = 100
	projection := Projection{
		Left:  []Segment{{Text: "Ctrl+P attach file", Priority: 3}, {Text: "Help", Action: "help", Priority: 1}},
		Right: []Segment{{Text: "Status", Action: "workspace", Priority: 5}},
	}
	_, host, buf := paintFooterBuffer(theme.DefaultDark(), projection, width)
	row := rowText(buf, 1)
	click := func(column int) ui.EventResult {
		return host.Handle(tea.MouseClickMsg{X: column, Y: 1, Button: tea.MouseLeft})
	}
	for _, target := range []struct{ text, action string }{{"Help", "help"}, {"Status", "workspace"}} {
		res := click(strings.Index(row, target.text))
		if !res.Handled || res.Cmd == nil {
			t.Fatalf("click on %q (column %d) unresolved: %+v", target.text, strings.Index(row, target.text), res)
		}
		msg, ok := res.Cmd().(ActionMsg)
		if !ok || msg.Action != target.action {
			t.Fatalf("click on %q emitted %#v, want action %q", target.text, res.Cmd(), target.action)
		}
	}
	if res := click(strings.Index(row, "Ctrl+P attach file")); res.Handled || res.Cmd != nil {
		t.Fatalf("non-actionable hint became clickable: %+v", res)
	}
}

func TestPillIconsFitAndActivateWithTheirLabels(t *testing.T) {
	projection := Projection{Right: []Segment{
		{Text: "Git", Icon: "⑂", Pill: true, Action: "git", Priority: 1},
		{Text: "Workspace", Icon: "▦", Pill: true, Action: "workspace"},
	}}
	for _, width := range []int{80, 24} {
		screen, host, buf := paintFooterBuffer(theme.DefaultDark(), projection, width)
		row := rowText(buf, 1)
		for _, segment := range projection.Right {
			bounds, ok := screen.SegmentBounds(segment.Action)
			if !ok {
				if len(screen.Overflow()) == 0 || !strings.Contains(row, "More") {
					t.Fatalf("%d columns: %s is neither visible nor in More: %q", width, segment.Action, row)
				}
				continue
			}
			label := segment.Icon + " " + segment.Text
			if !strings.Contains(row, label) {
				t.Fatalf("%d columns: missing complete icon and label %q: %q", width, label, row)
			}
			result := host.Handle(tea.MouseClickMsg{X: bounds.X + 1, Y: 1, Button: tea.MouseLeft})
			if !result.Handled || result.Cmd == nil {
				t.Fatalf("%d columns: icon for %s did not respond", width, segment.Action)
			}
			if msg, ok := result.Cmd().(ActionMsg); !ok || msg.Action != segment.Action {
				t.Fatalf("%d columns: icon for %s sent %#v", width, segment.Action, msg)
			}
		}
	}
}

func TestPillNavigationPreservesGuidanceAndFeedback(t *testing.T) {
	right := []Segment{
		{Text: "Problems", Pill: true, Action: "problems", Priority: 1},
		{Text: "Notices", Pill: true, Action: "notices", Priority: 1},
		{Text: "Terminals", Pill: true, Action: "terminals", Priority: 1},
		{Text: "Git", Pill: true, Action: "git", Priority: 1},
		{Text: "Board", Pill: true, Action: "board"},
		{Text: "Memory", Pill: true, Action: "memory"},
		{Text: "Performance", Pill: true, Action: "performance"},
		{Text: "Workspace", Pill: true, Action: "workspace"},
	}
	for _, test := range []struct {
		name string
		left []Segment
	}{
		{"guidance", []Segment{{Text: "Alt+Enter new line", Priority: 3}, {Text: "Ctrl+P attach file", Priority: 3}, {Text: "Help", Action: "help", Priority: 1}}},
		{"feedback", []Segment{{Text: "Samuel sub Rebecca · Researcher completed"}, {Text: "Help", Action: "help", Priority: 1}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			screen, row := paintFooter(t, Projection{Left: test.left, Right: right}, 120)
			for _, segment := range test.left {
				if !strings.Contains(row, segment.Text) {
					t.Fatalf("navigation crowded out %q: %q", segment.Text, row)
				}
			}
			if !strings.Contains(row, "Performance") || !strings.Contains(row, "More") || len(screen.Overflow()) == 0 {
				t.Fatalf("navigation did not retain Performance and explicit overflow: %q", row)
			}
		})
	}
}

// The open panel's pill and pills that need attention stay on a narrow rail;
// hints and quieter destinations give way to them, not the other way round.
func TestNarrowFooterKeepsTheOpenPanelAndAttentionPills(t *testing.T) {
	right := []Segment{
		{Text: "Problems: off", Pill: true, Action: "problems", Priority: 1},
		{Text: "2 Notices", Pill: true, Attention: true, Action: "notices", Priority: 1},
		{Text: "Terminals", Pill: true, Action: "terminals", Priority: 1},
		{Text: "Git", Pill: true, Action: "git", Priority: 1},
		{Text: "Board", Pill: true, Action: "board"},
		{Text: "Memory", Pill: true, Action: "memory"},
		{Text: "Performance", Pill: true, Action: "performance"},
		{Text: "Workspace", Pill: true, Active: true, Action: "workspace"},
	}
	left := []Segment{
		{Text: "Ctrl+F find", Priority: 3}, {Text: "Ctrl+G go to line", Priority: 3},
		{Text: "Ctrl+] next tab", Priority: 3}, {Text: "Ctrl+1 focus file tree", Priority: 3},
	}
	for _, width := range []int{60, 52, 80} {
		_, row := paintFooter(t, Projection{Left: left, Right: right}, width)
		for _, want := range []string{"2 Notices", "Workspace", "More"} {
			if !strings.Contains(row, want) {
				t.Fatalf("width %d dropped %q: %q", width, want, row)
			}
		}
		if !strings.Contains(row, "Ctrl+F find") {
			t.Fatalf("width %d dropped every hint: %q", width, row)
		}
	}
}

func TestReservedGuidanceDoesNotMoveTheProblemsButton(t *testing.T) {
	p := Projection{ReserveGuidance: true,
		Left: []Segment{{Text: "Checking"}},
		Right: []Segment{
			{Text: "6✕ Problems", Pill: true, Action: "problems", Active: true, Attention: true},
			{Text: "Notices", Pill: true, Action: "notices"},
			{Text: "Terminals", Pill: true, Action: "terminals"},
			{Text: "Git", Pill: true, Action: "git"},
			{Text: "Board", Pill: true, Action: "board"},
			{Text: "Memory", Pill: true, Action: "memory"},
			{Text: "Performance", Pill: true, Action: "performance"},
			{Text: "Workspace", Pill: true, Action: "workspace"},
		},
	}
	screen, host, buf := paintFooterBuffer(theme.DefaultDark(), p, 80)
	first, ok := screen.SegmentBounds("problems")
	if !ok {
		t.Fatal("the Problems button is not visible")
	}
	for _, status := range [][]Segment{
		{{Text: "Checking"}, {Text: "rust-analyzer 2/3"}},
		{{Text: "Enter go to problem"}, {Text: "Ctrl+C copy"}},
		nil,
	} {
		p.Left = status
		screen.SetProjection(p)
		host.MarkLayout()
		host.Paint(buf)
		if got, ok := screen.SegmentBounds("problems"); !ok || got != first {
			t.Fatalf("status moved the Problems button: %v → %v", first, got)
		}
	}
}

func TestNarrowFooterKeepsTheStartOfLongFeedback(t *testing.T) {
	right := []Segment{
		{Text: "Notices", Pill: true, Action: "notices"},
		{Text: "Workspace", Pill: true, Action: "workspace"},
	}
	for _, width := range []int{40, 60} {
		_, row := paintFooter(t, Projection{
			Left:  []Segment{{Text: "Fast mode on for the next request and billed at the provider's rate"}},
			Right: right,
		}, width)
		if !strings.Contains(row, "Fast mode on") || !strings.Contains(row, "…") {
			t.Fatalf("width %d lost the feedback instead of truncating it: %q", width, row)
		}
	}
}

func BenchmarkFooterOverflowPaint(b *testing.B) {
	screen := New(theme.DefaultDark(), ui.DefaultRegistry())
	screen.SetProjection(Projection{
		Left: []Segment{{Text: "Alt+Enter new line", Priority: 3}, {Text: "Ctrl+P attach file", Priority: 3}, {Text: "Help", Action: "help", Priority: 1}},
		Right: []Segment{
			{Text: "Problems", Pill: true, Action: "problems", Priority: 1},
			{Text: "Notices", Pill: true, Action: "notices", Priority: 1},
			{Text: "Terminals", Pill: true, Action: "terminals", Priority: 1},
			{Text: "Git", Pill: true, Action: "git", Priority: 1},
			{Text: "Board", Pill: true, Action: "board"},
			{Text: "Memory", Pill: true, Action: "memory"},
			{Text: "Performance", Pill: true, Action: "performance"},
			{Text: "Workspace", Pill: true, Action: "workspace"},
		},
	})
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(120, 2)
	buf := surface.NewCellBuffer(120, 2)
	host.Paint(buf)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		host.Paint(buf)
	}
}

func TestFooterRepaintClearsReplacedNavigation(t *testing.T) {
	screen, host, buf := paintFooterBuffer(theme.DefaultDark(), Projection{Right: stripSegments()}, 36)
	if len(screen.Overflow()) == 0 {
		t.Fatal("fixture did not exercise retained overflow")
	}
	screen.SetProjection(Projection{Right: []Segment{{Text: "Performance", Action: "performance", Pill: true}}})
	host.MarkLayout()
	host.Paint(buf)
	if _, ok := screen.SegmentBounds("performance"); len(screen.Overflow()) != 0 || len(screen.Children()) != 1 || !ok {
		t.Fatalf("repaint retained old destinations: overflow=%+v", screen.Overflow())
	}
	screen.SetProjection(Projection{})
	host.MarkLayout()
	host.Paint(buf)
	if len(screen.Overflow()) != 0 || len(screen.Children()) != 0 || strings.TrimSpace(rowText(buf, 1)) != "" {
		t.Fatal("empty projection retained footer ink or actions")
	}
}

// Icons and names are parts of one button, including the cells between
// labels. Short screens and notices must not displace any destination.
func TestDockSharesTheStripAsWidePressAreas(t *testing.T) {
	th := theme.DefaultDark()
	dock := []Segment{
		{Text: "Files", Icon: "F", Action: "phone.files"},
		{Text: "Agents", Icon: "A", Action: "phone.agents", Active: true},
		{Text: "More", Icon: "M", Action: "footer-more"},
		{Text: "Edit", Icon: "E", Action: "phone.edit"},
		{Text: "Save", Icon: "S", Action: "phone.save"},
	}
	for _, size := range []ui.Size{{W: 45, H: 3}, {W: 45, H: 2}, {W: 32, H: 2}, {W: 45, H: 1}} {
		screen := New(th, ui.DefaultRegistry())
		screen.SetProjection(Projection{Dock: dock, Phone: true})
		host := ui.NewHost(th, screen)
		host.Resize(size.W, size.H)
		buf := surface.NewCellBuffer(size.W, size.H)
		host.Paint(buf)
		x := 0
		for _, item := range dock {
			r, ok := screen.SegmentBounds(item.Action)
			if !ok || r.X != x || r.H != size.H || r.W < size.W/len(dock) || r.W > size.W/len(dock)+1 {
				t.Fatalf("%+v %s: %+v", size, item.Text, r)
			}
			// All labels disappear together when the smallest share
			// cannot hold "Agents" and a gap, even on a wider share.
			if size.W < 7*len(dock) {
				if got := strings.TrimSpace(rowText(buf, (size.H-1)/2)[x : x+r.W]); got != item.Icon {
					t.Fatalf("narrow dock: %q, want %q", got, item.Icon)
				}
			} else if size.H >= 2 {
				for y, want := range []string{item.Icon, item.Text} {
					if got := strings.TrimSpace(rowText(buf, size.H-2+y)[x : x+r.W]); got != want {
						t.Fatalf("row %d: %q, want %q", y, got, want)
					}
				}
			}
			for y := range r.H {
				for _, at := range []int{x, x + r.W - 1} {
					res := host.Handle(tea.MouseClickMsg{X: at, Y: y, Button: tea.MouseLeft})
					if res.Cmd == nil || res.Cmd().(ActionMsg).Action != item.Action {
						t.Fatalf("%d,%d missed %s", at, y, item.Text)
					}
				}
			}
			x += r.W
		}
		if x != size.W {
			t.Fatalf("dock stops at %d/%d", x, size.W)
		}
		screen.SetProjection(Projection{Dock: dock, Phone: true, Left: []Segment{{Text: "Copied", Role: ui.ColorMuted}}})
		host.MarkLayout()
		host.Paint(buf)
		if !strings.Contains(rowText(buf, 0), "Copied") {
			t.Fatalf("missing notice: %q", rowText(buf, 0))
		}
		for _, item := range dock {
			if r, ok := screen.SegmentBounds(item.Action); !ok || r.Y != min(1, size.H-1) || r.Y+r.H != size.H {
				t.Fatalf("notice lost %s: %+v", item.Text, r)
			}
		}
	}
}

func TestPhoneWorkspaceCountsStayWholeBesideEditorActions(t *testing.T) {
	dock := []Segment{
		{Text: "Files", Icon: "F", Action: "phone.files"},
		{Text: "Agents", Icon: "A", Action: "phone.agents"},
		{Text: "More", Icon: "M", Action: "footer-more"},
		{Text: "Notices 231", Icon: "N", Indicator: "231", Action: "workspace.notices"},
		{Text: "Jobs 1234", Icon: "J", Indicator: "1234", Action: "workspace.jobs"},
		{Text: "MCP servers 12", Icon: "@", Indicator: "12", Compact: "@12", Action: "workspace.tools"},
		{Text: "Edit", Icon: "E", Action: "phone.edit"},
		{Text: "Save", Icon: "S", Action: "phone.save"},
	}
	screen, host, buf := paintFooterBuffer(theme.DefaultDark(), Projection{Dock: dock, Phone: true}, 32)
	for action, want := range map[string]string{"workspace.notices": "231", "workspace.jobs": "1234", "workspace.tools": "12"} {
		r, ok := screen.SegmentBounds(action)
		if !ok || !strings.Contains(string([]rune(rowText(buf, 1))[r.X:r.X+r.W]), want) {
			t.Fatalf("%s count clipped: %s / %s", action, rowText(buf, 0), rowText(buf, 1))
		}
		if action == "workspace.tools" && !strings.Contains(string([]rune(rowText(buf, 0))[r.X:r.X+r.W]), "@") {
			t.Fatal("MCP count lost its marker")
		}
		res := host.Handle(tea.MouseClickMsg{X: r.X + 1, Y: r.Y, Button: tea.MouseLeft})
		if res.Cmd == nil || res.Cmd().(ActionMsg).Action != action {
			t.Fatal("wrong indicator action")
		}
	}
}
