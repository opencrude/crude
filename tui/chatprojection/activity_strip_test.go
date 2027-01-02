package chatprojection

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/activity"
	"crude/types/reasoning"
	"crude/types/statuscenter"
)

func TestActivityStripPinsUploadWaitAndActionsAheadOfOptionalFacts(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	var strip ActivityStrip
	view := statuscenter.AgentActivityView{Summary: "do not echo my prompt", Active: true, SuccessfulCalls: 25, CallsKnown: true,
		Plan:   &activity.Plan{ID: "plan", Total: 3, Current: []activity.Step{{Number: 1, Text: "implement activity"}}},
		Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentUploading, UploadedBytes: 43008, TotalBytes: 102400, PhaseStartedAt: time.UnixMilli(1000)}}
	for _, phase := range []statuscenter.AgentPhase{statuscenter.AgentPreparing, statuscenter.AgentUploading, statuscenter.AgentWaiting} {
		view.Status.Phase = phase
		if phase == statuscenter.AgentWaiting {
			view.Status.Detail = "Waiting for OpenAI"
			view.Status.UploadedBytes = view.Status.TotalBytes
		}
		strip.Update(view, 90, th, tokens)
		for _, frame := range []int{1000, 3000, 9000, 13000} {
			line := strip.Line(frame)
			text := line.PlainText()
			if !strings.Contains(text, "↑") || !strings.Contains(text, "/ 100 KB") || !strings.Contains(text, "%") || strings.Contains(text, "Plan") || strings.Contains(text, "turn") || strings.Contains(text, "prompt") || !line.TextTide {
				t.Fatalf("phase=%s frame=%d: %+v", phase, frame, line)
			}
			if phase == statuscenter.AgentWaiting && (!strings.Contains(text, "Waiting for OpenAI") || !strings.Contains(text, "100%")) {
				t.Fatalf("lost waiting/upload parity: %s", text)
			}
		}
	}
	view.Status.Phase, view.Status.NeedsAction, view.Status.Detail = statuscenter.AgentApproval, true, "Approval required"
	strip.Update(view, 90, th, tokens)
	for _, frame := range []int{20000, 60000} {
		if got := strip.Line(frame).PlainText(); got != "Approval required" {
			t.Fatalf("action hidden by secondary content: %s", got)
		}
	}
	view.Status.Phase, view.Status.NeedsAction, view.Status.RetryAt = statuscenter.AgentRetrying, false, time.UnixMilli(65000)
	view.RetryAttempt, view.RetryLimit, view.RetryReason = 2, 3, "Connection stalled"
	strip.Update(view, 90, th, tokens)
	if text := strip.Line(61000).PlainText(); !strings.Contains(text, "attempt 2/3") || !strings.Contains(text, "in 4s") || !strings.Contains(text, "Connection stalled") {
		t.Fatalf("retry parity=%s", text)
	}
}

// Both views show the calls of the agent in the chat. The status line says what
// state the agent is in and how far the plan is, and never repeats a call.
func TestActivityStripLeavesTheCallsToTheChat(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	for _, brief := range []bool{false, true} {
		var strip ActivityStrip
		strip.SetBrief(brief)
		view := statuscenter.AgentActivityView{Active: true, Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentTool, Detail: "Running exec_command"}}
		strip.Update(view, 90, th, tokens)
		if got := strip.Line(1000).PlainText(); got != "Working" {
			t.Fatalf("brief=%v: %q", brief, got)
		}
		view.Plan = &activity.Plan{ID: "plan", Revision: 1, Total: 3, Completed: 1, Steps: []activity.Step{{Number: 2, Status: "in_progress"}}}
		strip.Update(view, 90, th, tokens)
		if got := strip.Line(1000).PlainText(); got != "1/3 done · Working on 2" {
			t.Fatalf("brief=%v with a plan: %q", brief, got)
		}
	}
}

