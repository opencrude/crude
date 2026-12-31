package chatprojection

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/workspace/subpane"
)

// steppingClock advances by step at every reading, so a materialization
// budget runs out after the same number of items on every platform timer.
func steppingClock(step time.Duration) func() time.Time {
	now := time.Unix(0, 0)
	return func() time.Time {
		now = now.Add(step)
		return now
	}
}

func TestMessageRowsSnapshotGenerationAndStableHeightDelta(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetChatAreaBounds(0, 10)
	r.SetSize(60, 20)
	messages := []conversation.ChatMessage{{InternalID: "a", Role: conversation.RoleAssistant, Content: "first", Time: time.Now()}, {InternalID: "b", Role: conversation.RoleAssistant, Content: "second", Time: time.Now()}}
	r.SyncMessages(messages, 1, 0)
	first := r.ExportMessageRowsSnapshot(56)
	same := r.ExportMessageRowsSnapshot(56)
	if first.Generation == 0 || same.Generation != first.Generation {
		t.Fatalf("stable generations %d %d", first.Generation, same.Generation)
	}
	r.InvalidateItem("b")
	changed := r.ExportMessageRowsSnapshot(56)
	if changed.Generation == first.Generation || changed.StructureChanged || len(changed.ChangedIndices) != 1 || changed.ChangedIndices[0] != 1 {
		t.Fatalf("row delta=%+v", changed)
	}
	r.SetSize(50, 20)
	resized := r.ExportMessageRowsSnapshot(46)
	if !resized.StructureChanged || resized.Generation == changed.Generation {
		t.Fatalf("resize snapshot=%+v", resized)
	}
}

func TestWidthOnlyReflowLazilyUpdatesRowsAsTheyEnterViewport(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetChatAreaBounds(0, 4)
	r.SetSize(80, 20)
	messages := make([]conversation.ChatMessage, 20)
	for i := range messages {
		messages[i] = conversation.ChatMessage{InternalID: fmt.Sprintf("m-%d", i), Role: conversation.RoleAssistant, Content: strings.Repeat("wide content ", 8), Time: time.Now()}
	}
	r.SyncMessages(messages, 1, 0)
	scroll := ui.NewScrollModel()
	r.BindScroll(scroll)
	initial := r.ExportMessageRowsSnapshot(76)
	scroll.SetContent(initial.ContentHeight)
	scroll.SetViewport(4)
	scroll.SetAutoScroll(false)
	scroll.ScrollTo(0)
	oldTailHeight := len(initial.Rows[len(initial.Rows)-1].Lines)
	r.SetSize(32, 20)
	top := r.ExportMessageRowsSnapshot(28)
	scroll.SetContent(top.ContentHeight)
	scroll.ScrollTo(scroll.MaxOffset())
	bottom := r.ExportMessageRowsSnapshot(28)
	if got := len(bottom.Rows[len(bottom.Rows)-1].Lines); got <= oldTailHeight {
		t.Fatalf("tail row remained at stale width: old=%d new=%d", oldTailHeight, got)
	}
}

func TestRenderDeclaredFrameDependenciesAnimateWithoutStaticInvalidation(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetChatAreaBounds(0, 30)
	r.SetSize(80, 30)
	messages := []conversation.ChatMessage{{InternalID: "static", Role: conversation.RoleAssistant, Content: "static"}, {InternalID: "status", Role: conversation.RoleStatus, LifecyclePhase: "preparing"}, {InternalID: "thinking", Role: conversation.RoleThinking, Content: "thinking", ThinkingActive: true}, {InternalID: "tool", Role: conversation.RoleTool, ToolName: "read_file", ToolStatus: "streaming", ToolPreviewPhase: conversation.ToolPreviewStreaming}, {InternalID: "btw", Role: conversation.RoleUser, Content: "later", PendingSteering: true}}
	r.SetSpinFrame(0)
	r.SyncMessages(messages, 1, 0)
	r.SetSubPaneContentFn(func(_ string, width, _ int, frame int, _ bool) []SubPaneLine {
		return []SubPaneLine{BuildSubPaneHeaderLine(r.Tokens(), subpane.HeaderView{Type: subpane.PaneThinking, Title: "Thinking"}, width, frame)}
	})
	r.PresentThinkingPane("thinking", "live-thought")
	first := r.ExportMessageRowsSnapshot(76)
	r.SetSpinFrame(ui.ActivityBlinkPhaseMillis)
	second := r.ExportMessageRowsSnapshot(76)
	if second.Generation == first.Generation || second.StructureChanged {
		t.Fatalf("animation snapshot=%+v", second)
	}
	changed := map[int]bool{}
	for _, index := range second.ChangedIndices {
		changed[index] = true
	}
	if changed[0] || !changed[1] || !changed[2] || !changed[3] || len(second.Rows) != 4 {
		t.Fatalf("animated indices=%v", second.ChangedIndices)
	}
	for _, index := range []int{1, 2, 3} {
		if !strings.Contains(strings.Join(second.Rows[index].Lines, "\n"), "○") {
			t.Fatalf("row %d did not advance hollow phase: %v", index, second.Rows[index].Lines)
		}
	}
}

