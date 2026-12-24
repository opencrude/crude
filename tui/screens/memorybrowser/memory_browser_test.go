package memorybrowser

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/memory"
	"crude/agent/prompthistory"
	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func testRecords() []memory.ScoredRecord {
	now := time.Now().UnixNano()
	return []memory.ScoredRecord{
		{
			ID: "mem-1", Revision: 1, Kind: memory.KindConvention, Title: "Validation gate",
			Content: "Run go test ./... and golangci-lint before handoff.",
			Pinned:  true, Importance: 80, UseCount: 4, Status: memory.StatusActive,
			Source: memory.SourceTool, Provenance: "session:s1 turn:3",
			AppliesWhen: "Before handing off a Go change", ScopePaths: []string{"tui/**"},
			Evidence:  []memory.Evidence{{SessionID: "s1", ToolCallID: "tool-test", Kind: memory.EvidenceValidation, Outcome: memory.OutcomeSucceeded, Summary: "Focused test succeeded"}},
			UpdatedAt: now, CreatedAt: now},
		{
			ID: "mem-2", Revision: 2, Kind: memory.KindLesson, Title: "moveWordLeft climbs blank lines",
			Content: "A swallowed continue parks the cursor on blank lines.",
			Status:  memory.StatusActive, Importance: 55, Source: memory.SourceAuto,
			UpdatedAt: now, CreatedAt: now},
	}
}

