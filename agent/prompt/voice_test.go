package prompt

import (
	"strings"
	"testing"

	"crude/types/activity"
)

// The person asks what is still open. The voice knows it from the plan, and it
// hears the plan again only when that changes.
func TestVoiceWorkTellsThePlanWhenItChanges(t *testing.T) {
	steps := []activity.Step{
		{Text: "Fix the whole-word search", Status: "completed"},
		{Text: "Fix the checkbox", Status: "in_progress"},
		{Text: "Fix group twelve", Status: "pending"},
		{Text: "Test <both> searches", Status: "pending"},
		{Text: "Change the icons", Status: "cancelled"},
	}
	work := VoiceWork{Active: true, Doing: "Run the tests", Step: "Fix the checkbox", Plan: VoicePlan(steps)}
	const want = "Work runs now. You are at: Fix the checkbox. Action: Run the tests. Your plan now. Done: Fix the whole-word search. Now: Fix the checkbox. " +
		"Not started: Fix group twelve; Test &lt;both&gt; searches. Left out: Change the icons."
	if got := work.Since(VoiceWork{}); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	next := work
	next.Doing = "Edit a file"
	if got := next.Since(work); got != "Work runs now. You are at: Fix the checkbox. Action: Edit a file." {
		t.Errorf("the same plan came again: %q", got)
	}
	if got := (VoiceWork{}).Since(work); !strings.HasSuffix(got, "The plan is closed.") {
		t.Errorf("the voice still has the old plan: %q", got)
	}
}