func TestActivityStripPacksThenRotatesPlanFactsInOrder(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	var strip ActivityStrip
	view := statuscenter.AgentActivityView{Active: true, Thinking: "**Inspecting the renderer and state ownership**", ThinkingDisplay: reasoning.Display{Kind: reasoning.Summary, BlockID: "one"}, SuccessfulCalls: 8, CallsKnown: true,
		Status: statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{ID: "owner"}, Phase: statuscenter.AgentThinking},
		Plan: &activity.Plan{ID: "plan", Status: "active", Total: 4, Completed: 1, Objective: "Repair activity ownership",
			Current: []activity.Step{{Number: 2, Status: "in_progress", Text: "Implement the projector"}, {Number: 4, Status: "in_progress", Text: "Update the guide"}},
			Next:    &activity.Step{Number: 3, Text: "Run tests"}}}
	strip.Update(view, 48, th, tokens)
	first := strip.Line(1000).PlainText()
	if !strings.Contains(first, "Inspecting the renderer") || strings.HasPrefix(first, "8") {
		t.Fatalf("wrong priority: %s", first)
	}
	if next := strip.Line(7000).PlainText(); next != "1/4 done · Working on 2, 4" {
		t.Fatalf("active step lost: %s", next)
	}
	if next := strip.Line(13000).PlainText(); next != first {
		t.Fatalf("two-page cycle did not wrap: %s", next)
	}
	// Transport deltas must not continually restart rotation and starve plans.
	view.Thinking += "."
	strip.Update(view, 48, th, tokens)
	if line := strip.Line(19000).PlainText(); !strings.Contains(line, "1/4 done · Working on 2, 4") {
		t.Fatalf("token update starved plan: %s", line)
	}
	// New semantic blocks preempt secondary information immediately.
	view.ThinkingDisplay.BlockID = "two"
	strip.Update(view, 48, th, tokens)
	if line := strip.Line(31500); !line.TextTide {
		t.Fatalf("new thought did not regain priority: %+v", line)
	}
	strip.Update(view, 260, th, tokens)
	if len(strip.pages) != 1 {
		t.Fatalf("wide line wasted space on %d pages", len(strip.pages))
	}
	if text := strip.Line(32000).PlainText(); !strings.Contains(text, "1/4 done · Working on 2, 4") || strings.Contains(text, "turns") {
		t.Fatalf("wide packing=%s", text)
	}
	view.Thinking = ""
	strip.Update(view, 11, th, tokens)
	if text := strip.Line(32000).PlainText(); text != "2 underway" {
		t.Fatalf("narrow task = %q", text)
	}
}

func TestActivityStripNeverAppliesSummaryTreatmentToRawOrUnknown(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	tokens := ui.NewTokenSet(th)
	for _, kind := range []reasoning.Kind{reasoning.Raw, reasoning.Unknown, reasoning.Encrypted} {
		var strip ActivityStrip
		view := statuscenter.AgentActivityView{Active: true, Thinking: "must stay in the pane", ThinkingDisplay: reasoning.Display{Kind: kind}, Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentThinking, Detail: "Reasoning"}}
		strip.Update(view, 100, th, tokens)
		line := strip.Line(100)
		if !line.TextTide || strings.Contains(line.PlainText(), "must stay") {
			t.Fatalf("classified %q as summary: %+v", kind, line)
		}
	}
	var strip ActivityStrip
	view := statuscenter.AgentActivityView{Active: true, Thinking: "**Measured summary**", ThinkingDisplay: reasoning.Display{Kind: reasoning.InferredSummary}, Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentThinking}}
	strip.Update(view, 100, th, tokens)
	if line := strip.Line(100); !line.TextTide || !strings.Contains(line.PlainText(), "Measured summary") {
		t.Fatalf("measured summary remained in a pane: %+v", line)
	}
	view.ThinkingDisplay.Kind = reasoning.Provisional
	strip.Update(view, 100, th, tokens)
	if line := strip.Line(200); !line.TextTide || !strings.Contains(line.PlainText(), "Thinking ▸ · Measured summary") {
		t.Fatalf("unclassified first request was not safely previewed: %+v", line)
	}
	view.ThinkingDisplay.Kind = reasoning.InferredSummary
	view.TideForward = true
	strip.Update(view, 100, th, tokens)
	line := strip.Line(300)
	if !line.TextTide || !strings.Contains(line.PlainText(), "Reasoning ▸ · Measured summary") {
		t.Fatalf("settling the same thought did not switch direction: %+v", line)
	}
	for _, span := range line.Spans {
		if span.Text != "" && (span.Role != ui.ColorActivityText || span.FGSet) {
			t.Fatalf("thinking preview used foreground-white Markdown ink: %+v", span)
		}
	}
	view.Thinking = ""
	view.ThinkingDisplay = reasoning.Display{}
	view.Status.Phase, view.Status.Detail = statuscenter.AgentTool, "Running tools"
	strip.Update(view, 100, th, tokens)
	line = strip.Line(400)
	if after := strip.Line(416); !after.TextTide || after.TideCenter <= line.TideCenter {
		t.Fatalf("direction reset before the active turn settled: %+v", after)
	}
}