func TestTransientLifecycleMetricsDoNotInvalidateTranscript(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetChatAreaBounds(0, 10)
	r.SetSize(80, 20)
	base := conversation.ChatMessage{InternalID: "status", Role: conversation.RoleStatus, LifecyclePhase: "preparing", LifecycleProgress: 10, LifecycleUploadedBytes: 10, LifecycleTotalBytes: 100}
	r.SyncMessages([]conversation.ChatMessage{base}, 1, 0)
	first := r.ExportMessageRowsSnapshot(76)
	base.LifecycleProgress = 75
	base.LifecycleUploadedBytes = 75
	r.SyncMessages([]conversation.ChatMessage{base}, 2, 0)
	second := r.ExportMessageRowsSnapshot(76)
	if second.Generation != first.Generation || len(second.Rows) != 0 {
		t.Fatalf("metric delta=%+v", second)
	}
}

func TestStreamingCursorDependencyChangesWithTypingState(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetChatAreaBounds(0, 8)
	r.SetSize(60, 20)
	r.SetStreaming(true)
	r.SetActiveTyping(true)
	r.SyncMessages([]conversation.ChatMessage{{InternalID: "assistant", Role: conversation.RoleAssistant, Content: "working"}}, 1, 0)
	r.SetSpinFrame(ui.ActivityBlinkPhaseMillis)
	solid := r.ExportMessageRowsSnapshot(56)
	if !strings.Contains(strings.Join(solid.Rows[0].Lines, ""), "█") {
		t.Fatal("active typing cursor is not solid")
	}
	r.SetActiveTyping(false)
	hollow := r.ExportMessageRowsSnapshot(56)
	if strings.Contains(strings.Join(hollow.Rows[0].Lines, ""), "█") {
		t.Fatal("idle cursor ignored hollow frame")
	}
	r.SetSpinFrame(0)
	filled := r.ExportMessageRowsSnapshot(56)
	if !strings.Contains(strings.Join(filled.Rows[0].Lines, ""), "█") || filled.Generation == hollow.Generation {
		t.Fatal("frame dependency did not restore filled cursor")
	}
}

func tallHistoryPage(t testing.TB, follow bool) *Renderer {
	t.Helper()
	r := NewRenderer(theme.DefaultDark())
	r.SetChatAreaBounds(0, 40)
	r.SetSize(100, 40)
	r.MaterializeBudget = time.Millisecond
	r.MaterializeClock = steppingClock(2 * time.Millisecond)
	messages := make([]conversation.ChatMessage, 128)
	for i := range messages {
		id := fmt.Sprintf("entry-%03d", i)
		messages[i] = conversation.ChatMessage{InternalID: id, Role: conversation.RoleAssistant,
			Content: "```text\n" + strings.Repeat(id+"\n", 50) + "```"}
	}
	r.SyncMessages(messages, 1, 0)
	scroll := ui.NewScrollModel()
	scroll.SetAutoScroll(follow)
	r.BindScroll(scroll)
	return r
}

func TestHistoryFirstFrameStopsAtMeasuredViewport(t *testing.T) {
	for _, follow := range []bool{false, true} {
		r := tallHistoryPage(t, follow)
		frame := r.ExportMessageRowsSnapshot(96)
		first, last := 0, len(frame.Rows)-1
		if follow {
			first, last = last, first
		}
		visible := frame.Rows[first]
		if len(visible.Lines) < 40 || !strings.Contains(strings.Join(visible.Lines, "\n"), visible.ID) {
			t.Fatalf("follow=%v: first frame missing visible content for %s", follow, visible.ID)
		}
		rendered := 0
		for _, row := range frame.Rows {
			if row.Version != 0 {
				rendered++
			}
		}
		if rendered != 1+r.vl.overscan || frame.Rows[last].Version != 0 {
			t.Errorf("follow=%v: rendered %d messages when one fills the viewport plus %d overscan items", follow, rendered, r.vl.overscan)
		}
	}
}

