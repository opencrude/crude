package viewmodel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/editor"
	"crude/tui/perf"
	"crude/tui/rendering"
	"crude/tui/screens/confirmation"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace"
	"crude/workspace/agentstate"
)

func paneOwnershipSessions(t *testing.T) (*App, *workspace.Session, *workspace.Session, window.GroupID, window.GroupID) {
	t.Helper()
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.Tree.Visible = false
	_, _ = app.Update(tea.WindowSizeMsg{Width: 180, Height: 45})
	first := workspace.NewSession("ownership-first", t.TempDir(), nil, nil)
	second := workspace.NewSession("ownership-second", t.TempDir(), nil, nil)
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"first": first, "second": second}
	app.AddOrchestrator("first")
	left := app.Win.ActiveGroup()
	app.AddOrchestrator("second")
	right := app.Win.SplitGroup(left, ui.Horizontal, false)
	app.Win.MoveTabToGroup(app.Win.TabByTitle(app.agentTabTitle("second")).ID, right, 0)
	app.focusMainGroup(right)
	_ = app.View()
	return app, first, second, left, right
}

func TestMainPaneOwnershipSessionDraftsPointerAndKeyboard(t *testing.T) {
	app, first, second, left, right := paneOwnershipSessions(t)
	paneJourneyKey(app, '[', tea.ModAlt)
	ref, err := first.RefStore.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "first attachment only"})
	if err != nil {
		t.Fatal(err)
	}
	app.composer.input.InsertReference(ref)
	_, _ = app.Update(tea.PasteMsg{Content: " FIRST_DRAFT_MARKER"})
	text := app.composer.input.Value()
	// Caret and selection sit in the prose after the chip; the chip itself
	// is one unit that a caret or selection edge cannot enter.
	chipEnd := len([]rune(ref.DisplayName()))
	app.composer.input.SetCursorFlat(chipEnd + 3)
	app.composer.input.SetSelection(chipEnd+1, chipEnd+3)
	paneJourneyKey(app, ']', tea.ModAlt)
	if app.ActiveSession != second || app.composer.input.Value() != "" {
		t.Fatal("second pane inherited first draft")
	}
	_, _ = app.Update(tea.PasteMsg{Content: "SECOND_DRAFT_MARKER"})
	app.forceFrame()
	_ = app.View()
	firstPaint := paneJourneyText(app, app.panes.layout.groups[left].input)
	if !strings.Contains(firstPaint, "FIRST_DRAFT_MARKER") || strings.Contains(firstPaint, "SECOND_DRAFT_MARKER") {
		t.Fatalf("inactive first composer paints wrong owner's draft: %q", firstPaint)
	}
	// Click transcript, not the text control: focus must not reposition its caret.
	r := app.panes.layout.groups[left].chat
	_, _ = app.Update(tea.MouseClickMsg{X: r.X + 2, Y: r.Y + 1, Button: tea.MouseLeft})
	_, _ = app.Update(tea.MouseReleaseMsg{X: r.X + 2, Y: r.Y + 1, Button: tea.MouseLeft})
	app.forceFrame()
	_ = app.View()
	a, b := app.composer.input.InputSelectionRange()
	if app.ActiveSession != first || app.Win.ActiveGroup() != left || app.composer.input.Value() != text || app.composer.input.CursorFlat() != chipEnd+3 || a != chipEnd+1 || b != chipEnd+3 || !slices.Equal(app.composer.input.ReferencedIDs(), []string{ref.ID}) {
		t.Fatalf("pointer activation lost exact first draft: text=%q cursor=%d selection=%d:%d refs=%v", app.composer.input.Value(), app.composer.input.CursorFlat(), a, b, app.composer.input.ReferencedIDs())
	}
	app.composer.input.ClearInputSelection()
	paneJourneyKey(app, 'z', tea.ModCtrl)
	if app.composer.input.Value() != ref.DisplayName() {
		t.Fatalf("retained undo lost: %q", app.composer.input.Value())
	}
	paneJourneyKey(app, ']', tea.ModAlt)
	if app.Win.ActiveGroup() != right || app.ActiveSession != second || app.composer.input.Value() != "SECOND_DRAFT_MARKER" || len(app.composer.input.ReferencedIDs()) != 0 {
		t.Fatal("second draft/ref ownership changed")
	}
}

