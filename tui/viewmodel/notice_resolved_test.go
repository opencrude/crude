package viewmodel

import (
	"testing"
	"time"

	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace/workstatus"
)

// A failure that a later run corrected must not keep its error look, and it
// leaves the list after a while.
func TestCorrectedFailureGoesQuietAndLeavesNotices(t *testing.T) {
	app := newFullTestApp(t)
	center := wsOf(app).Status
	center.Notify(statuscenter.NotificationRecord{
		Source: workstatus.NoticeSourceRun, Severity: statuscenter.SeverityError, Summary: "The run stopped",
		Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: "worker"},
	})
	tone := func() (ui.SemanticColor, bool) {
		for _, item := range app.statusNotificationItems() {
			if item.Label == "The run stopped" {
				return item.IconTone, true
			}
		}
		return ui.ColorFg, false
	}
	if got, shown := tone(); !shown || got != ui.ColorError {
		t.Fatalf("a new failure: shown %t, tone %v", shown, got)
	}
	center.ResolveAgentFailures("worker")
	if got, shown := tone(); !shown || got != ui.ColorMuted {
		t.Fatalf("a corrected failure: shown %t, tone %v", shown, got)
	}
	now := time.Now()
	record := statuscenter.NotificationRecord{ResolvedAt: now.Add(-resolvedNoticeLife - time.Minute)}
	if noticeListed(record, now) {
		t.Fatal("a corrected failure stays in the list for good")
	}
	record.ResolvedAt = time.Time{}
	if !noticeListed(record, now) {
		t.Fatal("an open failure left the list")
	}
}
