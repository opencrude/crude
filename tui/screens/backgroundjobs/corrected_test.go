package backgroundjobs

import (
	"testing"
	"time"

	"crude/tui/theme"
	"crude/tui/ui"
)

// A failure that the same agent corrected with the same command needs nobody.
func TestACorrectedJobIsQuiet(t *testing.T) {
	now := time.Now()
	failed := Job{TaskID: "1", OwnerID: "a", Handle: "test", Command: "go test ./...", Status: "failed", StartedAt: now.Add(-9 * time.Second), EndedAt: now.Add(-6 * time.Second)}
	again := Job{TaskID: "2", OwnerID: "a", Handle: "test-2", Command: failed.Command, Status: "completed", StartedAt: now.Add(-3 * time.Second), EndedAt: now}
	other := again
	other.OwnerID = "b"
	screen := New(theme.DefaultDark())
	red, muted := screen.tokens.Color(ui.ColorError), screen.tokens.Color(ui.ColorMuted)
	for name, c := range map[string]struct {
		jobs  []Job
		quiet bool
	}{"alone": {[]Job{failed}, false}, "corrected": {[]Job{again, failed}, true}, "another agent": {[]Job{other, failed}, false}} {
		screen.SetJobs(c.jobs, now)
		want := red
		if c.quiet {
			want = muted
		}
		if _, ink, _ := screen.statusGlyph(failed, 0); !ink.Equal(want) || screen.NeedsAttention() == c.quiet {
			t.Errorf("%s: ink %v, attention %v", name, ink, screen.NeedsAttention())
		}
	}
}
