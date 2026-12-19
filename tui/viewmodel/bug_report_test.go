package viewmodel

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/clipboard"
	"crude/tui/screens/connectionpopover"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"crude/types/control"
)

// bugReportLaunches records the browser and file manager requests instead
// of starting either.
func bugReportLaunches(t *testing.T, app *App) (links *[]string, revealed *[]string) {
	t.Helper()
	state := asyncIOStateFor(app)
	links, revealed = new([]string), new([]string)
	state.browserLaunch = func(_ context.Context, link string) error {
		*links = append(*links, link)
		return nil
	}
	state.desktopLaunch = func(_ context.Context, path string, reveal bool) error {
		if reveal {
			*revealed = append(*revealed, path)
		}
		return nil
	}
	return links, revealed
}

func setBugReportField(t *testing.T, app *App, id, value string) {
	t.Helper()
	field := app.bugReport.model.Field(id)
	if field == nil {
		t.Fatalf("Report a bug has no %q field", id)
	}
	field.Value = ui.StringValue(value)
}

// The popover's footer opens Report a bug; Open on GitHub fills the
// repository's bug form and attaches nothing unless the user asks.
func TestReportABugOpensGitHubFormWithoutLogsByDefault(t *testing.T) {
	app, _ := newConnectionHealthApp(t)
	links, revealed := bugReportLaunches(t, app)
	saved := 0
	app.ConfigureDiagnosticsReport(func(context.Context) (string, error) {
		saved++
		return "", nil
	})
	app.openConnectionHover(shellheader.ConnectionAction)
	if app.connectionHover == nil {
		t.Fatal("the connection popover did not open")
	}
	runAppCommand(t, app, app.handleConnectionHealthAction(connectionpopover.ActionMsg{Screen: app.connectionHover.body, Action: connectionpopover.ActionReportBug}))
	if app.bugReport == nil || !app.overlayHost.IsOpen(bugReportOverlay) || app.connectionHover != nil {
		t.Fatal("Report a bug did not replace the popover with its form")
	}
	runAppCommand(t, app, app.handleBugReportAction(actionBugReportOpen))
	if len(*links) != 0 || !app.overlayHost.IsOpen(bugReportOverlay) {
		t.Fatal("a report without a title left Crude")
	}
	setBugReportField(t, app, "title", "Sidebar loses its width")
	setBugReportField(t, app, "result", "The sidebar returns to its old width.")
	setBugReportField(t, app, "steps", "1. Drag the divider\n2. Restart")
	runAppCommand(t, app, app.handleBugReportAction(actionBugReportOpen))
	if saved != 0 || len(*revealed) != 0 {
		t.Fatal("diagnostics were saved or shown without the user's consent")
	}
	if len(*links) != 1 || app.overlayHost.IsOpen(bugReportOverlay) {
		t.Fatalf("links %v; the form did not close after opening the report", *links)
	}
	link, err := url.Parse((*links)[0])
	if err != nil || link.Host != "github.com" || link.Path != "/opencrude/crude/issues/new" {
		t.Fatalf("report link %q is not Crude's issue form", (*links)[0])
	}
	q := link.Query()
	if q.Get("template") != "03-bug.yml" || q.Get("title") != "Sidebar loses its width" || q.Get("steps") != "1. Drag the divider\n2. Restart" ||
		q.Get("result") != "The sidebar returns to its old width." || !strings.HasPrefix(q.Get("environment"), "Crude ") || q.Get("evidence") != "" {
		t.Fatalf("report fields = %v", q)
	}
}

// With Include run logs on, Crude saves the zip, names it in the report
// and shows it in the file manager for the user to attach.
func TestReportABugAttachesDiagnosticsOnlyWhenChosen(t *testing.T) {
	app := newFullTestApp(t)
	app.registerOverlayHandlers()
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	links, revealed := bugReportLaunches(t, app)
	zip := t.TempDir() + "/crude-diagnostics-test.zip"
	app.ConfigureDiagnosticsReport(func(context.Context) (string, error) { return zip, nil })
	app.openBugReport(bugReportDraft{Title: "Crash on start"})
	app.bugReport.model.Field("logs").Value = ui.StringValue("on")
	runAppCommand(t, app, app.handleBugReportAction(actionBugReportOpen))
	if len(*links) != 1 || len(*revealed) != 1 || (*revealed)[0] != zip {
		t.Fatalf("links %v, revealed %v", *links, *revealed)
	}
	link, _ := url.Parse((*links)[0])
	if evidence := link.Query().Get("evidence"); !strings.Contains(evidence, "crude-diagnostics-test.zip") {
		t.Fatalf("the report does not name the diagnostics zip: %q", evidence)
	}
}

func TestBugReportShowsConsentAndActionsAtPhoneWidth(t *testing.T) {
	app := newFullTestApp(t)
	app.registerOverlayHandlers()
	app.Update(tea.WindowSizeMsg{Width: 50, Height: 22})
	app.openBugReport(bugReportDraft{})
	text := app.View().RenderContent()
	for _, label := range []string{"Title", "What happened", "Steps to reproduce", "Include run logs", "Off", "private data", "Open on GitHub", "Attach", "Cancel"} {
		if !strings.Contains(text, label) {
			t.Fatalf("the initial report does not show %q:\n%s", label, text)
		}
	}
}

