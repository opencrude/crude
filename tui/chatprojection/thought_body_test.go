package chatprojection

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/reasoning"
)

func activeProvisionalThought(id, content string) []conversation.ChatMessage {
	return []conversation.ChatMessage{{InternalID: id, Role: conversation.RoleThinking, Content: content,
		ThinkingActive: true, ThinkingDisplay: reasoning.Display{Kind: reasoning.Provisional}, Time: time.Now()}}
}

// thoughtCorpus mixes every block a model writes in its thinking, including
// the constructs whose meaning the next text can still change: a lone "2"
// that becomes a list item, a setext underline, a table delimiter row, a
// fence that stays open across blank lines, a loose list and a lazy quote.
const thoughtCorpus = "**Considering the pane**\n\nThe user wants `ScrollModel` to *own* the offset.\n" +
	"A second line of the same paragraph.\n\n" +
	"1. first step\n\n2. second step\n\n3. third\n\n" +
	"Heading two\n-----------\n\n" +
	"- one\n- two\n  - nested `code`\n- [x] done\n\n" +
	"> quoted\nlazy continuation\n\n" +
	"```go\nfunc main() {\n\n\treturn\n}\n```\n\n" +
	"    indented code\n\n" +
	"| Name | Value |\n|:-----|------:|\n| a | 1 |\n| b | 2 |\n\n" +
	"---\n\n" +
	"Term\n: Definition\n\n" +
	"Final paragraph with a [link](https://example.com/) and ~~gone~~ text.\n"

// heavyThought returns n bytes of Markdown-heavy reasoning, as open models
// stream it.
func heavyThought(n int) string {
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		switch i % 6 {
		case 0:
			fmt.Fprintf(&b, "**Considering step %d**\n\nI need to check `ScrollModel.MaxOffset` and the *pane* rows before %d.\n\n", i, i)
		case 1:
			fmt.Fprintf(&b, "- first item %d with `code`\n- second item with **bold** text\n  - nested item\n\n", i)
		case 2:
			fmt.Fprintf(&b, "```go\nfunc step%d() int {\n\treturn %d\n}\n```\n\n", i, i)
		case 3:
			fmt.Fprintf(&b, "| Name | Value |\n|---|---|\n| a%d | 1 |\n\n", i)
		case 4:
			fmt.Fprintf(&b, "### Heading %d\n\n> quoted text that wraps across the pane width in a narrow terminal\n\n", i)
		default:
			fmt.Fprintf(&b, "1. one\n2. two %d\n\nA plain paragraph that wraps a couple of times in a narrow pane.\n\n", i)
		}
	}
	return b.String()
}

func thoughtSignature(ml messageLines) string {
	var b strings.Builder
	for i, row := range ml.native {
		for _, span := range row.Spans {
			fmt.Fprintf(&b, "%s\x01%d%d%v%v%v%v|", span.Text, span.Role, span.Attr, span.FGSet, span.FGColor, span.BGSet, span.BGColor)
		}
		b.WriteString("\x02")
		b.WriteString(ml.lines[i])
		b.WriteString("\n")
	}
	return b.String()
}

func oneShotThought(source string, md *rendering.MarkdownRenderer, tokens *ui.TokenSet, width int) messageLines {
	var body thoughtBody
	return body.markdownBody("thought", source, md, tokens, width, -1, time.Now, thoughtView{})
}

func BenchmarkOpenCompletedThought(b *testing.B) {
	const width = 124
	th := theme.DefaultDark()
	md := rendering.MakeMdRenderer(width, th)
	tokens := ui.NewTokenSet(th)
	source := heavyThought(300_000)
	b.ReportAllocs()
	for b.Loop() {
		var body thoughtBody
		rows := body.markdownBody("thought", source, md, tokens, width, DefaultMaterializeBudget, time.Now, thoughtView{fromRow: true})
		if len(rows.native) == 0 || !body.pending() {
			b.Fatal("the first frame must show rows and leave offscreen work pending")
		}
	}
}