func TestActivityStripStoppedPlansStayStill(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	for _, width := range []int{40, 120} {
		for _, phase := range []statuscenter.AgentPhase{statuscenter.AgentCancelling, statuscenter.AgentCancelled, statuscenter.AgentIdle, statuscenter.AgentCompleted, statuscenter.AgentFailed, statuscenter.AgentRetrying} {
			t.Run(fmt.Sprintf("%s/%d", phase, width), func(t *testing.T) {
				var strip ActivityStrip
				p := &activity.Plan{ID: "plan", Status: "active", Total: 3, Objective: "Polish the activity presentation",
					Current: []activity.Step{{Number: 1, Status: "in_progress", Text: "Smooth the animation"}},
					Next:    &activity.Step{Number: 2, Text: "Verify the stopped plan and goal strip"}}
				view := statuscenter.AgentActivityView{Active: true, TideForward: true, Plan: p,
					Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentTool, Detail: "Working"}}
				strip.Update(view, width, th, tokens)
				first := strip.Line(0)
				if rotated := strip.Line(6100); !rotated.TextTide || rotated.PlainText() != first.PlainText() {
					t.Fatal("fixture must retain one compact active task")
				}
				view.Active, view.Status.Phase, view.Status.Detail = false, phase, string(phase)
				view.Status.RetryAt = time.UnixMilli(12000)
				strip.Update(view, width, th, tokens)
				paint := func(frame int) []cell.Cell {
					line := strip.Line(frame)
					if line.TextTide {
						t.Fatal("stopped strip still has a light sweep")
					}
					if phase == statuscenter.AgentCancelled && line.PlainText() != "Stopped" {
						t.Fatalf("stopped plan lacks its lifecycle label: %s", line.PlainText())
					}
					buf := surface.NewCellBuffer(width, 1)
					line.Paint(buf, 0, 0, width, tokens, nil, cell.NoColor)
					cells := make([]cell.Cell, width)
					for x := range cells {
						cells[x] = buf.Get(x, 0)
					}
					return cells
				}
				stopped := paint(7000)
				for _, frame := range []int{7016, 13100, 20100, 100000} {
					if !reflect.DeepEqual(stopped, paint(frame)) {
						t.Fatalf("stopped plan changed its painted cells at %d", frame)
					}
				}
				if p.Status != "active" || p.Current[0].Status != "in_progress" {
					t.Fatal("stopping presentation changed the persisted plan lifecycle")
				}
				// The same strip resumes from a quiet entry and rotates again.
				view.Active, view.Status.Phase, view.Status.Detail = true, statuscenter.AgentTool, "Working"
				strip.Update(view, width, th, tokens)
				restarted := strip.Line(110000)
				if !restarted.TextTide || restarted.TideCenter >= 0 {
					t.Fatal("resumed tide did not enter from outside the text")
				}
				if strip.Line(116100).PlainText() != restarted.PlainText() {
					t.Fatal("compact task unexpectedly rotated")
				}
			})
		}
	}
}