func TestPromptTableUsesSpaceLeftByShortProjects(t *testing.T) {
	const preview = "Show the rest of this saved prompt without wasting space on short projects."
	screen, host := browserHost(t, nil)
	request := commandMessage[SearchMsg](t, screen.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.activate", Payload: ModePrompts}))
	if !screen.ApplyPrompts(request, []prompthistory.Entry{
		{ID: "earlier", Text: "Previous prompt"},
		{ID: "latest", Text: preview, Project: `C:\projects\crude`},
	}, nil) {
		t.Fatal("the current prompt rows were not installed")
	}
	for _, width := range []int{120, 96, 120} {
		var header, latest, earlier string
		for line := range strings.SplitSeq(bufferText(paintHost(host, width, 16)), "\n") {
			switch {
			case strings.Contains(line, "Prompt") && strings.Contains(line, "Project"):
				header = line
			case strings.Contains(line, "Show the rest"):
				latest = line
			case strings.Contains(line, "Previous prompt"):
				earlier = line
			}
		}
		projectAt := strings.Index(header, "Project")
		if !strings.Contains(latest, preview) || projectAt < 0 ||
			strings.Index(latest, "crude") != projectAt || strings.Index(earlier, "Unknown") != projectAt {
			t.Fatalf("width %d wastes prompt space or misaligns the project column:\n%s\n%s\n%s", width, header, latest, earlier)
		}
	}
}

func browserHost(t *testing.T, records []memory.ScoredRecord) (*Screen, *ui.Host) {
	t.Helper()
	th := theme.DefaultDark()
	screen := New(th)
	request := screen.Open()().(SearchMsg)
	screen.ApplySearch(request, records, nil, nil)
	component := ui.NewComponentWidget(th, screen, 78, 20)
	screen.SetFocusHandler(component.Focus)
	screen.FocusList()
	host := component.Host()
	host.Resize(78, 20)
	host.Layout()
	return screen, host
}

func paintHost(host *ui.Host, w, h int) *surface.CellBuffer {
	host.Resize(w, h)
	host.Layout()
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	return buf
}

func bufferText(buf *surface.CellBuffer) string {
	var b strings.Builder
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			r := buf.Get(x, y).Char
			if r == 0 {
				r = ' '
			}
			b.WriteRune(r)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func commandMessage[T any](t *testing.T, result ui.EventResult) T {
	t.Helper()
	if result.Cmd == nil {
		t.Fatalf("result did not emit a command: %#v", result)
	}
	value := result.Cmd()
	message, ok := value.(T)
	if !ok {
		t.Fatalf("command message=%T (%#v)", value, value)
	}
	return message
}

func TestBrowserPaintShowsRecordsAndOpensTheEditor(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	text := bufferText(paintHost(host, 78, 20))
	for _, want := range []string{"Knowledge", "Episodes", "Validation gate", "moveWordLeft climbs blank lines", "Open", "Delete"} {
		if !strings.Contains(text, want) {
			t.Fatalf("paint missing %q:\n%s", want, text)
		}
	}
	request := commandMessage[DetailMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if request.Target != screen || request.ID != "mem-1" {
		t.Fatalf("detail intent = %#v", request)
	}
	host.MarkLayout()
	text = bufferText(paintHost(host, 78, 20))
	for _, want := range []string{"Title", "Validation gate", "Run go test ./...", "Save", "Ctrl+S"} {
		if !strings.Contains(text, want) {
			t.Fatalf("Enter must open the memory ready to edit; missing %q:\n%s", want, text)
		}
	}
	if host.Focused() != FormID {
		t.Fatalf("focus = %s; the editor must take focus", host.Focused())
	}
	detail := DetailData{Record: testRecords()[0].Record, Revisions: []memory.Revision{{Record: testRecords()[0].Record, Op: "remember"}}}
	screen.ApplyDetail(request, detail, nil)
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.menu"})
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.details"})
	host.MarkLayout()
	text = bufferText(paintHost(host, 78, 20))
	if !strings.Contains(text, "Knowledge · Validation gate") || !strings.Contains(text, "Revision: 1") {
		t.Fatalf("history and details missing:\n%s", text)
	}
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.back"})
	if screen.page != pageEdit {
		t.Fatalf("Back from details returned to %s, not the editor", screen.page)
	}
}

func TestBrowserEditInPlaceSavesWithTheOpenedRevision(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.MarkLayout()
	paintHost(host, 78, 20)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	for _, character := range " Also run vet." {
		host.Handle(tea.KeyPressMsg{Code: character, Text: string(character)})
	}
	mutation := commandMessage[MutationMsg](t, host.Handle(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}))
	if mutation.Kind != MutationCorrect || mutation.ID != "mem-1" || mutation.ExpectedRevision != 1 || !strings.HasSuffix(mutation.Replacement.Content, "Also run vet.") {
		t.Fatalf("Ctrl+S must save the typed text against the opened revision: %#v", mutation)
	}
	saved := mutation.Replacement
	saved.Revision = 2
	screen.ApplyMutation(mutation, saved, nil)
	if screen.page != pageEdit || screen.formModel.AnyDirty() || screen.draft.Revision != 2 {
		t.Fatalf("after saving, the editor stays open on revision 2: page=%s dirty=%v draft=%#v", screen.page, screen.formModel.AnyDirty(), screen.draft)
	}
	if !strings.Contains(screen.status.Text(), "revision 2") {
		t.Fatalf("status = %q", screen.status.Text())
	}
	if result := host.Handle(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}); result.Cmd != nil {
		t.Fatal("saving without changes made a new revision")
	}
}

func TestBrowserEscapeWarnsBeforeDiscardingAnEdit(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.MarkLayout()
	paintHost(host, 78, 20)
	host.Handle(tea.KeyPressMsg{Code: 'x', Text: "x"})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if screen.page != pageEdit || !strings.Contains(screen.status.Text(), "unsaved changes") {
		t.Fatalf("first Esc must keep the edit and warn: page=%s status=%q", screen.page, screen.status.Text())
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if screen.page != pageBrowse || screen.draft != nil {
		t.Fatalf("second Esc must discard and return to the list: page=%s", screen.page)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if screen.page != pageBrowse {
		t.Fatal("Esc on an unchanged memory must return at once")
	}
}

func TestBrowserSearchIsTypedAndRejectsOldResults(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	screen.FocusSearch()
	var first, latest SearchMsg
	for index, character := range "cursor" {
		latest = commandMessage[SearchMsg](t, host.Handle(tea.KeyPressMsg{Code: character, Text: string(character)}))
		if index == 0 {
			first = latest
		}
	}
	if latest.Target != screen || latest.Query != "cursor" || latest.Sequence <= first.Sequence || len(screen.records) != 2 {
		t.Fatalf("search intent = %#v; should not search synchronously", latest)
	}
	if screen.ApplySearch(first, nil, nil, nil) {
		t.Fatal("old query replaced retained rows")
	}
	if !screen.ApplySearch(latest, testRecords()[1:], nil, nil) {
		t.Fatal("current query rejected")
	}
	host.MarkLayout()
	host.Layout()
	text := bufferText(paintHost(host, 78, 20))
	if !strings.Contains(text, "moveWordLeft") {
		t.Fatalf("search should keep the lesson:\n%s", text)
	}
	if strings.Contains(text, "Validation gate") {
		t.Fatalf("search should hide the convention:\n%s", text)
	}
}

func TestBrowserDeleteFromTheListIsCancelFirstAndExact(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyDelete}); result.Cmd != nil {
		t.Fatal("Delete key removed a memory without confirmation")
	}
	host.MarkLayout()
	text := bufferText(paintHost(host, 78, 20))
	if screen.page != pageDelete || !strings.Contains(text, "permanently") || !strings.Contains(text, "cannot undo") {
		t.Fatalf("delete confirmation missing:\n%s", text)
	}
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Cmd != nil || screen.page != pageBrowse {
		t.Fatalf("default Enter must cancel back to the list: %#v page=%s", result, screen.page)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDelete})
	host.MarkLayout()
	paintHost(host, 78, 20)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	mutation := commandMessage[MutationMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if mutation.Target != screen || mutation.ID != "mem-1" || mutation.ExpectedRevision != 1 || mutation.Kind != MutationDelete {
		t.Fatalf("delete intent = %#v", mutation)
	}
	screen.ApplyMutation(mutation, memory.Record{}, memory.ErrRevisionConflict)
	if screen.page != pageDelete || screen.deletePreview == nil || screen.deletePreview.Record.Revision != 1 || !strings.Contains(screen.status.Text(), "changed after you opened it") {
		t.Fatalf("conflict lost the exact preview: page=%s status=%q", screen.page, screen.status.Text())
	}
	host.MarkLayout()
	paintHost(host, 78, 20)
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Cmd != nil || screen.page != pageBrowse {
		t.Fatal("a failed delete did not restore Cancel as the safe default")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDelete})
	host.MarkLayout()
	paintHost(host, 78, 20)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	mutation = commandMessage[MutationMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	screen.ApplyMutation(mutation, memory.Record{}, nil)
	if screen.page != pageBrowse || !strings.Contains(screen.status.Text(), "Deleted") {
		t.Fatalf("success must return to the list and say so: page=%s status=%q", screen.page, screen.status.Text())
	}
}

func TestBrowserDeleteFromTheEditorReturnsToIt(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.delete"})
	if screen.page != pageDelete {
		t.Fatalf("page = %s", screen.page)
	}
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.back"})
	if screen.page != pageEdit || screen.draft == nil {
		t.Fatalf("Cancel must return to the open editor: page=%s", screen.page)
	}
}

func TestBrowserNarrowDeleteCancelAndConfirmation(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	paintHost(host, 20, 11)
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.delete"})
	host.MarkLayout()
	host.Layout()
	host.Focus(ActionListID)
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Cmd != nil || screen.page != pageEdit {
		t.Fatal("narrow default confirmation must cancel")
	}
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.delete"})
	host.MarkLayout()
	host.Layout()
	host.Focus(ActionListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	mutation := commandMessage[MutationMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if mutation.ExpectedRevision != 1 || mutation.Kind != MutationDelete {
		t.Fatalf("narrow confirmation preview = %#v", mutation)
	}
}

func TestBrowserEmptyState(t *testing.T) {
	_, host := browserHost(t, nil)
	text := bufferText(paintHost(host, 78, 14))
	if !strings.Contains(text, "No saved knowledge yet") {
		t.Fatalf("empty state missing:\n%s", text)
	}
}

func TestBrowserErrorIsNotEmptyAndCloseReopenPreservesQuery(t *testing.T) {
	screen, host := browserHost(t, nil)
	screen.search.field.SetValue("retained query")
	old := screen.Refresh()().(SearchMsg)
	screen.ApplySearch(old, nil, nil, errors.New("database offline"))
	host.MarkLayout()
	text := bufferText(paintHost(host, 78, 14))
	if !strings.Contains(text, "Search failed") || !strings.Contains(text, "Retry") || strings.Contains(text, "No knowledge") {
		t.Fatalf("error is presented as empty:\n%s", text)
	}
	screen.Close()
	reopened := screen.Open()().(SearchMsg)
	if screen.Query() != "retained query" || reopened.Epoch == old.Epoch || screen.ApplySearch(old, testRecords(), nil, nil) {
		t.Fatal("close/reopen ownership or retained query failed")
	}
}

func TestBrowserFullDetailScrollAndCopy(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	request := commandMessage[DetailMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	record := testRecords()[0].Record
	detail := DetailData{Record: record, Revisions: []memory.Revision{{Record: record, Op: "remember"}}, Feedback: []memory.Feedback{{ID: record.ID, Revision: 1, Kind: memory.FeedbackUseful, Evidence: record.Evidence}}, Exposures: []memory.Exposure{{ID: record.ID, Revision: 1, Kind: "automatic", SessionID: "s2"}}}
	screen.ApplyDetail(request, detail, nil)
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.details"})
	host.MarkLayout()
	paintHost(host, 78, 14)
	host.Focus(DetailID)
	for _, want := range []string{"Run go test", "Applicability", "Before handing off", "tool-test", "session:s1 turn:3", "Immutable revision history", "useful", "not usefulness"} {
		if !strings.Contains(screen.reader.area.Value(), want) {
			t.Fatalf("complete detail missing %q", want)
		}
	}
	initial := screen.reader.area.ScrollOffset()
	host.Handle(tea.KeyPressMsg{Code: tea.KeyPgDown})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if screen.reader.area.ScrollOffset() <= initial {
		t.Fatal("detail does not scroll")
	}
	offset := screen.reader.area.ScrollOffset()
	host.MarkLayout()
	paintHost(host, 78, 14)
	if screen.reader.area.ScrollOffset() != offset {
		t.Fatal("repaint reset detail scroll")
	}
	var copied string
	screen.SetClipboardCopy(func(text string) tea.Cmd { return func() tea.Msg { copied = text; return nil } })
	result := screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.copy"})
	result.Cmd()
	if copied != screen.reader.area.Value() {
		t.Fatal("copy truncated the detail")
	}
	before := screen.reader.area.Value()
	host.Handle(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if screen.reader.area.Value() != before {
		t.Fatal("read-only detail was edited")
	}
}

func TestBrowserCorrectionConflictKeepsDraftEvidenceAndRevision(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	request := commandMessage[DetailMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	screen.formModel.SetValue("content", ui.StringValue("User correction must survive a late extraction"))
	screen.formModel.SetValue("applies_when", ui.StringValue("Only for focused tests"))
	newer := testRecords()[0].Record
	newer.Revision, newer.Content = 2, "Agent update"
	screen.ApplyDetail(request, DetailData{Record: newer}, nil)
	mutation := commandMessage[MutationMsg](t, screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.save"}))
	if mutation.ExpectedRevision != 1 {
		t.Fatalf("a late detail replaced the revision of the user's edit: %#v", mutation)
	}
	screen.ApplyMutation(mutation, memory.Record{}, memory.ErrRevisionConflict)
	draft, ok := screen.Draft()
	if !ok || draft.Content != mutation.Replacement.Content || draft.AppliesWhen != mutation.Replacement.AppliesWhen || draft.Revision != 1 || len(draft.Evidence) != 1 || draft.Evidence[0].ToolCallID != "tool-test" {
		t.Fatalf("conflict changed correction draft: %#v", draft)
	}
	if screen.page != pageEdit || screen.MutationError() == nil || !strings.Contains(screen.status.Text(), "Your text is kept") {
		t.Fatal("conflict closed the edit or did not explain it")
	}
}

func TestBrowserUntouchedEditorFollowsANewerRevision(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	request := commandMessage[DetailMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	newer := testRecords()[0].Record
	newer.Revision, newer.Content = 3, "Agent update"
	screen.ApplyDetail(request, DetailData{Record: newer}, nil)
	if screen.formModel.Field("content").Value.String() != "Agent update" || screen.draft.Revision != 3 || screen.formModel.AnyDirty() {
		t.Fatal("an unchanged editor must show the current revision")
	}
}

func TestBrowserEpisodesOpenReadOnlyAndCanBeDeleted(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	request := commandMessage[SearchMsg](t, screen.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.activate", Payload: ModeEpisodes}))
	if request.Mode != ModeEpisodes {
		t.Fatalf("mode = %#v", request)
	}
	episode := memory.Episode{ID: "ep1", SessionID: "s1", Method: "go test", Outcome: memory.OutcomeFailed, Situation: "Investigate failure", Conditions: "narrow terminal"}
	screen.ApplySearch(request, nil, []memory.Episode{episode}, nil)
	host.MarkLayout()
	host.Layout()
	host.Focus(ListID)
	detail := commandMessage[DetailMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	screen.ApplyDetail(detail, DetailData{Episode: episode}, nil)
	if !strings.Contains(screen.reader.area.Value(), "failed") || !strings.Contains(screen.reader.area.Value(), "not verified general knowledge") {
		t.Fatal("episode outcome/source distinction missing")
	}
	for _, action := range []string{"pin", "save"} {
		result := screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser." + action})
		if result.Cmd != nil || screen.draft != nil {
			t.Fatalf("episode accepted %s", action)
		}
	}
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.delete"})
	mutation := commandMessage[MutationMsg](t, screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.confirm-delete"}))
	if mutation.Kind != MutationDeleteEpisode || mutation.ID != "ep1" {
		t.Fatalf("episode delete intent = %#v", mutation)
	}
}

func TestBrowserDetailAndMutationCloseReopenRejectStaleResults(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	detail := commandMessage[DetailMsg](t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}))
	screen.formModel.SetValue("content", ui.StringValue("Retained user draft"))
	screen.formModel.SetValue("paths", ui.StringValue(""))
	mutation := commandMessage[MutationMsg](t, screen.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.save"}))
	if mutation.Replacement.ScopePaths == nil || len(mutation.Replacement.ScopePaths) != 0 {
		t.Fatal("empty scope became omitted instead of a deliberate clear")
	}
	screen.Close()
	screen.Open()
	if screen.ApplyDetail(detail, DetailData{Record: testRecords()[1].Record}, nil) || screen.ApplyMutation(mutation, testRecords()[1].Record, nil) {
		t.Fatal("stale completion replaced reopened draft")
	}
	draft, ok := screen.Draft()
	if !ok || draft.Content != "Retained user draft" || screen.formModel.Field("content").ReadOnly {
		t.Fatal("hide/reopen lost or froze the draft")
	}
}

func TestBrowserPaintDoesNotEscapeNestedBounds(t *testing.T) {
	for _, width := range []int{1, 8, 24, 80} {
		for _, height := range []int{1, 6, 12} {
			screen, _ := browserHost(t, testRecords())
			for _, page := range []string{pageBrowse, pageBrowseActions, pageDetail, pageEdit, pageDelete, pageMenu} {
				if page == pageDetail {
					screen.detail = DetailData{Record: testRecords()[0].Record}
					screen.setReader(detailText(screen.detail))
				}
				if page == pageEdit {
					screen.loadEditor(screen.detail.Record)
				}
				if page == pageDelete {
					screen.beginDelete()
				}
				screen.showPage(page)
				screen.Layout(ui.LayoutContext{}, ui.Rect{X: 3, Y: 2, W: width, H: height})
				buffer := surface.NewCellBuffer(width+6, height+4)
				buffer.Fill(cell.NewCell('~', cell.NoColor, cell.NoColor, 0))
				screen.Paint(buffer, 0, 0, ui.PaintContext{})
				for _, child := range screen.Children() {
					child.Paint(buffer, 3, 2, ui.PaintContext{})
				}
				for row := 0; row < buffer.Height(); row++ {
					for column := 0; column < buffer.Width(); column++ {
						if column >= 3 && column < width+3 && row >= 2 && row < height+2 {
							continue
						}
						if buffer.Get(column, row).Char != '~' {
							t.Fatalf("%s at %dx%d paints outside slot at %d,%d", page, width, height, column, row)
						}
					}
				}
			}
		}
	}
}

func TestBrowserDockHeaderAndSharedActions(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	screen.SetDockHeaderInset(9)
	paintHost(host, 100, 18)
	if got := screen.tabs.Bounds(); got.W != 91 || got.H != ui.StripHeight {
		t.Fatalf("tab strip = %#v", got)
	}
	if search, actions := screen.search.Bounds(), screen.actions.Bounds(); search.Y != ui.StripHeight || actions.Y != search.Y || actions.X < search.X+search.W+2 || actions.X+actions.W > 100 {
		t.Fatalf("search=%#v actions=%#v", search, actions)
	}
	if got := screen.list.Bounds(); got.W < 90 || got.Y <= screen.search.Bounds().Y {
		t.Fatalf("browse body lost width or overlaps search: %#v", got)
	}
	buf := paintHost(host, 100, 18)
	if row := screen.list.Bounds(); buf.Get(0, row.Y).Char == ' ' || buf.Get(0, row.Y+1).Char != 'm' {
		t.Fatal("knowledge rows have a blank column before the title")
	}
	// A row says what a person needs. Revisions and evidence are inside.
	text := bufferText(buf)
	for _, internal := range []string{" r1", "evidence", "active", "Hide", "Retry"} {
		if strings.Contains(text, internal) {
			t.Fatalf("the list shows %q:\n%s", internal, text)
		}
	}
	if !strings.Contains(text, "Pinned") {
		t.Fatalf("the pinned memory has no mark:\n%s", text)
	}
	for x := 91; x < 100; x++ {
		if got := buf.Get(x, 0).Char; got != 0 && got != ' ' {
			t.Fatalf("reserved top row painted at %d: %q", x, got)
		}
	}
	if got := buf.Get(99, 1).Char; got == 0 || got == ' ' {
		t.Fatalf("full-width tab baseline missing at right edge: %q", got)
	}
	screen.Layout(ui.LayoutContext{}, ui.Rect{W: 22, H: 12})
	if !screen.browseOverflow || screen.browseMore.Bounds().Y != screen.search.Bounds().Y {
		t.Fatalf("narrow browse lost aligned search and More: search=%#v actions=%#v", screen.search.Bounds(), screen.browseMore.Bounds())
	}
	screen.showPage(pageDetail)
	screen.Layout(ui.LayoutContext{}, ui.Rect{W: 80, H: 12})
	if got := screen.title.Bounds().W; got != 71 {
		t.Fatalf("detail title width = %d", got)
	}
	screen.showPage(pageBrowse)
	host.MarkLayout()
	paintHost(host, 100, 18)
	result := host.Handle(tea.MouseClickMsg{X: screen.actions.Bounds().X + 3, Y: screen.actions.Bounds().Y, Button: tea.MouseLeft})
	request := commandMessage[DetailMsg](t, result)
	if request.ID != testRecords()[0].ID || screen.page != pageEdit {
		t.Fatalf("shared action click did not open the selected record: %#v", request)
	}
}

func TestBrowserNormalNarrowGeometryAndTheme(t *testing.T) {
	for _, width := range []int{0, 1, 8, 24, 40, 80, 120} {
		for _, height := range []int{0, 1, 6, 11, 20} {
			t.Run(fmt.Sprintf("%dx%d", width, height), func(t *testing.T) {
				screen, host := browserHost(t, testRecords())
				for _, page := range []string{pageBrowse, pageBrowseActions, pageDetail, pageEdit, pageDelete, pageMenu} {
					if page == pageDetail {
						screen.detail = DetailData{Record: testRecords()[0].Record}
						screen.setReader(detailText(screen.detail))
					}
					if page == pageEdit {
						screen.loadEditor(screen.detail.Record)
					}
					if page == pageDelete {
						screen.beginDelete()
					}
					screen.showPage(page)
					screen.Layout(ui.LayoutContext{}, ui.Rect{X: 3, Y: 2, W: width, H: height})
					for _, child := range screen.Children() {
						bounds := child.Bounds()
						if bounds.X < 0 || bounds.Y < 0 || bounds.W < 0 || bounds.H < 0 || bounds.X+bounds.W > width || bounds.Y+bounds.H > height {
							t.Fatalf("%s %s bounds=%#v exceed %dx%d", page, child.ID(), bounds, width, height)
						}
					}
					if width > 0 && height > 0 {
						host.MarkLayout()
						paintHost(host, width, height)
					}
				}
				screen.SetTheme(theme.DefaultLight())
				if screen.draft == nil || len(screen.records) != 2 {
					t.Fatal("theme reset retained state")
				}
			})
		}
	}
}

func TestBrowserNarrowSearchMoreRetainsActionsAndQuery(t *testing.T) {
	screen, host := browserHost(t, testRecords())
	screen.search.field.SetValue("retained")
	host.MarkLayout()
	paintHost(host, 30, 16)
	if !screen.browseOverflow || screen.browseMore.Bounds().Y != screen.search.Bounds().Y {
		t.Fatal("narrow browse must align search and More")
	}
	button := screen.browseMore.Bounds()
	host.Handle(tea.MouseClickMsg{X: button.X + 3, Y: button.Y, Button: tea.MouseLeft})
	if screen.page != pageBrowseActions || host.Focused() != ActionListID {
		t.Fatal("More did not open the accessible actions list")
	}
	for _, action := range []string{"memorybrowser.inspect", "memorybrowser.delete", "memorybrowser.all", "memorybrowser.back"} {
		found := false
		for _, item := range screen.actionList.Items() {
			found = found || item.ID == action
		}
		if !found {
			t.Fatalf("narrow More lost %s", action)
		}
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if screen.page != pageBrowse || screen.Query() != "retained" || host.Focused() != SearchID {
		t.Fatal("closing More lost browse query or focus")
	}
	host.MarkLayout()
	paintHost(host, 30, 16)
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	if host.Focused() != BrowseMoreID {
		t.Fatal("list Tab did not focus the aligned More control")
	}
}

// A memory's text uses the panel width instead of the 60-column settings
// measure, and evidence spends no rows on identities that were not recorded.
func TestBrowserEditorUsesPanelWidthAndCompactEvidence(t *testing.T) {
	records := testRecords()
	records[0].Content = strings.TrimSpace(strings.Repeat("alpha ", 30))
	records[0].Evidence = []memory.Evidence{{SessionID: "s1", Kind: memory.EvidenceUser, Outcome: memory.OutcomeUnmeasured, Summary: "Owner said so"}}
	_, host := browserHost(t, records)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.MarkLayout()
	text := bufferText(paintHost(host, 150, 30))
	widest := 0
	for line := range strings.SplitSeq(text, "\n") {
		widest = max(widest, strings.Count(line, "alpha"))
	}
	if widest < 15 {
		t.Fatalf("content wraps at the narrow settings measure (%d words on its widest row):\n%s", widest, text)
	}
	for _, unwanted := range []string{"Message:", "Tool call:", "Not recorded", "(one per line)"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("editor still spends space on %q:\n%s", unwanted, text)
		}
	}
	if !strings.Contains(text, "1. user statement · unmeasured · session s1") || !strings.Contains(text, "Owner said so") {
		t.Fatalf("evidence lost its facts:\n%s", text)
	}
}

func TestMemorySelectionHeaderTogglesOnlyResults(t *testing.T) {
	s, host := browserHost(t, testRecords())
	paint := func() string { return bufferText(paintHost(host, 68, 16)) }
	click := func(label string) {
		t.Helper()
		text := paint()
		for y, line := range strings.Split(text, "\n") {
			if x := strings.Index(line, label); x >= 0 {
				host.Handle(tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
				host.Handle(tea.MouseReleaseMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
				return
			}
		}
		t.Fatalf("no %q in:\n%s", label, text)
	}
	if text := paint(); strings.Contains(text, "[ ]") || strings.Contains(text, "0 selected") {
		t.Fatal(text)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeySpace})
	click("[-] 1 selected")
	if text := paint(); !strings.Contains(text, "[+] 2 selected") || strings.Count(text, "[x]") != 2 || !strings.Contains(text, "Delete 2") {
		t.Fatal(text)
	}
	click("[x]")
	if s.page != pageBrowse || s.marks().Count() != 1 {
		t.Fatal("check opened the row or cleared the group")
	}
	click("[-] 1 selected")
	click("[+] 2 selected")
	if text := paint(); strings.Contains(text, "[ ]") || strings.Contains(text, "[x]") || strings.Contains(text, "Delete 2") {
		t.Fatal(text)
	}
}

func TestCheckedRowsShareOneReview(t *testing.T) {
	for _, mode := range []string{ModeKnowledge, ModeEpisodes, ModePrompts} {
		t.Run(mode, func(t *testing.T) {
			s, host := browserHost(t, testRecords())
			labels := []string{"Validation gate", "moveWordLeft"}
			if mode != ModeKnowledge {
				req := commandMessage[SearchMsg](t, s.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.activate", Payload: mode}))
				labels = []string{"alpha", "bravo"}
				if mode == ModeEpisodes {
					s.ApplySearch(req, nil, []memory.Episode{{ID: "a", Method: "alpha"}, {ID: "b", Method: "bravo"}}, nil)
				} else {
					s.ApplyPrompts(req, []prompthistory.Entry{{ID: "a", Text: "alpha"}, {ID: "b", Text: "bravo"}}, nil)
				}
			}
			paintHost(host, 68, 16)
			s.FocusList()
			host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
			if text := bufferText(paintHost(host, 68, 16)); strings.Count(text, "[x]") < 2 {
				t.Fatalf("rows not checked:\n%s", text)
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyDelete})
			host.MarkLayout()
			text := bufferText(paintHost(host, 68, 18))
			if !strings.Contains(text, labels[0]) || !strings.Contains(text, labels[1]) || s.page != pageDelete {
				t.Fatalf("review:\n%s", text)
			}
			if r := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); r.Cmd != nil || s.page != pageBrowse {
				t.Fatal("default action did not cancel")
			}
		})
	}
}

func TestIndividualReviewSkipsWithoutRetargeting(t *testing.T) {
	s, host := browserHost(t, testRecords())
	host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDelete})
	act := func(action string) ui.EventResult {
		return s.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser." + action})
	}
	act("review")
	if r := act("skip"); r.Cmd != nil {
		t.Fatal("skip executed work before the last item")
	}
	if text := bufferText(paintHost(host, 60, 14)); !strings.Contains(text, "2 of 2") || !strings.Contains(text, "moveWordLeft") {
		t.Fatal(text)
	}
	msg := commandMessage[MutationMsg](t, act("confirm-delete"))
	if len(msg.Targets) != 1 || msg.ID != "mem-2" || msg.Targets[0].Revision != 2 {
		t.Fatalf("wrong targets: %+v", msg)
	}
}

func TestMemoryMenuAndScrollbarHaveSeparateTargets(t *testing.T) {
	records := testRecords()
	for i := range 24 {
		r := records[0]
		r.ID = string(rune('a' + i))
		records = append(records, r)
	}
	for _, width := range []int{32, 96} {
		screen, host := browserHost(t, records)
		buf := paintHost(host, width, 14)
		list, ok := host.ScreenRect(ListID)
		if !ok {
			t.Fatal("missing list")
		}
		bar, ok := host.ScreenRect(ScrollbarID)
		if !ok || bar.Empty() {
			t.Fatal("missing scrollbar")
		}
		x := list.X + list.W - 1
		if width == 96 {
			if buf.Get(x-1, list.Y).Char == '…' || host.HitTest(x, list.Y) != ListID {
				t.Fatal("desktop lost the row edge")
			}
			continue
		}
		for x >= list.X && buf.Get(x, list.Y).Char != '…' {
			x--
		}
		if x < list.X {
			t.Fatal("focused menu missing")
		}
		if host.HitTest(x, list.Y) != ListID || host.HitTest(bar.X, bar.Y) != ScrollbarID {
			t.Fatalf("width %d: menu at %d belongs to %s, bar %v", width, x, host.HitTest(x, list.Y), bar)
		}
		got := host.Handle(tea.MouseClickMsg{X: x, Y: list.Y, Button: tea.MouseLeft})
		release := host.Handle(tea.MouseReleaseMsg{X: x, Y: list.Y, Button: tea.MouseLeft})
		if got.Cmd == nil {
			got = release
		}
		menu := commandMessage[RowMenuMsg](t, got)
		if menu.ID != "mem-1" || screen.list.list.Scroll().Offset() != 0 {
			t.Fatal("menu scrolled or changed target")
		}
	}
}
