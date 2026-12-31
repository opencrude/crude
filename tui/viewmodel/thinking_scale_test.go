package viewmodel

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/chatprojection"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/reasoning"
)

// Open models stream hundreds of thousands of Markdown-heavy thinking tokens
// (the provisional and summary kinds render as Markdown). These tests pin the
// user outcome: no frame renders a whole thought, every thinking pane keeps
// its scrollbar, and expanded or finished thoughts leave no pane behind.

func markdownThinking(n int) string {
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		switch i % 5 {
		case 0:
			fmt.Fprintf(&b, "**Considering step %d**\n\nI check `ScrollModel.MaxOffset` and the *pane* rows before step %d.\n\n", i, i+1)
		case 1:
			fmt.Fprintf(&b, "- item %d with `code`\n- another item with **bold** text\n  - nested\n\n", i)
		case 2:
			fmt.Fprintf(&b, "```go\nfunc step%d() int { return %d }\n```\n\n", i, i)
		case 3:
			fmt.Fprintf(&b, "| Name | Value |\n|---|---|\n| a%d | 1 |\n\n", i)
		default:
			fmt.Fprintf(&b, "1. first\n2. second %d\n\nA paragraph that wraps in a narrow pane and keeps going.\n\n", i)
		}
	}
	return b.String()
}

// paneScrollbarRows counts the pane's body rows that paint a scrollbar cell in
// the right edge of the chat.
func paneScrollbarRows(app *App, paneID string) (rows, painted int) {
	buf := app.mainSurf.Buffer()
	for y, info := range app.chat.screen.ViewportPaneLineMap() {
		if info.PaneID != paneID || info.LineIdx < 0 {
			continue
		}
		rows++
		for x := app.chat.rect.X + app.chat.rect.W - 6; x < app.chat.rect.X+app.chat.rect.W; x++ {
			if ch := buf.Get(x, app.chat.rect.Y+y).Char; ch == '│' || ch == '┃' || ch == '█' {
				painted++
				break
			}
		}
	}
	return rows, painted
}

func percentile(frames []time.Duration, p float64) time.Duration {
	sorted := slices.Clone(frames)
	slices.Sort(sorted)
	return sorted[min(len(sorted)-1, int(float64(len(sorted))*p))]
}

// A 200 KB Markdown thought streams into its pane with every frame bounded by
// the new text, not by the thought's length: before, each frame rendered the
// whole thought through Glamour (66-100 ms at 60 KB, growing without bound).
func TestLongMarkdownThinkingFramesStayBounded(t *testing.T) {
	for _, kind := range []reasoning.Kind{reasoning.Provisional, reasoning.Summary} {
		t.Run(string(kind), func(t *testing.T) {
			app := newFullTestApp(t)
			app.width, app.height = 160, 44
			app.AddOrchestrator("deep")
			agent := app.ws.AgentMgr().Node("deep").State
			text := markdownThinking(200_000)
			var frames []time.Duration
			for start := 0; start < len(text); start += 110 {
				end := min(len(text), start+110)
				app.handleAgentEvent(AgentEventMsg{Type: "thinking", AgentID: "deep", Data: reasoning.Delta{Text: text[start:end], Kind: kind}})
				began := time.Now()
				app.paintShellFrame()
				frames = append(frames, time.Since(began))
			}
			frames = frames[100:]
			p95, worst := percentile(frames, 0.95), percentile(frames, 1)
			t.Logf("%d frames: p50 %v, p95 %v, max %v", len(frames), percentile(frames, 0.5), p95, worst)
			// The normal suite enforces the frame budget; a race build only
			// checks the rows, since its frame times are not the user's.
			if !raceDetector && (p95 > 16*time.Millisecond || worst > 80*time.Millisecond) {
				t.Fatalf("streaming a long thought froze the shell: p95 %v, max %v", p95, worst)
			}
			paneID := app.thinkingPaneID(agent)
			if paneID == "" {
				t.Fatal("the long thought has no pane")
			}
			if rows, painted := paneScrollbarRows(app, paneID); rows == 0 || painted != rows {
				t.Fatalf("the thinking pane lost its scrollbar: %d of %d rows", painted, rows)
			}
		})
	}
}