func TestCompactionActivityOwnsStripUntilNextTurn(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	tokens := ui.NewTokenSet(th)
	var strip ActivityStrip
	view := statuscenter.AgentActivityView{
		Active: true,
		Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentCompacting, Detail: "Compacting context"},
		Plan: &activity.Plan{ID: "unrelated-plan", Status: "active", Total: 4, Completed: 3,
			Current: []activity.Step{{Number: 4, Text: "Run build, tests, and whole-repo lint"}}},
	}
	for _, phase := range []struct {
		name, label string
		active      bool
	}{
		{"compaction_preparing", "Compacting context", true},
		{"compaction_extracting", "Compacting context", true},
		{"compaction_retrying", "! Recovering compaction", true},
		{"compaction_committing", "Saving checkpoint", true},
		{"compaction_cancelling", "Stopping compaction", false},
		{"compaction_completed", "Context compacted · Ready to continue", false},
		{"compaction_cancelled", "Compaction cancelled", false},
		{"compaction_failed", "x Compaction failed · details in transcript", false},
		{"compaction_interrupted", "! Compaction interrupted · original context kept", false},
	} {
		view.Active, view.CompactionPhase = phase.active, phase.name
		strip.Update(view, 100, th, tokens)
		for _, frame := range []int{0, 6500, 14000} {
			line := strip.Line(frame)
			if got := line.PlainText(); got != phase.label || line.TextTide != phase.active {
				t.Fatalf("phase=%s frame=%d: strip=%q active=%v", phase.name, frame, got, line.TextTide)
			}
		}
	}
	view.CompactionPhase = ""
	view.Active = true
	view.Status.Phase, view.Status.Detail = statuscenter.AgentTool, "Working"
	strip.Update(view, 100, th, tokens)
	if got := strip.Line(15000).PlainText(); got != "3/4 done · Working on 4" {
		t.Fatalf("next turn did not restore the plan: %q", got)
	}
}

func TestActivityStripLiveTextKeepsCrestPosition(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	var strip ActivityStrip
	view := statuscenter.AgentActivityView{Active: true, TideForward: true, Thinking: "Inspecting state",
		ThinkingDisplay: reasoning.Display{Kind: reasoning.Summary}, Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentThinking}}
	strip.Update(view, 100, th, tokens)
	strip.Line(1700000000013)
	before := strip.Line(1700000001613)
	view.Thinking += " while more words arrive from the provider"
	strip.Update(view, 100, th, tokens)
	after := strip.Line(1700000001613)
	if after.VisibleWidth() <= before.VisibleWidth() || after.TideCenter != before.TideCenter {
		t.Fatalf("streamed words moved the crest: %f -> %f", before.TideCenter, after.TideCenter)
	}
	strip.Update(view, 45, th, tokens)
	if resized := strip.Line(1700000001613); resized.TideCenter != before.TideCenter {
		t.Fatal("resize rephased a visible crest")
	}
}

func BenchmarkActivityStripRetainedFrame(b *testing.B) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	var strip ActivityStrip
	view := statuscenter.AgentActivityView{Active: true, Thinking: "**Inspecting** `shared` state", ThinkingDisplay: reasoning.Display{Kind: reasoning.Summary}, Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentThinking}}
	strip.Update(view, 100, th, tokens)
	b.ReportAllocs()

	for i := 0; b.Loop(); i++ {
		strip.Update(view, 100, th, tokens)
		_ = strip.Line(i * 16)
	}
}

func TestCompactPlanStatusShowsProgressWithoutCopyingPlanText(t *testing.T) {
	th := theme.DefaultDark()
	p := &activity.Plan{ID: "p", Total: 5, Completed: 2, Skipped: 1, Objective: "Must not appear",
		Current: []activity.Step{{Number: 3, Status: "in_progress", Text: "Task name", Reason: "Must not appear"}},
		Next:    &activity.Step{Number: 4, Text: "Must not appear"}}
	var strip ActivityStrip
	strip.Update(statuscenter.AgentActivityView{Active: true, Plan: p, SuccessfulCalls: 99, CallsKnown: true,
		Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentTool, Detail: "Running tools"}}, 200, th, ui.NewTokenSet(th))
	for _, frame := range []int{0, 6100, 18000} {
		if got := strip.Line(frame).PlainText(); got != "2/5 done · Working on 3 · 1 skipped" {
			t.Fatalf("compact task = %q", got)
		}
	}
}