func TestMainPaneOwnershipCompletedChildKeepsSingleFamilyChrome(t *testing.T) {
	app, first, _, left, right := paneOwnershipSessions(t)
	app.switchToAgentView("first")
	app.composer.input.SetInput("ROOT_DRAFT_MARKER")
	child := app.ws.AgentMgr().AddSubAgent("completed-child", "first", "Completed", "model", "crafter", agentstate.New("completed-child", nil, nil))
	child.State.Completed = true
	app.AgentView.SetHidden(child.ID, false) // opened for review
	app.syncAgentWindowTabs()
	app.Win.MoveTabToGroup(app.Win.TabByTitle(app.agentTabTitle(child.ID)).ID, right, 0)
	app.focusMainGroup(right)
	projection := app.activeSessionProjection()
	projection.deck.Open(ui.PanelEntry{ID: "ownership-panel", Title: "Retained", Content: ui.NewButton("ownership-button", "RETAINED_DECK_MARKER", "noop"), PreferredHeight: 5})
	for range 3 {
		app.forceFrame()
		_ = app.View()
		if app.ActiveSession != first || app.AgentView.ActiveID() != child.ID || app.Win.ActiveGroup() != right {
			t.Fatal("paint changed active family/member")
		}
		if app.panes.layout.groups[left].input.Empty() || !app.panes.layout.groups[right].input.Empty() {
			t.Fatal("completed child displaced the unfinished root composer")
		}
		count := 0
		for _, g := range app.panes.layout.groups {
			if !g.deck.Empty() {
				count++
			}
		}
		if count != 1 || !strings.Contains(paneJourneyText(app, app.panes.layout.groups[left].input), "ROOT_DRAFT_MARKER") {
			t.Fatal("family deck/composer is absent or duplicated")
		}
	}
}

func TestMainPaneOwnershipMinimizeMoveRestoresScroll(t *testing.T) {
	app, _, _, left, right := paneOwnershipSessions(t)
	for _, msg := range seedBudgetSession(80, 0) {
		app.appendAgentMessage("first", msg)
	}
	app.focusMainGroup(left)
	app.forceFrame()
	_ = app.View()
	v := app.panes.layout.groups[left].view
	v.chat.ScrollModel().SetAutoScroll(false)
	v.chat.ScrollModel().ScrollTo(17)
	app.forceFrame()
	_ = app.View()
	tab := app.Win.TabByTitle(app.agentTabTitle("first")).ID
	app.Win.MoveTabToGroup(tab, right, 0)
	app.focusMainGroup(right)
	app.forceFrame()
	_ = app.View()
	before := paneJourneyText(app, app.panes.layout.groups[right].chat)
	// Width-only virtualized offscreen heights can refine the thumb without
	// moving the transcript. Compare content and exact offset, not thumb size.
	withoutTrack := func(text string) string { return strings.ReplaceAll(text, "┃", "│") }
	wantOffset := v.chat.ScrollModel().Offset()
	app.minimizeAgent("first")
	app.handleTabSwitch()
	app.forceFrame()
	_ = app.View()
	app.restoreAgent("first")
	app.forceFrame()
	_ = app.View()
	restored := app.panes.layout.groups[app.Win.ActiveGroup()].view
	if restored != v || restored.chat.ScrollModel().Offset() != wantOffset || withoutTrack(paneJourneyText(app, app.panes.layout.groups[app.Win.ActiveGroup()].chat)) != withoutTrack(before) {
		t.Fatalf("move/minimize/restore lost scroll or transcript: same=%v offset=%d want=%d", restored == v, restored.chat.ScrollModel().Offset(), wantOffset)
	}
}

