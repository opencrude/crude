package viewmodel

import (
	"context"
	"errors"
	"strings"
	"testing"

	"crude/types/statuscenter"
)

func newestNotice(t *testing.T, app *App) statuscenter.NotificationRecord {
	t.Helper()
	notices := app.ws.Status().Notifications(true)
	if len(notices) == 0 {
		t.Fatal("no notice was shown")
	}
	return notices[0]
}

// Save Diagnostics Report in the command palette writes the report off the
// UI goroutine, then says where it is and copies the path, so a tester can
// attach it without knowing where Crude keeps its files.
func TestDiagnosticsReportCommandTellsWhereTheReportIs(t *testing.T) {
	app := newTestApp(t)
	if cmd := app.executePaletteCommand("diagnostics.report"); cmd != nil {
		t.Fatal("a window without a report writer must not start one")
	}
	if notice := newestNotice(t, app); !strings.Contains(notice.Summary, "crude --diagnostics-report") {
		t.Fatalf("the user was not told how to save a report: %q", notice.Summary)
	}

	const path = "/home/tester/.crude/reports/crude-diagnostics-20261130T120000Z.zip"
	result := error(nil)
	app.ConfigureDiagnosticsReport(func(ctx context.Context) (string, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("a report has no time limit")
		}
		return path, result
	})
	cmd := app.executePaletteCommand("diagnostics.report")
	if cmd == nil {
		t.Fatal("the command did not start a report")
	}
	if notice := newestNotice(t, app); notice.Summary != "Saving a diagnostics report…" {
		t.Fatalf("progress notice = %q", notice.Summary)
	}
	saved, ok := cmd().(diagnosticsReportSavedMsg)
	if !ok {
		t.Fatal("the report command returned no result")
	}
	if copyPath := app.applyDiagnosticsReportSaved(saved); copyPath == nil {
		t.Fatal("the report path was not copied")
	}
	if notice := newestNotice(t, app); !strings.Contains(notice.Summary, path) ||
		!strings.Contains(notice.Summary, "Read it before you share it") || strings.Contains(notice.Summary, "copied") {
		t.Fatalf("saved notice = %q", notice.Summary)
	}

	result = errors.New("no space left on device")
	saved = app.executePaletteCommand("diagnostics.report")().(diagnosticsReportSavedMsg)
	if app.applyDiagnosticsReportSaved(saved) != nil {
		t.Fatal("a failed report copied a path")
	}
	if notice := newestNotice(t, app); notice.Severity != statuscenter.SeverityError ||
		notice.Summary != "Could not save the diagnostics report." || notice.Detail != result.Error() {
		t.Fatalf("failure notice = %+v", notice)
	}

	stale := saved
	stale.err = nil
	app.workspaces.switchGen.Add(1)
	before := len(app.ws.Status().Notifications(true))
	if app.applyDiagnosticsReportSaved(stale) != nil || len(app.ws.Status().Notifications(true)) != before {
		t.Fatal("a result from before a workspace switch changed this workspace")
	}
}