func TestCompactPlanStatusTracksRunningStepsAcrossRevisions(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	var strip ActivityStrip
	running := []activity.Step{
		{Number: 1, Status: "in_progress", Text: "Verify the parser"},
		{Number: 2, Status: "in_progress", Text: "Check the reader"},
		{Number: 3, Status: "in_progress", Text: "Test the writer"},
	}
	next := &activity.Step{Number: 4, Status: "pending", Text: "Review the results"}
	view := statuscenter.AgentActivityView{Active: true, Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentTool}}
	for i, tc := range []struct {
		current []activity.Step
		next    *activity.Step
		want    string
	}{
		{running, next, "Working on 1, 2, 3 of 6"},
		{[]activity.Step{running[0], running[2]}, next, "Working on 1, 3 of 6"},
		{running[2:], next, "Working on 3 of 6"},
		{[]activity.Step{{Number: 2, Status: "blocked"}, {Number: 3, Status: "failed"}}, next, "Blocked: 2 · Failed: 3"},
		{[]activity.Step{{Number: 2, Status: "blocked"}}, nil, "Blocked: 2"},
		{nil, next, "Next: step 4"},
	} {
		revision := uint64(i + 1)
		view.Plan = &activity.Plan{ID: "p", Revision: revision, Status: "active", Total: 6, Current: tc.current, Next: tc.next}
		strip.Update(view, 80, th, tokens)
		if got := strip.Line(0).PlainText(); got != tc.want {
			t.Errorf("revision %d: got %q, want %q", revision, got, tc.want)
		}
	}
}

func TestNarrowPlanStripKeepsWorkingStepNumbersBeforeDoneCount(t *testing.T) {
	th := theme.DefaultDark()
	p := &activity.Plan{Total: 7, Completed: 1, Steps: []activity.Step{
		{Number: 1, Status: "completed"},
		{Number: 2, Status: "in_progress", Text: "First task name"},
		{Number: 4, Status: "in_progress", Text: "Second task name"},
	}}
	for _, tt := range []struct {
		width int
		want  string
	}{{42, "1/7 done · Working on 2, 4"}, {16, "Working on 2, 4"}, {13, "Working: 2, 4"}, {11, "2 underway"}} {
		var strip ActivityStrip
		strip.Update(statuscenter.AgentActivityView{Active: true, Plan: p,
			Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentTool}},
			tt.width, th, ui.NewTokenSet(th))
		if got := strip.Line(0).PlainText(); got != tt.want {
			t.Errorf("%d columns: got %q, want %q", tt.width, got, tt.want)
		}
	}
}

// A plan paused at the end of one run (waiting for the user) is not the
// activity of later runs. It used to pin "Plan paused" to the status strip of
// every later run in the session until the model touched the plan again.
func TestPausedPlanDoesNotOwnLaterRunStatus(t *testing.T) {
	th := theme.DefaultDark()
	paused := &activity.Plan{ID: "p", Revision: 4, Status: "paused", Total: 2, Completed: 1,
		Steps:   []activity.Step{{Number: 1, Status: "completed", Text: "Done"}, {Number: 2, Status: "blocked", Text: "Wait for the user"}},
		Current: []activity.Step{{Number: 2, Status: "blocked", Text: "Wait for the user"}}}
	var strip ActivityStrip
	strip.Update(statuscenter.AgentActivityView{Active: true, Plan: paused,
		Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentTool, Detail: "Running tools"}}, 200, th, ui.NewTokenSet(th))
	for _, frame := range []int{0, 6100, 18000} {
		if got := strip.Line(frame).PlainText(); strings.Contains(got, "Plan") || strings.Contains(got, "Wait for the user") {
			t.Fatalf("frame %d shows the paused plan as run activity: %q", frame, got)
		}
	}
	resumed := *paused
	resumed.Status, resumed.Revision = "active", 5
	resumed.Steps = []activity.Step{paused.Steps[0], {Number: 2, Status: "in_progress", Text: "Wait for the user"}}
	resumed.Current = resumed.Steps[1:]
	strip.Update(statuscenter.AgentActivityView{Active: true, Plan: &resumed,
		Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentTool, Detail: "Running tools"}}, 200, th, ui.NewTokenSet(th))
	if got := strip.Line(0).PlainText(); !strings.Contains(got, "1/2 done · Working on 2") {
		t.Fatalf("resumed plan is not shown: %q", got)
	}
}