func TestMainPaneOwnershipVisibleBackgroundPermissionKeepsEditor(t *testing.T) {
	app, alpha, beta, channels := newBackendPromptFamilyApp(t)
	app.Tree.Visible = false
	paneJourneySize(app, 180, 45)
	app.switchToAgentView(alpha)
	app.composer.input.SetInput("PERMISSION_DRAFT_MARKER")
	left := app.Win.ActiveGroup()
	paths := openEditorTabs(t, app, "permission-editor.go")
	doc := app.Win.TabByTitle(app.editorTabTitle(paths[0])).ID
	right := app.Win.SplitGroup(left, ui.Horizontal, false)
	app.Win.MoveTabToGroup(doc, right, 0)
	app.Win.SwitchTo(app.Win.IndexOf(app.Win.TabByTitle(app.agentTabTitle(alpha)).ID))
	app.focusMainGroup(right)
	_ = app.View()
	_, _ = app.Update(AgentMsg{AgentID: "child-a", Type: "blocking", Data: map[string]string{"block_id": "background-exact", "tool": "apply_patch", "question": "Allow background exact owner?"}})
	app.forceFrame()
	_ = app.View()
	if app.Win.ActiveTab().ID != doc || app.focusTarget() != FocusEditor || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) || app.panes.layout.groups[left].deck.Empty() || app.composer.input.Value() != "PERMISSION_DRAFT_MARKER" {
		t.Fatalf("background request: active=%v doc=%v focus=%v modal=%v deck=%v draft=%q family=%v", app.Win.ActiveTab().ID, doc, app.focusTarget(), app.overlayHost.IsOpen(ui.OverlayAgentPrompt), app.panes.layout.groups[left].deck, app.composer.input.Value(), app.Win.GroupActiveTab(left))
	}
	r := app.panes.layout.groups[left].chat
	_, _ = app.Update(tea.MouseClickMsg{X: r.X + 2, Y: r.Y + 1, Button: tea.MouseLeft})
	_, _ = app.Update(tea.MouseReleaseMsg{X: r.X + 2, Y: r.Y + 1, Button: tea.MouseLeft})
	app.forceFrame()
	_ = app.View()
	if app.panes.layout.groups[left].view.chat.HasActiveSelection() {
		t.Fatal("plain transcript click created a retained selection")
	}
	// Agent prompts are no longer global modals. Deliberately focusing the
	// transcript must not leave a hidden approval shortcut armed.
	_, cmd := app.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	runAppCommand(t, app, cmd)
	if len(channels["child-a"]) != 0 {
		t.Fatal("transcript focus left the permission shortcut armed")
	}
	draftBeforeDecision := app.composer.input.Value()
	projection := app.activeSessionDeck()
	actions, ok := projection.deckHost.ScreenRect(confirmation.ActionsID)
	if !ok || actions.Empty() {
		t.Fatal("exact background decision is not mounted")
	}
	y := app.sessions.deckRect.Y + actions.Y + actions.H - 1
	before, _, found := strings.Cut(rowText(app, y), "Allow")
	if !found {
		t.Fatalf("no Allow on the row of the decision: %q", rowText(app, y))
	}
	x := rendering.VisibleWidth(before)
	_, cmd = app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	select {
	case response := <-channels["child-a"]:
		if response.RequestID != "background-exact" || response.Value != "allow" {
			t.Fatalf("wrong response %+v", response)
		}
	default:
		t.Fatal("decision did not reach exact background child")
	}
	for _, owner := range []string{alpha, beta, "child-b", "nested"} {
		if len(channels[owner]) != 0 {
			t.Fatalf("decision leaked to %s", owner)
		}
	}
	if app.composer.input.Value() != draftBeforeDecision || !strings.Contains(app.composer.input.Value(), "PERMISSION_DRAFT_MARKER") {
		t.Fatal("permission consumed draft")
	}
}

// Execute native batches but retain product results for assertions before Update.
func paneOwnershipResult(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected returned command")
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, child := range batch {
			if child != nil {
				result := paneOwnershipResult(t, child)
				if result != nil {
					return result
				}
			}
		}
	}
	return msg
}

