package findinfiles

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

func typeText(host *ui.Host, text string) (last tea.Cmd) {
	for _, r := range text {
		last = host.Handle(tea.KeyPressMsg{Code: r, Text: string(r)}).Cmd
	}
	return last
}

// searchRequest runs the commands of one key and returns the search they ask
// for after the wait.
func searchRequest(s *Screen, cmd tea.Cmd) (SearchRequestMsg, bool) {
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		switch msg := next().(type) {
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case ui.SearchDebouncedMsg:
			queue = append(queue, s.HandleSearchDebounced(msg))
		case SearchRequestMsg:
			return msg, true
		}
	}
	return SearchRequestMsg{}, false
}

// The two fields share a row that starts and ends with the row of the query, and
// the search that follows a change has the folder and the names.
func TestScopeFieldsLimitTheSearch(t *testing.T) {
	s, host := searchHost(t)
	s.SetSearchDebounce(0)
	s.SetQuery("needle")
	s.ScheduleSearch()
	s.ApplySearchResults(s.Generation(), groupedFixtureResults(), nil, 0)
	host.Layout()
	folder, files, filter := s.folderField.Bounds(), s.filesField.Bounds(), s.regexToggle.Bounds()
	if query := s.queryField.Bounds(); folder.X != query.X || folder.Y != query.Y+2 || files.Y != folder.Y || files.X <= folder.X+folder.W || files.X+files.W != filter.X+filter.W {
		t.Fatalf("query %+v, folder %+v, names %+v", query, folder, files)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	if host.Focused() != FolderID {
		t.Fatalf("Tab went to %s", host.Focused())
	}
	typeText(host, "src")
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	cmd := typeText(host, "*.go")
	if len(s.Results()) != 0 {
		t.Fatal("results of the old scope are still there")
	}
	request, ok := searchRequest(s, cmd)
	if !ok || request.Query != "needle" || request.Options.Folder != "src" || request.Options.Files != "*.go" || request.Generation != s.Generation() {
		t.Fatalf("request %+v %t", request, ok)
	}
	s.ApplySearchResults(s.Generation(), nil, nil, 0)
	host.Layout()
	buf := surface.NewCellBuffer(80, 24)
	host.Paint(buf)
	if text := bufferText(buf); !strings.Contains(text, "Clear the folder and the file names") {
		t.Fatalf("no result does not name its reason:\n%s", text)
	}
	s.ScheduleSearch()
	s.ApplySearchResults(s.Generation(), groupedFixtureResults(), nil, 0)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	if host.Focused() != ListID {
		t.Fatalf("Tab went to %s, not to the results", host.Focused())
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if host.Focused() != QueryID {
		t.Fatalf("back from the results went to %s", host.Focused())
	}
}

func TestScopeReadsAPastedFolderPath(t *testing.T) {
	s, _ := searchHost(t)
	s.root = `C:\work\project`
	for value, want := range map[string]string{
		`C:\work\project\src\ui`: "src/ui", "c:/Work/Project/src/": "src", `C:\work\project`: "",
		"src": "src", `C:\work\project2\src`: `C:\work\project2\src`,
	} {
		s.SetScope(value, "")
		if got := s.Options().Folder; got != want {
			t.Errorf("%q is the folder %q, want %q", value, got, want)
		}
	}
	s.SetMode(ModeFiles)
	if got := s.Options(); got.Folder != "" || got.Files != "" || s.scopeOpen() {
		t.Fatalf("Go to File has a scope: %+v", got)
	}
}

// Replace sends the scope that found the matches.
func TestReplaceCarriesTheScope(t *testing.T) {
	s, _ := searchHost(t)
	s.SetMode(ModeReplace)
	s.SetScope("src", "*.go")
	s.SetQuery("needle")
	s.ScheduleSearch()
	s.ApplySearchResults(s.Generation(), groupedFixtureResults(), nil, 0)
	msg, ok := s.replaceAll()().(ReplaceMsg)
	if !ok || msg.Options.Folder != "src" || msg.Options.Files != "*.go" {
		t.Fatalf("%+v", msg)
	}
}

// A phone keeps its rows for the results. The filter chip opens the fields, and
// it stays lit while they limit the search.
func TestPhoneScopeOpensFromItsChip(t *testing.T) {
	s, host := phoneSearch(t, ModeFind, groupedFixtureResults(), nil)
	phoneScreen(host)
	if _, ok := host.ScreenRect(FolderID); ok || s.scopeToggle.Checked() {
		t.Fatal("the phone starts with the fields open")
	}
	tap := func() {
		t.Helper()
		r, ok := host.ScreenRect(ScopeID)
		if !ok || r.H != ui.PhoneTargetRows || r.X+r.W > phoneCols {
			t.Fatalf("the chip is at %+v", r)
		}
		host.Handle(tea.MouseClickMsg{X: r.X + r.W/2, Y: r.Y + 1, Button: tea.MouseLeft})
		phoneScreen(host)
	}
	tap()
	folder, ok := host.ScreenRect(FolderID)
	files, both := host.ScreenRect(FilesID)
	if !ok || !both || folder.H != ui.PhoneTargetRows || files.Y != folder.Y+folder.H {
		t.Fatalf("folder %+v, names %+v", folder, files)
	}
	host.Handle(tea.MouseClickMsg{X: folder.X + 6, Y: folder.Y + 1, Button: tea.MouseLeft})
	typeText(host, "src")
	tap()
	if _, ok := host.ScreenRect(FolderID); ok || !s.scopeToggle.Checked() || s.Options().Folder != "src" {
		t.Fatal("the closed fields do not show that they limit the search")
	}
	s.SetScope("", "")
	if s.scopeToggle.Checked() {
		t.Fatal("the chip is lit without a scope")
	}
}