func TestAttentionAndInterruptionOutrankPlanEvenWithStaleActiveFlag(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	for _, active := range []bool{false, true} {
		for _, tc := range []struct {
			phase statuscenter.AgentPhase
			label string
		}{
			{statuscenter.AgentNeedsAttention, "! Needs attention · /retry to continue"},
			{statuscenter.AgentInterrupted, "! Interrupted · /retry to continue"},
			{statuscenter.AgentCancelled, "Stopped"},
		} {
			var strip ActivityStrip
			strip.Update(statuscenter.AgentActivityView{Active: active, Plan: &activity.Plan{Total: 2, Current: []activity.Step{{Number: 1, Text: "Hidden task"}}},
				Status: statuscenter.AgentStatusSnapshot{Phase: tc.phase}}, 200, th, ui.NewTokenSet(th))
			for _, frame := range []int{0, 6001, 12001} {
				line := strip.Line(frame)
				if line.PlainText() != tc.label || line.TextTide {
					t.Fatalf("active=%v phase=%s: %+v", active, tc.phase, line)
				}
			}
		}
	}
}

func TestActivityStripFollowsFontOnRetainedTokens(t *testing.T) {
	th := theme.DefaultLight()
	tokens := ui.NewTokenSet(th)
	var strip ActivityStrip
	view := statuscenter.AgentActivityView{Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentFailed}}
	for _, tc := range []struct {
		nerd bool
		want string
	}{{false, "x "}, {true, "\uf00d "}, {false, "x "}} {
		th.Tree.Config.UseNerdFont = &tc.nerd
		tokens.Rebuild(th)
		strip.Update(view, 80, th, tokens)
		if got := strip.Line(0).PlainText(); got != tc.want+"Turn failed · details in transcript" {
			t.Fatalf("font %v: %q", tc.nerd, got)
		}
	}
}

// A provider retry waited in the same quiet ink as ordinary work, so a rate
// limit read as "all is well". Problem rows lead with the transcript's sign
// in its color; the retry heading and countdown are in the warning color and
// the provider's reason stays supporting text, on every countdown frame.
func TestActivityStripMarksProblemStates(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	retryAt := time.UnixMilli(70_000)
	for _, tc := range []struct {
		name  string
		view  statuscenter.AgentActivityView
		mark  string
		role  ui.SemanticColor
		text  string
		frame int
	}{
		{"rate limit retry", statuscenter.AgentActivityView{Active: true, RetryAttempt: 2, RetryLimit: 6, RetryReason: "Provider rate limit reached",
			Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentRetrying, RetryAt: retryAt}},
			"! ", ui.ColorWarning, "! Retrying request · attempt 2/6 · in 65s · Provider rate limit reached", 5_000},
		{"recovering", statuscenter.AgentActivityView{Active: true, Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentRecovering}},
			"! ", ui.ColorWarning, "! Recovering", 0},
		{"needs attention", statuscenter.AgentActivityView{Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentNeedsAttention}},
			"! ", ui.ColorWarning, "! Needs attention · /retry to continue", 0},
		{"failed", statuscenter.AgentActivityView{Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentFailed}},
			"x ", ui.ColorError, "x Turn failed · details in transcript", 0},
	} {
		var strip ActivityStrip
		strip.Update(tc.view, 120, th, ui.NewTokenSet(th))
		for _, frame := range []int{tc.frame, tc.frame + 1_000} {
			line := strip.Line(frame)
			if len(line.Spans) < 2 || line.Spans[0].Text != tc.mark || line.Spans[0].Role != tc.role || line.Spans[1].Role != tc.role {
				t.Fatalf("%s frame %d: no %q sign in %v: %+v", tc.name, frame, tc.mark, tc.role, line.Spans)
			}
			if frame == tc.frame && line.PlainText() != tc.text {
				t.Fatalf("%s: strip=%q want %q", tc.name, line.PlainText(), tc.text)
			}
			if tc.name == "rate limit retry" && line.Spans[len(line.Spans)-1].Role != ui.ColorActivityText {
				t.Fatalf("retry reason is not supporting text: %+v", line.Spans)
			}
		}
	}
	// Ordinary work and a stop by the user carry no problem sign.
	for _, phase := range []statuscenter.AgentPhase{statuscenter.AgentTool, statuscenter.AgentCancelled, statuscenter.AgentWaiting} {
		var strip ActivityStrip
		strip.Update(statuscenter.AgentActivityView{Active: phase != statuscenter.AgentCancelled, Status: statuscenter.AgentStatusSnapshot{Phase: phase, Detail: "Working"}}, 120, th, ui.NewTokenSet(th))
		if text := strip.Line(0).PlainText(); strings.HasPrefix(text, "!") || strings.HasPrefix(text, "x") {
			t.Fatalf("phase %s shows a problem sign: %q", phase, text)
		}
	}
}