func BenchmarkHistoryPageFirstFrame(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		r := tallHistoryPage(b, false)
		b.StartTimer()
		r.ExportMessageRowsSnapshot(96)
	}
}

func TestRenderVisibleIndexesRowsExposedByHeightCorrection(t *testing.T) {
	list := newItemList()
	list.SetViewport(4)
	items := make([]renderItem, 12)
	for index := range items {
		items[index] = renderItem{Height: 20, Dirty: true}
	}
	list.SetItems(items)
	rendered := 0
	list.RenderVisible(func(_ int, _ *renderItem, _ int) []string {
		rendered++
		return []string{"row"}
	}, 80, false)
	if rendered <= 5 || rendered >= len(items) {
		t.Fatalf("expected newly exposed rows but not a whole-list reflow; rendered %d", rendered)
	}
	height := 0
	for _, item := range list.Items() {
		height += item.Height
	}
	if indexed := list.TotalHeight(); indexed != height {
		t.Fatalf("second-pass heights were not indexed: total=%d actual=%d", indexed, height)
	}
}

// Measuring previously unseen messages above the viewport must not move
// the reader on the frame after a scroll jump.
func TestHistoryJumpKeepsTheFirstPaintedLine(t *testing.T) {
	const width, height = 68, 13
	r := NewRenderer(theme.DefaultDark())
	r.SetChatAreaBounds(0, height)
	r.SetSize(width+4, height)
	r.MaterializeClock = steppingClock(time.Second)
	scroll := ui.NewScrollModel()
	scroll.SetViewport(height)
	scroll.SetAutoScroll(true)
	r.BindScroll(scroll)
	messages := make([]conversation.ChatMessage, 90)
	for i := range messages {
		messages[i] = conversation.ChatMessage{InternalID: fmt.Sprint(i), Role: conversation.RoleAssistant,
			Content: strings.Repeat(fmt.Sprintf("Answer %d. ", i), 18+i%16), Time: time.Unix(1000, 0)}
	}
	r.SyncMessages(messages, 1, 0)
	frame := func() string {
		export := r.ExportMessageRowsSnapshot(width)
		scroll.SetContent(export.ContentHeight)
		scroll.ApplyAutoScroll()
		index, line := r.vl.ItemAtLine(scroll.Offset())
		row := export.Rows[index]
		if row.Version == 0 || line >= len(row.Lines) {
			t.Fatalf("no visible answer at %d:%d", index, line)
		}
		return fmt.Sprintf("%s:%d %s", row.ID, line, row.Lines[line])
	}
	frame()
	scroll.SetAutoScroll(false)
	scroll.ScrollTo(scroll.MaxOffset() / 2)
	first := frame()
	if next := frame(); next != first {
		t.Fatalf("the chat moved without input: %q -> %q", first, next)
	}
}

// A long transcript must not render all of its history in one export: the
// visible rows render first and the rest settle within a per-export budget
// across later frames, with rows always matching the height index.
func TestLargeTranscriptMaterializesProgressivelyWithinBudget(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetChatAreaBounds(0, 20)
	r.SetSize(100, 20)
	r.MaterializeBudget = time.Millisecond
	r.MaterializeClock = steppingClock(100 * time.Microsecond)
	messages := make([]conversation.ChatMessage, 400)
	for i := range messages {
		messages[i] = conversation.ChatMessage{InternalID: fmt.Sprintf("m-%d", i), Role: conversation.RoleAssistant,
			Content: fmt.Sprintf("## Heading %d\n\n%s\n\n- item\n- item", i, strings.Repeat("markdown *body* text ", 30)), Time: time.Now()}
	}
	r.SyncMessages(messages, 1, 0)
	scroll := ui.NewScrollModel()
	scroll.SetAutoScroll(true)
	r.BindScroll(scroll)
	first := r.ExportMessageRowsSnapshot(96)
	rendered := 0
	for i := 0; i < r.vl.ItemCount(); i++ {
		if item := r.vl.Item(i); item != nil && !item.Dirty {
			rendered++
		}
	}
	if rendered > 60 {
		t.Fatalf("first export rendered %d items; history must not render synchronously", rendered)
	}
	if !r.Materializing() {
		t.Fatal("400 markdown messages cannot all render within a 1ms budget")
	}
	tail := first.Rows[len(first.Rows)-1]
	if strings.TrimSpace(strings.Join(tail.Lines, "")) == "" {
		t.Fatal("the visible tail must be rendered in the first export")
	}
	checkRows := func(s MessageRowsSnapshot) {
		total := 0
		for _, row := range s.Rows {
			total += len(row.Lines)
		}
		if total != s.ContentHeight {
			t.Fatalf("rows=%d lines, index=%d", total, s.ContentHeight)
		}
	}
	checkRows(first)
	for i := 0; r.Materializing(); i++ {
		if i > 100000 {
			t.Fatal("materialization never completed")
		}
		checkRows(r.ExportMessageRowsSnapshot(96))
	}
	settled := r.ExportMessageRowsSnapshot(96)
	if settled.ContentHeight <= first.ContentHeight {
		t.Fatalf("settled height %d should exceed estimated %d", settled.ContentHeight, first.ContentHeight)
	}
}