func TestMainPaneOwnershipEmptyPickerKeyboardAsyncAndCancel(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 160, 40)
	openEditorTabs(t, app, "existing.go")
	target := paneJourneyEmptySplit(t, app, ui.Horizontal)
	_, _ = app.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if app.FilePicker == nil || !app.FilePicker.IsOpen() {
		t.Fatal("empty-pane O did not open real picker")
	}
	// Settle real directory I/O without reopening/replacing the picker owner.
	runAppCommand(t, app, app.beginDirectoryAsyncLoad(app.FilePicker, app.ws.RootPath()))
	app.forceFrame()
	_ = app.View()
	app.FilePicker.FocusTree()
	for steps := 0; app.FilePicker.FocusedPath() != filepath.Join(app.ws.RootPath(), "main.go"); steps++ {
		if steps > 8 {
			t.Fatal("real picker did not expose main.go")
		}
		_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	selected := paneOwnershipResult(t, cmd)
	if _, ok := selected.(filepickerscreen.SelectMsg); !ok {
		t.Fatalf("picker returned %T", selected)
	}
	_, cmd = app.Update(selected)
	prepared := paneOwnershipResult(t, cmd)
	if _, ok := prepared.(paneFilesOpenedMsg); !ok {
		t.Fatalf("selection returned %T instead of off-UI pane preparation", prepared)
	}
	if app.EditorState.Tabs[filepath.Join(app.ws.RootPath(), "main.go")] != nil {
		t.Fatal("picker read/installed file on Update")
	}
	_, _ = app.Update(prepared)
	app.forceFrame()
	_ = app.View()
	if app.Win.ActiveGroup() != target || app.Win.ActiveTab().Group != target || app.EditorState.Editor.Value() != "package main\n" || len(app.composer.input.ReferencedIDs()) != 0 {
		t.Fatal("picker did not open exact pane, or attached instead")
	}
	// Replay the old real picker selection after close: no attachment/tab effect.
	count := app.Win.TabCount()
	_, cmd = app.Update(selected)
	if cmd != nil || app.Win.TabCount() != count || len(app.composer.input.ReferencedIDs()) != 0 {
		t.Fatal("stale picker selection became an attachment")
	}
}

func paneOwnershipDense(tb testing.TB) *App {
	tb.Helper()
	app := newFullTestApp(tb)
	wsOf(app).Logger = stubLogger{}
	restrictSyntheticFixture(tb, app, tb.TempDir())
	app.width, app.height = 200, 50
	app.Tree.Visible = false
	for _, id := range []string{"dense-first", "dense-second"} {
		app.AddOrchestrator(id)
		for _, msg := range seedBudgetSession(300, 0) {
			app.appendAgentMessage(id, msg)
		}
	}
	left := app.Win.ActiveGroup()
	right := app.Win.SplitGroup(left, ui.Horizontal, false)
	app.Win.MoveTabToGroup(app.Win.TabByTitle(app.agentTabTitle("dense-second")).ID, right, 0)
	app.focusMainGroup(right)
	app.editor.buffers = editor.NewBufferManager()
	path := filepath.Join(tb.TempDir(), "dense-editor.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("editor dense retained line\n", 300)), 0600); err != nil {
		tb.Fatal(err)
	}
	if _, err := app.openEditorTab(path); err != nil {
		tb.Fatal(err)
	}
	app.Win.SwitchTo(app.Win.IndexOf(app.Win.TabByTitle(app.agentTabTitle("dense-first")).ID))
	app.focusMainGroup(right)
	app.forceFrame()
	_ = app.View()
	settleHistory(tb, app)
	return app
}