// Streaming a thought chunk by chunk, with any chunking, paints exactly what
// one rendering of the same text paints: a final block's meaning never changes
// after it is final.
func TestThoughtStreamPaintsAsOneRendering(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	for _, width := range []int{36, 90} {
		md := rendering.MakeMdRenderer(width, th)
		for name, chunks := range map[string]func(string) []string{
			"bytes": func(s string) []string { return strings.Split(s, "") },
			"random": func(s string) []string {
				rng := rand.New(rand.NewPCG(uint64(width), 7))
				var out []string
				for len(s) > 0 {
					n := min(len(s), 1+rng.IntN(120))
					out, s = append(out, s[:n]), s[n:]
				}
				return out
			},
		} {
			for doc, source := range map[string]string{"corpus": thoughtCorpus, "heavy": heavyThought(12_000)} {
				if name == "bytes" && doc == "heavy" {
					continue
				}
				t.Run(fmt.Sprintf("%d/%s/%s", width, name, doc), func(t *testing.T) {
					var body thoughtBody
					streamed := ""
					parts := chunks(source)
					for i, part := range parts {
						streamed += part
						got := body.markdownBody("thought", streamed, md, tokens, width, -1, time.Now, thoughtView{})
						if i%37 != 0 && i != len(parts)-1 {
							continue
						}
						if want := oneShotThought(streamed, md, tokens, width); thoughtSignature(got) != thoughtSignature(want) {
							t.Fatalf("after %d bytes the stream paints differently:\n%s\nwant:\n%s", len(streamed), strings.Join(got.lines, "\n"), strings.Join(want.lines, "\n"))
						}
					}
				})
			}
		}
	}
}

// Each change parses only the open blocks: the cost of a delta never grows
// with the length of the thought.
func TestThoughtStreamParsesOnlyItsOpenBlocks(t *testing.T) {
	th := theme.DefaultDark()
	md := rendering.MakeMdRenderer(80, th)
	tokens := ui.NewTokenSet(th)
	source := heavyThought(200_000)
	var body thoughtBody
	widest := 0
	for end := 0; end < len(source); {
		end = min(len(source), end+97)
		body.markdownBody("thought", source[:end], md, tokens, 80, -1, time.Now, thoughtView{})
		widest = max(widest, end-body.finalEnd)
	}
	if widest > 1024 {
		t.Fatalf("a delta parsed %d bytes; only the open blocks should parse again", widest)
	}
	if body.final < 1000 {
		t.Fatalf("only %d blocks became final", body.final)
	}
}

// A long thought that arrives at once (a pane that opens on it, a shell that
// returns to it) never renders whole in one frame. The newest blocks render
// first, older ones show their text plainly for a few frames, and the result
// equals one rendering.
func TestThoughtBacklogRendersNewestFirstWithinTheBudget(t *testing.T) {
	th := theme.DefaultDark()
	md := rendering.MakeMdRenderer(80, th)
	tokens := ui.NewTokenSet(th)
	source := heavyThought(40_000)
	clock := time.Unix(0, 0)
	now := func() time.Time { clock = clock.Add(time.Millisecond); return clock }
	var body thoughtBody
	first := body.markdownBody("thought", source, md, tokens, 80, 4*time.Millisecond, now, thoughtView{})
	if !body.pending() {
		t.Fatal("a 40 KB thought rendered whole in one frame")
	}
	if !strings.Contains(strings.Join(first.lines[:20], "\n"), "**Considering step 0**") {
		t.Fatal("the oldest block does not wait as plain text")
	}
	last := body.blocks[body.final-1]
	if !last.done {
		t.Fatal("the newest final block did not render first")
	}
	frames := 1
	for body.pending() {
		body.markdownBody("thought", source, md, tokens, 80, 4*time.Millisecond, now, thoughtView{})
		if frames++; frames > 1000 {
			t.Fatal("the backlog never finished")
		}
	}
	if got, want := thoughtSignature(body.body), thoughtSignature(oneShotThought(source, md, tokens, 80)); got != want {
		t.Fatal("the budgeted rendering differs from one rendering")
	}
}