// Expanding a completed thought of any length opens it as a done pane: a
// bounded, scrollable body that renders within per-frame budgets. Collapsing
// it returns the one-line row. This holds for a reopened session, whose
// thoughts were never live.
func TestExpandedThoughtOpensAsBoundedPane(t *testing.T) {
	app := newFullTestApp(t)
	app.SetProgram(tea.NewProgram(app))
	defer app.SetProgram(nil)
	app.width, app.height = 160, 44
	app.AddOrchestrator("history")
	agent := app.ws.AgentMgr().Node("history").State
	long := markdownThinking(300_000) + "The last sentence of the long thought."
	for i := range 40 {
		content := markdownThinking(2_000)
		if i == 30 {
			content = long
		}
		agent.Messages.AppendMessage(conversation.Message{Role: conversation.RoleThinking, Content: content, Time: time.Now(),
			ThinkingDuration: 151 * time.Second, ThinkingDisplay: reasoning.Display{Kind: reasoning.Summary}})
		agent.Messages.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: fmt.Sprintf("Reply %d", i), Time: time.Now()})
	}
	app.syncAgentMessages("history", false)
	app.paintShellFrame()
	var thoughtID string
	for _, message := range agent.Messages.Messages() {
		if message.Role == conversation.RoleThinking && message.Content == long {
			thoughtID = message.InternalID
		}
	}
	toggle := func() time.Duration {
		began := time.Now()
		app.handleHostAction(&ui.Action{ID: chatprojection.ChatToggleActionID, Payload: chatprojection.ChatTogglePayload{AgentID: "history", MessageID: thoughtID}})
		app.paintShellFrame()
		return time.Since(began)
	}
	// The normal suite enforces frame budgets; a race build checks only the
	// pane, since its frame times are not the user's.
	if took := toggle(); !raceDetector && took > 80*time.Millisecond {
		t.Fatalf("expanding a 300 KB thought took %v in one frame", took)
	}
	var paneID string
	for key, pane := range app.thinking.presentations {
		if key.thought == thoughtID && pane.Done {
			paneID = pane.ID
		}
	}
	if paneID == "" {
		t.Fatal("the expanded thought did not open as a pane")
	}
	app.chat.screen.ScrollModel().SetAutoScroll(false)
	headerVisible := func() bool {
		return slices.ContainsFunc(app.chat.screen.ViewportPaneLineMap(), func(info chatprojection.PaneLineInfo) bool { return info.PaneID == paneID && info.LineIdx < 0 })
	}
	// Scroll the transcript up until the pane's header shows, as a reader does.
	for frame := 0; frame < 2000 && !headerVisible(); frame++ {
		app.chat.screen.ScrollModel().ScrollBy(-1)
		app.paintShellFrame()
	}
	if !headerVisible() {
		t.Fatal("the pane never scrolled into view")
	}
	// Count completed work opportunities, not how often a fast test can poll
	// a busy worker. Measure foreground paint separately from end-to-end
	// completion; neither a slow frame nor a slow worker can pass unnoticed.
	const maxFrames = 2000
	started := time.Now()
	var frames []time.Duration
	for range maxFrames {
		// A worker publishes rows. The next paint adopts them. The cadence
		// hint expires while a slow worker runs, so check it only after that paint.
		asyncIOStateFor(app).detachedCommands.Wait()
		began := time.Now()
		app.paintShellFrame()
		frames = append(frames, time.Since(began))
		if !raceDetector && time.Since(started) > maxFrames*interactiveFrameInterval {
			t.Fatal("the pane did not finish within the interactive frame budget")
		}
		if !app.subPaneProjections.AnyMaterializing() {
			break
		}
	}
	if app.subPaneProjections.AnyMaterializing() {
		t.Fatal("the pane never finished rendering its thought")
	}
	if len(frames) > 0 && !raceDetector {
		if worst := percentile(frames, 1); worst > 80*time.Millisecond {
			t.Fatalf("rendering the open pane froze a frame for %v", worst)
		}
	}
	painted := ansiFreePlain(app)
	if !strings.Contains(painted, "Thought for 2m 31s "+ui.DisclosureGlyph(app.activeMessageList().Tokens(), true)) {
		t.Fatalf("the done pane has no header:\n%s", painted)
	}
	if rows, bars := paneScrollbarRows(app, paneID); rows == 0 || bars != rows {
		t.Fatalf("the done pane has no scrollbar: %d of %d rows", bars, rows)
	}
	// The whole thought is in the pane: scrolled to its end, the pane shows
	// the thought's last sentence.
	pane := app.subPaneProjections.ForOwner("history").Existing(paneID)
	if pane == nil {
		t.Fatal("the transcript does not render the pane")
	}
	if height := pane.renderer.ContentHeight(); height < 3000 {
		t.Fatalf("the pane holds %d rows of a 300 KB thought", height)
	}
	// Scroll the pane to its end; the transcript repaints the row that
	// embeds it, as after a wheel or scrollbar drag (PaintParams.OnPaneScroll).
	pane.scroll.ScrollTo(pane.scroll.MaxOffset())
	app.subPaneProjections.InvalidateSubPane("history", paneID)
	app.paintShellFrame()
	if painted := ansiFreePlain(app); !strings.Contains(painted, "The last sentence of the long thought.") {
		t.Fatalf("the pane does not reach the end of the thought:\n%s", painted)
	}
	toggle()
	for _, pane := range app.thinking.presentations {
		if pane.ID == paneID {
			t.Fatal("collapsing the thought kept its pane")
		}
	}
	if app.subPaneProjections.Has(paneID) {
		t.Fatal("collapsing the thought kept its projection")
	}
}