func TestMainPaneOwnershipDenseIdlePreviewAndDividerWork(t *testing.T) {
	perf.EnableProbe()
	t.Cleanup(perf.DisableProbe)
	app := paneOwnershipDense(t)
	left := app.Win.GroupIDs()[0]
	v := app.panes.layout.groups[left].view
	renderer := app.subPaneProjections.Existing("dense-first").renderer
	generation := renderer.ExportMessageRowsSnapshot(v.reflowInnerW).Generation
	base := perf.Snapshot()
	for range 5 {
		_, _ = app.Update(TickMsg(time.Now()))
		app.forceFrame()
		_ = app.View()
	}
	if renderer.ExportMessageRowsSnapshot(v.reflowInnerW).Generation != generation {
		t.Fatal("idle changed retained message generation")
	}
	root := app.Win.PaneRoot()
	r, ok := app.rootHost.ScreenRect(app.panes.layout.dividers[root.ID].ID())
	if !ok {
		t.Fatal("divider not mounted")
	}
	_, _ = app.Update(tea.MouseClickMsg{X: r.X, Y: r.Y + 3, Button: tea.MouseLeft})
	for i := range 12 {
		_, _ = app.Update(tea.MouseMotionMsg{X: r.X + i, Y: r.Y + 3, Button: tea.MouseLeft})
		app.forceFrame()
		_ = app.View()
	}
	work := perf.Snapshot().Sub(base)
	if work.ItemsRendered != 0 || work.LinesRendered != 0 || renderer.ExportMessageRowsSnapshot(v.reflowInnerW).Generation != generation {
		t.Fatalf("divider preview invalidated dense content: %+v", work)
	}
	_, _ = app.Update(tea.MouseReleaseMsg{X: r.X + 11, Y: r.Y + 3, Button: tea.MouseLeft})
	app.forceFrame()
	_ = app.View()
	if app.panes.layout.placements[left].W != r.X+11-app.panes.layout.Bounds().X {
		t.Fatalf("release did not commit exact geometry: %+v", app.panes.layout.placements[left])
	}
	if v.reflowContentW != app.panes.layout.groups[left].chat.W {
		t.Fatal("release retained stale chat width")
	}
}

func BenchmarkMainPane(b *testing.B) {
	for _, stage := range []string{"Presentation", "TwoAgentsPresentation", "DividerMutation"} {
		b.Run(stage, func(b *testing.B) {
			app := paneOwnershipDense(b)
			if stage == "TwoAgentsPresentation" {
				app.switchToAgentView("dense-second")
				app.forceFrame()
				_ = app.View()
				settleHistory(b, app)
			}
			r, _ := app.rootHost.ScreenRect(app.panes.layout.dividers[app.Win.PaneRoot().ID].ID())
			_, _ = app.Update(tea.MouseClickMsg{X: r.X, Y: r.Y + 3, Button: tea.MouseLeft})
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; b.Loop(); i++ {
				if stage == "DividerMutation" {
					_, _ = app.Update(tea.MouseMotionMsg{X: r.X + i%10, Y: r.Y + 3, Button: tea.MouseLeft})
				} else {
					app.forceFrame()
					_ = app.View()
				}
			}
		})
	}
}

func TestMainPaneOwnershipKeyboardNewSessionAndCancelledPicker(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 160, 40)
	openEditorTabs(t, app, "existing.go")
	target := paneJourneyEmptySplit(t, app, ui.Horizontal)
	_, create := app.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	runAppCommand(t, app, create)
	if tab := app.Win.ActiveTab(); tab == nil || !app.isAgentTabTitle(tab.Title) || tab.Group != target || app.focusTarget() != FocusInput {
		t.Fatal("N did not create session in empty pane")
	}
	paneJourneyEmptySplit(t, app, ui.Vertical)
	paneJourneyKey(app, 'o', 0)
	runAppCommand(t, app, app.beginDirectoryAsyncLoad(app.FilePicker, app.ws.RootPath()))
	app.FilePicker.FocusTree()
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	selection := paneOwnershipResult(t, cmd)
	if _, ok := selection.(filepickerscreen.SelectMsg); !ok {
		t.Fatalf("file selection=%T", selection)
	}
	paneJourneyKey(app, tea.KeyEsc, 0)
	before := app.Win.TabCount()
	_, cmd = app.Update(selection)
	if cmd != nil || app.Win.TabCount() != before || len(app.composer.input.ReferencedIDs()) != 0 {
		t.Fatal("cancelled picker replay opened or attached a file")
	}
}

