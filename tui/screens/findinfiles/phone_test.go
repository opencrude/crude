package findinfiles

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/fileio"
)

const phoneCols, phoneRows = 41, 40

// phoneSearch shows the results in the content of a phone's sheet.
func phoneSearch(t *testing.T, mode Mode, results []fileio.ProjectSearchMatch, err error) (*Screen, *ui.Host) {
	t.Helper()
	th := theme.DefaultDark()
	s := New(th)
	s.Open(t.TempDir())
	s.SetMode(mode)
	host := ui.NewHost(th, s)
	s.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	s.SetLayoutHandler(host.MarkLayout)
	host.SetCoarsePointer(true)
	host.SetPhoneScreen(true)
	host.SetViewportWidth(phoneCols + 2*ui.PhoneMargin)
	host.Resize(phoneCols, phoneRows)
	s.SetQuery("needle")
	s.ScheduleSearch()
	s.ApplySearchResults(s.Generation(), results, err, time.Millisecond)
	return s, host
}

func phoneScreen(host *ui.Host) []string {
	host.Layout()
	buf := surface.NewCellBuffer(phoneCols, phoneRows)
	host.Paint(buf)
	return strings.Split(bufferText(buf), "\n")
}

// phoneTap taps the first place of label.
func phoneTap(t *testing.T, host *ui.Host, label string) ui.EventResult {
	t.Helper()
	rows := phoneScreen(host)
	for y, line := range rows {
		if before, _, ok := strings.Cut(line, label); ok {
			return host.Handle(tea.MouseClickMsg{X: rendering.VisibleWidth(before), Y: y, Button: tea.MouseLeft})
		}
	}
	t.Fatalf("no %q on the screen:\n%s", label, strings.Join(rows, "\n"))
	return ui.EventResult{}
}

// One tap on a match opens it: a finger has no double click, and the phone
// has no room for the desktop's preview and its Open button.
func TestPhoneTapOpensMatchAndFoldsFile(t *testing.T) {
	screen, host := phoneSearch(t, ModeFind, groupedFixtureResults(), nil)
	page := strings.Join(phoneScreen(host), "\n")
	for _, want := range []string{"3 in 2 files", "needle second", "Line 9", "a.go"} {
		if !strings.Contains(page, want) {
			t.Fatalf("no %q on the screen:\n%s", want, page)
		}
	}
	if strings.Contains(page, "Open") || strings.Contains(page, "Close") || screen.ShowsPreview() {
		t.Fatalf("the phone shows the desktop's preview or buttons:\n%s", page)
	}
	result := phoneTap(t, host, "needle second")
	if result.Cmd == nil {
		t.Fatal("a tap on a match opened nothing")
	}
	if msg, ok := result.Cmd().(OpenMsg); !ok || msg.Match.Line != 9 {
		t.Fatalf("the tap sent %#v", msg)
	}

	if result = phoneTap(t, host, "a.go"); result.Cmd != nil {
		t.Fatal("a tap on a file opened it")
	}
	if page = strings.Join(phoneScreen(host), "\n"); strings.Contains(page, "needle second") || !strings.Contains(page, "needle beta") {
		t.Fatalf("the tap did not fold the file:\n%s", page)
	}
}

// A message that does not fit beside the filters gets rows of its own.
func TestPhoneSearchShowsLongMessages(t *testing.T) {
	_, host := phoneSearch(t, ModeFind, nil, errors.New("the pattern is missing a closing bracket after the third character"))
	page := strings.Join(strings.Fields(strings.Join(phoneScreen(host), "\n")), " ")
	if !strings.Contains(page, "missing a closing bracket after the third character") {
		t.Fatalf("the message is cut: %s", page)
	}
}

// Replace has one button that names what it changes, and a tap on a match
// never replaces it.
func TestPhoneReplaceAll(t *testing.T) {
	screen, host := phoneSearch(t, ModeReplace, groupedFixtureResults(), nil)
	screen.SetReplacement("pin")
	field, ok := host.ScreenRect(ReplaceID)
	if !ok || field.Y < ui.PhoneTargetRows {
		t.Fatalf("the replacement field is at %+v", field)
	}
	result := phoneTap(t, host, "Replace all")
	if result.Cmd == nil {
		t.Fatal("Replace All did nothing")
	}
	if msg, ok := result.Cmd().(ReplaceMsg); !ok || !msg.All || msg.Replacement != "pin" {
		t.Fatalf("Replace All sent %#v", msg)
	}
}