func TestBugReportPicksFilesPastesScreenshotsAndRemovesOne(t *testing.T) {
	root := t.TempDir()
	image := attachmentImageBytes(t)
	for name, data := range map[string][]byte{"first.png": image, "details.txt": []byte("private file bytes")} {
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	paneJourneySize(app, 120, 34)
	links, _ := bugReportLaunches(t, app)
	var folder string
	asyncIOStateFor(app).desktopLaunch = func(_ context.Context, path string, reveal bool) error {
		if reveal {
			t.Error("expected the folder, not an individual file")
		}
		folder = path
		return nil
	}
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{read: func(format clipboard.Format) []byte {
		if format == clipboard.FmtImage {
			return image
		}
		return nil
	}}))
	app.openBugReport(bugReportDraft{Title: "Example"})
	click := func(label string) {
		t.Helper()
		x, y, ok := presentedTextAt(app, label)
		if !ok {
			t.Fatalf("report does not show %q: %s", label, app.View().RenderContent())
		}
		rowJourneyClick(t, app, x+1, y, tea.MouseLeft)
	}
	click("Attach")
	click("Add files…")
	if !app.overlayHost.IsOpen(ui.OverlayFilePicker) || !app.bugReport.picking {
		t.Fatal("the report did not own the file picker")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return !app.FilePicker.AsyncDirectoryLoading() })
	for _, name := range []string{"details.txt", "first.png"} {
		if !app.FilePicker.TogglePath(filepath.Join(root, name)) {
			t.Fatalf("could not select %s", name)
		}
	}
	runAppCommand(t, app, app.FilePicker.ConfirmSelection().Cmd)
	click("Files (2)")
	click("Paste screenshot")
	click("Files (3)")
	click("Paste screenshot")
	click("Files (4)")
	click("first.png")
	if len(app.bugReport.files) != 3 || len(*links) != 0 || folder != "" {
		t.Fatal("removal failed or an attachment left the draft early")
	}
	if err := os.WriteFile(filepath.Join(root, "details.txt"), []byte("later edit"), 0600); err != nil {
		t.Fatal(err)
	}
	click("Open on GitHub")
	if len(*links) != 1 || strings.Contains((*links)[0], "details.txt") || strings.Contains((*links)[0], "private") {
		t.Fatalf("private attachment data reached the URL: %v", *links)
	}
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) != 3 {
		t.Fatalf("report folder: %v, %v", entries, err)
	}
	for i, entry := range entries {
		got, err := os.ReadFile(filepath.Join(folder, entry.Name()))
		want := image
		if i == 0 {
			want = []byte("private file bytes")
		}
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("attachment %s changed: %v", entry.Name(), err)
		}
	}
}

// A description too long for an address goes by clipboard; the link keeps
// the title and environment.
func TestBugReportLinkMovesALongDescriptionToTheClipboard(t *testing.T) {
	long := strings.Repeat("The editor freezes after a paste. ", 400)
	link, clipboard := bugReportLink(bugReportDraft{Title: "Freeze", WhatHappened: long, Steps: "1. Paste"}, "Crude dev · windows/amd64", "")
	if len(link) > bugReportMaxURL || !strings.Contains(clipboard, long) || !strings.Contains(clipboard, "1. Paste") {
		t.Fatalf("link %d bytes, clipboard %d bytes", len(link), len(clipboard))
	}
	parsed, _ := url.Parse(link)
	if parsed.Query().Get("title") != "Freeze" || !strings.Contains(parsed.Query().Get("result"), "clipboard") {
		t.Fatalf("long report link = %v", parsed.Query())
	}
	if _, clipboard := bugReportLink(bugReportDraft{Title: "Short"}, "Crude dev", ""); clipboard != "" {
		t.Fatal("a short report used the clipboard")
	}
}

// An agent opens a prefilled draft. The form's consent and decision are the
// user's: semantic control cannot toggle diagnostics or open the report.
func TestBugReportCommandOpensADraftThatOnlyTheUserSends(t *testing.T) {
	d, ok := ShellCommandDescriptor("bug.report")
	if !ok || d.Effect != control.Write || d.HumanOnly {
		t.Fatalf("bug.report descriptor = %+v", d)
	}
	app := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), t.TempDir()).app
	links, revealed := bugReportLaunches(t, app)
	if got := productRequest(t, app, "bug.report", "", "", map[string]any{"title": "test", "logs": true}, nil); got.State != control.Failed || app.bugReport != nil {
		t.Fatalf("the agent supplied its own consent: %+v", got)
	}
	draft := bugReportDraft{Title: "Agent found a crash", WhatHappened: "The core restarted."}
	if got := productRequest(t, app, "bug.report", "", "", draft, nil); got.State != control.Applied || app.bugReport == nil {
		t.Fatalf("the connected shell did not accept the draft: %+v", got)
	}
	if got := app.bugReport.draft(); got.Title != "Agent found a crash" || got.WhatHappened != "The core restarted." {
		t.Fatalf("draft = %+v", got)
	}
	owner := shellControlHost{window: app.overlayHost.Window(bugReportOverlay)}
	for _, id := range []string{"bug-report/form", "bug-report/actions"} {
		effect, human, err := app.describeLocalControl(owner, ui.ComponentID(id), "activate", ui.ControlOperation{Verb: "activate"})
		if err != nil || !human || effect == "" {
			t.Fatalf("%s: effect %q, human %v, err %v", id, effect, human, err)
		}
	}
	if ui.BoolFieldValue(app.bugReport.model.Field("logs")) || len(*links) != 0 || len(*revealed) != 0 {
		t.Fatal("opening the draft enabled logs or launched another application")
	}
}