func TestMainPaneOwnershipPreviewKeepsDenseRowsWarm(t *testing.T) {
	app := paneOwnershipDense(t)
	left := app.Win.GroupIDs()[0]
	renderer := app.subPaneProjections.Existing("dense-first").renderer
	v := app.panes.layout.groups[left].view
	generation := renderer.ExportMessageRowsSnapshot(v.reflowInnerW).Generation
	body := app.panes.layout.groups[left].body
	tab := app.Win.ActiveTab().ID
	paneJourneyDrag(t, app, tab, body.X+1, body.Y+body.H/2)
	if app.panes.layout.drop == nil || app.dragGhost().Intent != "Split left" {
		t.Fatal("missing actual drag preview")
	}
	if renderer.ExportMessageRowsSnapshot(v.reflowInnerW).Generation != generation {
		t.Fatal("tab preview reflowed dense transcript")
	}
	paneJourneyKey(app, tea.KeyEsc, 0)
}

func TestMainPaneEmptyButtonsHaveVisibleInk(t *testing.T) {
	for _, preset := range []string{"dark", "light"} {
		t.Run(preset, func(t *testing.T) {
			app, ws := newRealShellApp(t)
			defer ws.Close()
			paneJourneySize(app, 160, 40)
			openEditorTabs(t, app, "main.go")
			paneJourneyEmptySplit(t, app, ui.Horizontal)
			app.ApplyThemePreset(preset)
			app.forceFrame()
			_ = app.View()
			g := app.panes.layout.groups[app.Win.ActiveGroup()]
			for i, action := range g.empty.actions {
				r := g.empty.actionRects[i]
				found := false
				for x := g.body.X + r.X; x < g.body.X+r.X+r.W; x++ {
					c := app.mainSurf.Buffer().Get(x, g.body.Y+r.Y)
					if c.Char != ' ' && c.Char != 0 && c.FG != c.BG {
						found = true
					}
				}
				if !found {
					t.Fatalf("empty pane action %s has invisible ink", action.label)
				}
			}
			if r := g.empty.actionRects[0]; !r.Empty() {
				for dy := range r.H {
					edge := app.mainSurf.Buffer().Get(g.body.X+r.X, g.body.Y+r.Y+dy)
					if edge.BG != app.rootHost.Tokens().Color(ui.ColorSelection) {
						t.Fatalf("the focused action has no fill on line %d: %+v", dy, edge)
					}
				}
				c := app.mainSurf.Buffer().Get(g.body.X+r.X+r.W-1, g.body.Y+r.Y+r.H-1)
				if c.BG != app.rootHost.Tokens().Color(ui.ColorSelection) {
					t.Fatalf("focused action background is misaligned: %+v", c)
				}
			}
			if r := g.empty.footerRect; !r.Empty() {
				c := app.mainSurf.Buffer().Get(g.body.X+r.X, g.body.Y+r.Y)
				if c.BG != app.rootHost.Tokens().Color(ui.ColorBg) {
					t.Fatalf("pane footer background is misaligned: %+v", c)
				}
			}
		})
	}
}

func TestMainPaneThemeIncludesHiddenEditorsBeforeMove(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 160, 40)
	paths := openEditorTabs(t, app, "hidden.go", "selected.go")
	app.ApplyThemePreset("light")
	paneJourneyKey(app, 'l', tea.ModCtrl|tea.ModAlt)
	target := app.Win.ActiveGroup()
	runAppCommand(t, app, app.openPaneFiles([]string{paths[0]}, target))
	app.forceFrame()
	_ = app.View()
	if app.EditorState.Editor.Theme() != app.Theme {
		t.Fatal("hidden editor retained previous theme")
	}
	r := app.panes.layout.groups[target].editor
	painted := app.mainSurf.Buffer().Get(r.X+r.W/2, r.Y+r.H-3)
	if painted.BG != app.rootHost.Tokens().Color(ui.ColorBg) {
		t.Fatal("reopened editor paints stale background")
	}
}

// paneJourneyEmptySplit adds a focused empty pane beside the focused one, as
// Split Containing Layout and splitting an empty pane do. (Splitting a file
// shows the file again instead.)
func paneJourneyEmptySplit(t *testing.T, app *App, dir ui.Direction) window.GroupID {
	t.Helper()
	group := app.splitMainGroup(dir, false, 0)
	_ = app.View()
	if group == 0 || app.Win.ActiveGroup() != group || app.Win.ActiveTab() != nil {
		t.Fatal("empty split did not focus a genuinely empty pane")
	}
	return group
}