func TestMessageRowVersionNamesTheRenderThatProducedTheLines(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetChatAreaBounds(0, 10)
	r.SetSize(60, 20)
	messages := []conversation.ChatMessage{{InternalID: "a", Role: conversation.RoleAssistant, Content: "first", Time: time.Now()}, {InternalID: "b", Role: conversation.RoleAssistant, Content: "second", Time: time.Now()}}
	r.SyncMessages(messages, 1, 0)
	// Exported rows are borrowed and updated in place, so read versions now.
	versions := func() (uint64, uint64) {
		rows := r.ExportMessageRowsSnapshot(56).Rows
		return rows[0].Version, rows[1].Version
	}
	a1, b1 := versions()
	if a1 == 0 || b1 == 0 || a1 == b1 {
		t.Fatalf("rendered rows need distinct nonzero versions: %d %d", a1, b1)
	}
	if a, b := versions(); a != a1 || b != b1 {
		t.Fatal("an unchanged transcript changed row versions")
	}
	r.InvalidateItem("b")
	a2, b2 := versions()
	if a2 != a1 {
		t.Fatal("invalidating one message changed another row's version")
	}
	if b2 == b1 {
		t.Fatal("a re-rendered row kept its old version")
	}
	messages[1].Content = "second, edited"
	r.SyncMessages(messages, 2, 0)
	if a3, b3 := versions(); a3 != a1 || b3 == b2 {
		t.Fatalf("an edit must renew only the edited row: %d %d", a3, b3)
	}
}

func TestSettleHistoryDrawsRowsThatAWidthReflowLeftBlank(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetChatAreaBounds(0, 6)
	r.SetSize(80, 20)
	r.MaterializeBudget = time.Nanosecond // history draws slower than the first frames
	r.MaterializeClock = steppingClock(time.Millisecond)
	messages := make([]conversation.ChatMessage, 40)
	for i := range messages {
		messages[i] = conversation.ChatMessage{InternalID: fmt.Sprintf("m-%d", i), Role: conversation.RoleAssistant, Content: fmt.Sprintf("message %d with a needle", i), Time: time.Now()}
	}
	r.SyncMessages(messages, 1, 0)
	scroll := ui.NewScrollModel()
	r.BindScroll(scroll)
	first := r.ExportMessageRowsSnapshot(76)
	scroll.SetContent(first.ContentHeight)
	scroll.SetViewport(6)
	scroll.SetAutoScroll(false)
	scroll.ScrollTo(0)
	blank := func() int {
		n := 0
		for _, row := range r.ExportMessageRowsSnapshot(r.width - 4).Rows {
			if row.Version == 0 {
				n++
			}
		}
		return n
	}
	r.SetSize(60, 20) // width-only reflow: offscreen rows stay undrawn until exposed
	if before := blank(); before == 0 {
		t.Fatal("setup: every row was drawn, nothing left for find to wait for")
	}
	for range 10 {
		if blank() == 0 {
			t.Fatal("a width reflow alone must not draw history; the test would prove nothing")
		}
	}
	r.MaterializeBudget = 0 // the default budget
	r.SettleHistory()
	if !r.Materializing() {
		t.Fatal("settling history must keep frames coming")
	}
	for i := 0; i < 400 && blank() > 0; i++ {
	}
	if n := blank(); n != 0 {
		t.Fatalf("%d rows are still blank after history settled", n)
	}
	if r.Materializing() {
		t.Fatal("the renderer still asks for frames after history settled")
	}
	r.SettleHistory() // nothing pending: must be a no-op
	if r.Materializing() {
		t.Fatal("settling twice woke the renderer")
	}
}
