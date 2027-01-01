package chatprojection

import (
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/statuscenter"
)

func stripCells(line ActivityLine, width int, tokens *ui.TokenSet) (string, []cell.Color) {
	buf := surface.NewCellBuffer(width, 1)
	line.Paint(buf, 0, 0, width, tokens, nil, cell.NoColor)
	var text strings.Builder
	ink := make([]cell.Color, width)
	for x := range width {
		c := buf.Get(x, 0)
		if ink[x] = c.FG; c.Char == 0 {
			text.WriteByte(' ')
		} else {
			text.WriteRune(c.Char)
		}
	}
	return strings.TrimRight(text.String(), " "), ink
}

// The action that ended stays, quiet, behind the one that runs. The tide is the
// same as in the full view and goes over the running action only.
func TestCompactStripKeepsTheLastAction(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	tokens := ui.NewTokenSet(th)
	const width = 80
	var strip ActivityStrip
	view := statuscenter.AgentActivityView{Active: true, Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentTool}}
	show := func(step LiveStep, width, frame int) (string, []cell.Color) {
		strip.SetStep(step, true)
		strip.Update(view, width, th, tokens)
		return stripCells(strip.Line(frame), width, tokens)
	}
	search := LiveStep{Action: "Searching for", Operand: "retry"}
	read := LiveStep{Action: "Reading", Operand: "server.go", Last: lastStep{Text: "Searched for retry"}}
	if got, _ := show(search, width, 10000); got != "● Searching for retry" {
		t.Fatalf("first action %q", got)
	}
	const both = "● Reading server.go   * Searched for retry"
	last := strings.Index(both, "Searched") - 2 // ● has three bytes
	var motion ui.TextTideMotion
	motion.Advance(10000, len("* Searching for retry"), false)
	for frame := 10100; frame < 15000; frame += 100 {
		got, ink := show(read, width, frame)
		if got != both {
			t.Fatalf("frame %d: %q", frame, got)
		}
		center := motion.Advance(frame, len("* Reading server.go"), false)
		want, _ := ui.TextTide(tokens.Color(ui.ColorActivityText), 0, tokens, center, 12)
		if ink[12] != want {
			t.Fatalf("frame %d: the tide differs from the shared one", frame)
		}
		if ink[last] != tokens.Color(ui.ColorMuted).Blend(tokens.Color(ui.ColorBg), .3) {
			t.Fatalf("frame %d: the action that ended is not quiet", frame)
		}
	}

	// A narrow row keeps what runs and drops what ended.
	if got, _ := show(read, 24, 90000); got != "● Reading server.go" {
		t.Fatalf("narrow %q", got)
	}

	// Nothing moves when the turn is over.
	view.Active, view.Status.Phase, view.Status.Detail = false, statuscenter.AgentCompleted, "Completed"
	strip.Update(view, width, th, tokens)
	if line := strip.Line(91000); line.TextTide || line.PlainText() != "Completed" {
		t.Fatalf("after the turn: %+v", line)
	}
}

func TestLiveStepNamesTheCallThatEndedLast(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetSize(100, 30)
	r.SetBrief(true)
	r.SyncMessages([]conversation.ChatMessage{
		{InternalID: "u", Role: conversation.RoleUser, Content: "go"},
		{InternalID: "a", Role: conversation.RoleTool, ToolName: "read_file", ToolStatus: conversation.ToolStatusSuccess, ToolArgs: `{"path":"old.go"}`},
		{InternalID: "b", Role: conversation.RoleTool, ToolName: "read_file", ToolStatus: conversation.ToolStatusSuccess, ToolArgs: `{"path":"main.go"}`},
		{InternalID: "c", Role: conversation.RoleTool, ToolName: "execute_command", ToolStatus: conversation.ToolStatusCalling, ToolPreviewPhase: conversation.ToolPreviewPreparing, ToolArgs: `{"command":"go test"}`},
	}, 1, 0)
	step := r.LiveStep()
	if step.Action != "Running" || step.Operand != "go test" || !strings.Contains(step.Last.Text, "main.go") || !strings.HasPrefix(step.Last.Text, "Read") || step.Last.Failed {
		t.Fatalf("step %+v", step)
	}
}