// A finished thought opened in a pane is read from its top. The blocks the
// reader sees render first: the pane never shows its own source as plain
// Markdown while blocks far below render, and the result still equals one
// rendering.
func TestThoughtBacklogRendersTheVisibleRowsFirst(t *testing.T) {
	th := theme.DefaultDark()
	md := rendering.MakeMdRenderer(80, th)
	tokens := ui.NewTokenSet(th)
	source := heavyThought(40_000)
	clock := time.Unix(0, 0)
	now := func() time.Time { clock = clock.Add(time.Millisecond); return clock }
	top := thoughtView{fromRow: true}
	var body thoughtBody
	var rows messageLines
	for frame := 0; body.parsedEnd < len(source) || frame == 0; frame++ {
		rows = body.markdownBody("thought", source, md, tokens, 80, 4*time.Millisecond, now, top)
	}
	if !body.pending() {
		t.Fatal("the fixture rendered the whole thought in its parse frames")
	}
	if visible := strings.Join(rows.lines[:20], "\n"); strings.Contains(visible, "**Considering") || strings.Contains(visible, "```") {
		t.Fatalf("the top of the pane shows plain Markdown while later blocks render:\n%s", visible)
	}
	if body.blocks[body.final-1].done {
		t.Fatal("the newest block rendered before the visible ones")
	}
	for frames := 0; body.pending(); frames++ {
		body.markdownBody("thought", source, md, tokens, 80, 4*time.Millisecond, now, top)
		if frames > 1000 {
			t.Fatal("the backlog never finished")
		}
	}
	if got, want := thoughtSignature(body.body), thoughtSignature(oneShotThought(source, md, tokens, 80)); got != want {
		t.Fatal("the budgeted rendering differs from one rendering")
	}
}

// A width change keeps every block's bounds: no part of the thought parses
// again, and each block shows its previous rows until it renders at the new
// width.
func TestThoughtWidthChangeKeepsBlockBounds(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	source := heavyThought(20_000)
	var body thoughtBody
	body.markdownBody("thought", source, rendering.MakeMdRenderer(80, th), tokens, 80, -1, time.Now, thoughtView{})
	finalEnd, final := body.finalEnd, body.final
	narrow := rendering.MakeMdRenderer(50, th)
	clock := time.Unix(0, 0)
	now := func() time.Time { clock = clock.Add(time.Millisecond); return clock }
	body.markdownBody("thought", source, narrow, tokens, 50, 2*time.Millisecond, now, thoughtView{})
	if body.finalEnd != finalEnd || body.final != final {
		t.Fatalf("a width change parsed the thought again: final %d->%d end %d->%d", final, body.final, finalEnd, body.finalEnd)
	}
	if !body.pending() {
		t.Fatal("every block rendered again in one frame")
	}
	for body.pending() {
		body.markdownBody("thought", source, narrow, tokens, 50, -1, time.Now, thoughtView{})
	}
	if thoughtSignature(body.body) != thoughtSignature(oneShotThought(source, narrow, tokens, 50)) {
		t.Fatal("the rows at the new width differ from one rendering")
	}
}

// A raw trace keeps the rows of its complete lines and wraps only the line
// that streams; the rows equal one wrapping of the whole trace.
func TestRawThoughtWrapsOnlyTheStreamingLine(t *testing.T) {
	trace := strings.Repeat("the model reasons about the pane width and the scroll offset again ", 30) + "\n\n" +
		strings.Repeat("short line\n", 20) + strings.Repeat("x", 300)
	want := func(text string) string {
		var ml messageLines
		for _, line := range rendering.WrapText(thinkingBody(text), 40) {
			pl := buildThinkingBodyLine(line, false, 0, true, false)
			ml.native = append(ml.native, pl)
			ml.lines = append(ml.lines, pl.PlainText())
		}
		return thoughtSignature(ml)
	}
	var body thoughtBody
	for end := 1; end <= len(trace); end += 7 {
		text := trace[:min(end, len(trace))]
		if got := thoughtSignature(body.rawBody("thought", thinkingBody(text), 40, true, false)); got != want(text) {
			t.Fatalf("after %d bytes the raw rows differ", len(text))
		}
	}
}