func ansiFreePlain(app *App) string {
	buf := app.mainSurf.Buffer()
	var b strings.Builder
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			b.WriteRune(buf.Get(x, y).Char)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// Thousands of thoughts across many working sessions, with the user switching
// between them: each live thought has one pane, every finished thought
// returns its pane, and switching never renders a whole thought in a frame.
func TestManyThinkingSessionsSwitchWithoutLeftoverPanes(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 44
	const sessions = 12
	var ids []string
	for i := range sessions {
		id := fmt.Sprintf("session-%02d", i)
		ids = append(ids, id)
		app.AddOrchestrator(id)
	}
	seen := make(map[string]bool)
	var frames []time.Duration
	for turn := range 120 {
		for i, id := range ids {
			app.handleAgentEvent(AgentEventMsg{Type: "turn_started", AgentID: id, Data: conversation.TurnIdentity{Generation: uint64(turn + 1), ModelID: "open-model"}})
			app.handleAgentEvent(AgentEventMsg{Type: "thinking", AgentID: id, Data: reasoning.Delta{Text: markdownThinking(1_500 + 40*i), Kind: reasoning.Provisional}})
			if pane := app.thinkingPaneID(app.ws.AgentMgr().Node(id).State); pane != "" {
				if seen[pane] {
					t.Fatalf("turn %d reused pane %q", turn, pane)
				}
				seen[pane] = true
			}
		}
		switchToAgentTab(app, ids[turn%sessions])
		began := time.Now()
		app.paintShellFrame()
		frames = append(frames, time.Since(began))
		for _, id := range ids {
			app.handleAgentEvent(AgentEventMsg{Type: "done", AgentID: id, Data: map[string]any{"content": "done", "reason": "completed"}})
		}
	}
	if len(app.thinking.presentations) != 0 {
		t.Fatalf("%d thinking panes outlived their thoughts", len(app.thinking.presentations))
	}
	for id := range seen {
		if app.subPaneProjections.Has(id) {
			t.Fatalf("pane %q kept its projection", id)
		}
	}
	if len(seen) < sessions*100 {
		t.Fatalf("only %d of %d thoughts opened panes", len(seen), sessions*120)
	}
	if worst := percentile(frames, 1); !raceDetector && worst > 120*time.Millisecond {
		t.Fatalf("switching between thinking sessions froze a frame for %v", worst)
	}
	t.Logf("%d panes over %d switches: p95 %v, max %v", len(seen), len(frames), percentile(frames, 0.95), percentile(frames, 1))
}

func TestBurstMarkdownThinkingRendersOnTheShellWorkLane(t *testing.T) {
	app := newFullTestApp(t)
	app.SetProgram(tea.NewProgram(app))
	defer app.SetProgram(nil)
	app.width, app.height = 160, 44
	app.AddOrchestrator("burst")
	agent := app.ws.AgentMgr().Node("burst").State
	const final = "Finished rendering the entire burst"
	text := markdownThinking(200_000) + "\n**" + final + "**"
	// Hold the shell lane. Even with the whole burst admitted, painting can
	// proceed, but it cannot parse Markdown or paint a fabricated result.
	blocked := make(chan struct{})
	release := blocked
	if !app.tryRenderThought(func() { <-release }) {
		t.Fatal("could not occupy thought lane")
	}
	defer func() {
		if blocked != nil {
			close(blocked)
		}
	}()
	var frameTimes []time.Duration
	for start := 0; start < len(text); start += 4096 {
		begin := time.Now()
		app.handleAgentEvent(AgentEventMsg{Type: "thinking", AgentID: "burst", Data: reasoning.Delta{Text: text[start:min(len(text), start+4096)], Kind: reasoning.Summary}})
		app.paintShellFrame()
		frameTimes = append(frameTimes, time.Since(begin))
	}
	paneID := app.thinkingPaneID(agent)
	if paneID == "" || !strings.Contains(chatAreaText(app), "Preparing thought") || strings.Contains(chatAreaText(app), final) {
		t.Fatal("pane did not wait for off-thread Markdown work")
	}
	close(blocked)
	blocked = nil
	// Each frame may hand the lane one more piece of the burst. Wait for that
	// work to finish before the next frame, so the loop counts work, not time.
	for range 2000 {
		begin := time.Now()
		app.paintShellFrame()
		frameTimes = append(frameTimes, time.Since(begin))
		if strings.Contains(chatAreaText(app), final) {
			p := app.subPaneProjections.ForOwner("burst").Existing(paneID)
			styled := false
			for _, row := range p.renderer.Rows() {
				for _, line := range row.Native {
					for _, span := range line.Spans {
						styled = styled || strings.Contains(span.Text, final) && span.Attr&cell.AttrBold != 0
					}
				}
			}
			if !styled || p.scroll.MaxOffset() == 0 {
				t.Fatal("burst lost Markdown styling or scrollable history")
			}
			p95, worst := percentile(frameTimes, .95), percentile(frameTimes, 1)
			t.Logf("%d burst frames: p95 %v, max %v", len(frameTimes), p95, worst)
			if !raceDetector && (p95 > 16*time.Millisecond || worst > 80*time.Millisecond) {
				t.Fatal("burst blocked shell frames")
			}
			return
		}
		asyncIOStateFor(app).detachedCommands.Wait()
	}
	t.Fatal("background Markdown worker did not publish the tail")
}