// A model change is visible in the strip: while the request in flight keeps
// its model the strip alternates the work with "Will switch …", and the Errand
// checkpoint for the new model names itself instead of plain compaction.
func TestActivityStripShowsPendingModelChangeAndItsHandoff(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	var strip ActivityStrip
	view := statuscenter.AgentActivityView{Active: true, PendingModel: "model-b",
		Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentTool, Detail: "Running read_file"}}
	strip.Update(view, 100, th, tokens)
	var shown []string
	for frame := 0; frame < 4*ActivityPageDuration; frame += ActivityPageDuration / 2 {
		shown = append(shown, strip.Line(frame).PlainText())
	}
	if all := strings.Join(shown, "\n"); !strings.Contains(all, "Working") || !strings.Contains(all, "Will switch to model-b after this step") {
		t.Fatalf("strip = %q; want the work and the pending model change", shown)
	}
	view.Status.Phase, view.Status.TotalBytes, view.Status.UploadedBytes = statuscenter.AgentUploading, 1000, 10
	strip.Update(view, 100, th, tokens)
	for _, frame := range []int{0, ActivityPageDuration * 2} {
		if got := strip.Line(frame).PlainText(); strings.Contains(got, "Will switch") {
			t.Fatalf("an upload must keep the strip: %q", got)
		}
	}
	view.PendingModel, view.CompactionPhase, view.CompactionTrigger = "", "compaction_extracting", "model_change"
	strip.Update(view, 100, th, tokens)
	if got := strip.Line(0).PlainText(); got != "Preparing context with Errand" {
		t.Fatalf("handoff strip = %q", got)
	}
}

func TestThinkingDisclosureUsesCurrentFontAndSpace(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	var strip ActivityStrip
	view := statuscenter.AgentActivityView{Active: true, ThinkingID: "draft", Thinking: "Latest paragraph", ThinkingDisplay: reasoning.Display{Kind: reasoning.Provisional}, Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentThinking}}
	for _, open := range []bool{false, true} {
		view.ThinkingExpanded = open
		for _, nerd := range []bool{false, true, false} {
			th.Tree.Config.UseNerdFont = new(nerd)
			tokens.Rebuild(th)
			strip.Update(view, 60, th, tokens)
			mark := ui.DisclosureGlyph(tokens, open)
			want := "Thinking " + mark
			if !open {
				want += ui.IconSpace(mark) + "· Latest paragraph"
			}
			if line := strip.Line(200).PlainText(); line != want {
				t.Errorf("nerd=%t open=%t got %q want %q", nerd, open, line, want)
			}
		}
	}
}