// Copy from a raw trace reads the trace: no thinking rail, the blank lines
// between paragraphs, and the spacing that a long line's wrap paints as one
// space. This holds for every streamed prefix, kept rows and the tail alike.
func TestRawThoughtCopyReadsTheTrace(t *testing.T) {
	trace := "First paragraph holds evidence.\n\n" +
		"A long line  with  doubled spacing that wraps across the pane width more than once, " +
		"so its rows map back to the trace.\n   \n\n" +
		"Last paragraph keeps streaming"
	for end := 1; end <= len(trace); end += 5 {
		text := thinkingBody(trace[:min(end, len(trace))])
		var body thoughtBody
		ml := body.rawBody("thought", text, 24, true, false)
		rows := []MessageRow{{ID: "thought", Lines: ml.lines, Native: ml.native}}
		// Trailing blank lines have no text to select, and a wrapped line
		// paints no trailing spaces; everything else is the trace byte for
		// byte.
		lines := strings.Split(text, "\n")
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		if last := len(lines) - 1; last >= 0 && rendering.VisibleWidth(lines[last]) > 24 {
			lines[last] = strings.TrimRight(lines[last], " ")
		}
		want := strings.Join(lines, "\n")
		if got := CopySelection(rows, 0, 0, len(ml.lines)-1, 1<<30); got != want {
			t.Fatalf("copy after %d bytes = %q, want %q", end, got, want)
		}
	}
	var body thoughtBody
	for end := 1; end <= len(trace); end += 7 {
		body.rawBody("thought", thinkingBody(trace[:min(end, len(trace))]), 24, true, false)
	}
	ml := body.rawBody("thought", trace, 24, true, false)
	rows := []MessageRow{{ID: "thought", Lines: ml.lines, Native: ml.native}}
	from, to := -1, -1
	for i, line := range ml.lines {
		if strings.Contains(line, "evidence.") {
			from = i
		}
		if strings.Contains(line, "Last paragraph") {
			to = i
		}
	}
	column := func(line, text string) int { return rendering.VisibleWidth(line[:strings.Index(line, text)]) }
	got := CopySelection(rows, from, column(ml.lines[from], "evidence"), to, column(ml.lines[to], "Last")+len("Last"))
	want := trace[strings.Index(trace, "evidence") : strings.Index(trace, "Last")+len("Last")]
	if got != want {
		t.Fatalf("streamed copy = %q, want %q", got, want)
	}
	if strings.Contains(got, "│") {
		t.Fatal("copy took the thinking rail")
	}
}

// Independently rendered blocks must not reuse the identity of an earlier,
// identical paragraph. Appending to the selected paragraph preserves its
// endpoints; replacing its text does not.
func TestThoughtCopyAnchorsKeepTheirFragmentAcrossReflowAndAppend(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	const paragraph = "Repeated evidence with selectable tokens."
	source := paragraph + "\n\n" + paragraph
	var body thoughtBody
	render := func(text string, width int) []MessageRow {
		ml := body.markdownBody("thought", text, rendering.MakeMdRenderer(width, th), tokens, width, -1, time.Now, thoughtView{})
		return []MessageRow{{ID: "thought", Lines: ml.lines, Native: ml.native}}
	}
	rows := render(source, 80)
	line := -1
	for i, text := range rows[0].Lines {
		if strings.Contains(text, paragraph) {
			line = i // select the second occurrence
		}
	}
	anchor, ok := AnchorAt(rows, line, len("Repeated evidence with "), false)
	if !ok || anchor.Source.Fragment == 0 {
		t.Fatal("second paragraph has no distinct copy identity")
	}
	for _, width := range []int{40, 100} {
		next := render(source+" More evidence.", width)
		_, y, x, state := anchor.Follow(next)
		if state != AnchorFound {
			t.Fatal("append or reflow lost an unchanged selected prefix")
		}
		got, ok := AnchorAt(next, y, x, false)
		if !ok || got.Source.Fragment != anchor.Source.Fragment || got.Offset != anchor.Offset {
			t.Fatalf("anchor moved to another paragraph: %+v", got)
		}
	}
	if _, _, _, state := anchor.Follow(render(paragraph+"\n\nChanged evidence.", 80)); state != AnchorGone {
		t.Fatal("changed source retained the old selection")
	}
}

// A frame that changes no source renders nothing: the active thought's rows
// are the same rows, not a copy rendered again.
func TestActiveThoughtDoesNotRenderAgainOnFrames(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetThinkingBodyOnly(true)
	r.SetSize(90, 20)
	r.SetChatAreaBounds(0, 20)
	thought := activeProvisionalThought("t1", heavyThought(30_000))
	r.SyncMessages(thought, 1, 1)
	r.RenderVisible(90)
	for r.Materializing() {
		r.RenderVisible(90)
	}
	if len(r.thought.body.native) == 0 {
		t.Fatal("the pane did not render its thought")
	}
	first := &r.thought.body.native[0]
	for frame := 1; frame < 40; frame++ {
		r.SetSpinFrame(frame * 7)
		r.RenderVisible(90)
		if &r.thought.body.native[0] != first {
			t.Fatalf("frame %d rendered the unchanged thought again", frame)
		}
	}
}
