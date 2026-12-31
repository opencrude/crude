package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/filetree"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitmerge"
	historyscreen "crude/tui/screens/localhistory"
	"crude/tui/screens/question"
	"crude/tui/screens/shelltree"
	"crude/tui/ui"
	"crude/workspace/localhistory"
)

func TestActivityRailBorderStaysFixedBesideFiles(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{{Width: 132, Height: 34}, {Width: 76, Height: 24}} {
		j := newDividerJourney(t, "rail")
		j.Update(size)
		before, origin := railFixtureRows(t, j.App)
		x, y := origin-1, j.App.shellTopRow()+3
		// The rail stands on the frame, which ends at this column in every size.
		stroke := j.App.mainSurf.Buffer().Get(x, y)
		if stroke.Char != ' ' || !stroke.BG.Equal(j.App.rootHost.Tokens().Color(ui.ColorFrameBg)) || j.App.rootHost.HitTest(x, y) != activitybar.ScreenID {
			t.Fatalf("%d columns: missing fixed rail border at %d,%d", size.Width, x, y)
		}
		j.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		j.Update(tea.MouseMotionMsg{X: x + 5, Y: y, Button: tea.MouseLeft})
		if j.App.rootHost.HasPointerCapture() {
			t.Fatal("the fixed border captured the pointer")
		}
		j.Update(tea.MouseReleaseMsg{X: x + 5, Y: y, Button: tea.MouseLeft})
		if rows, left := railFixtureRows(t, j.App); left != origin || !reflect.DeepEqual(before, rows) || j.App.mainSurf.Buffer().Get(x, y) != stroke {
			t.Fatal("dragging the toolbar border moved or repainted the divider or tree")
		}
		j.App.ToggleSidebar()
		j.App.paintShellFrame()
		if j.App.mainSurf.Buffer().Get(x, y) != stroke {
			t.Fatal("the rail lost its border when Files closed")
		}
		j.App.ToggleSidebar()
		if rows, left := railFixtureRows(t, j.App); left != origin || !reflect.DeepEqual(before, rows) {
			t.Fatal("reopening Files did not restore its position and contents")
		}
		outer, ok := j.handle()
		if !ok {
			t.Fatal("Files lost its resizable outer divider")
		}
		j.Update(tea.MouseClickMsg{X: outer.X, Y: outer.Y, Button: tea.MouseLeft})
		j.Update(tea.MouseReleaseMsg{X: outer.X - 5, Y: outer.Y, Button: tea.MouseLeft})
		if end, ok := j.handle(); !ok || end.X != outer.X-5 {
			t.Fatalf("dragging the Files divider did not resize the pane: %v → %v", outer, end)
		}
	}
}

func railFixtureRows(t *testing.T, app *App) ([]string, int) {
	t.Helper()
	app.View()
	r, ok := app.rootHost.ScreenRect(shelltree.ScreenID)
	if !ok {
		t.Fatal("Files sidebar is not mounted")
	}
	grid := app.mainSurf.Buffer()
	// Cell widths, not byte offsets, own the clipping of icons and guides.
	text := make([]string, 0, r.H)
	for y := r.Y; y < r.Y+r.H; y++ {
		var line strings.Builder
		for x := r.X; x < r.X+r.W; x++ {
			ink := grid.Get(x, y)
			if ink.Content != "" {
				line.WriteString(ink.Content)
			} else if ink.Char != 0 {
				line.WriteRune(ink.Char)
			}
		}
		text = append(text, line.String())
	}
	joined := strings.Join(text, "\n")
	if !strings.Contains(joined, "child-one") || !strings.Contains(joined, "├╴") {
		t.Fatalf("fixture is missing tree content or branch connectors:\n%s", joined)
	}
	return text, r.X
}

func TestPaneDividerJourneys(t *testing.T) {
	for _, name := range []string{"settings", "question", "restore", "merge", "diff"} {
		t.Run(name, func(t *testing.T) {
			for _, size := range []tea.WindowSizeMsg{{Width: 132, Height: 34}, {Width: 76, Height: 24}} {
				journey := newDividerJourney(t, name)
				if size.Width == 76 && name == "settings" {
					size.Width = 96 // at 76 the sidebar and the page have their least width
				}
				journey.Update(size)
				start, ok := journey.handle()
				if size.Width == 76 && name != "settings" && name != "question" {
					if ok {
						t.Fatalf("found a side-by-side handle in the narrow fallback: %v", start)
					}
					continue
				}
				if !ok {
					t.Fatalf("%d columns: no mounted divider", size.Width)
				}
				t.Logf("%d columns: start %d,%d", size.Width, start.X, start.Y)
				dx := 7
				if name == "diff" {
					dx = -7
				}
				journey.Update(tea.MouseClickMsg{X: start.X, Y: start.Y, Button: tea.MouseLeft})
				journey.Update(tea.MouseReleaseMsg{X: start.X + dx, Y: start.Y, Button: tea.MouseLeft})
				end, ok := journey.handle()
				if !ok || end.X != start.X+dx {
					t.Fatalf("%d columns: release did not resize in the shell: %v -> %v, want %+d cells", size.Width, start, end, dx)
				}
			}
		})
	}
}

// TestPaneDividerVisualAcceptance runs the same shell journey with physical
// terminal input. The fixture publishes the actual start cell to tuishot.
func TestPaneDividerVisualAcceptance(t *testing.T) {
	name := os.Getenv("CRUDE_DIVIDER_VIEW")
	if name == "" {
		t.Skip("drive with tuishot")
	}
	journey := newDividerJourney(t, name)
	journey.evidence = os.Getenv("CRUDE_CAPTURE_EVIDENCE")
	program := tea.NewProgram(journey, tea.WithWidthMethod(ansi.GraphemeWidth))
	journey.App.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	journey.App.SetProgram(nil)
	journey.App.StopAsyncIO()
	if journey.err != nil {
		t.Fatal(journey.err)
	}
	end, ok := journey.handle()
	if !journey.ready || !ok || end.X == journey.start.X {
		t.Fatalf("physical drag did not move %s: %v -> %v", name, journey.start, end)
	}
}

type dividerJourney struct {
	captureShell
	setup    func()
	id       ui.ComponentID
	overlay  ui.OverlayID
	footer   bool
	evidence string
	start    ui.Rect
	ready    bool
	err      error
}

func newDividerJourney(t *testing.T, name string) *dividerJourney {
	t.Helper()
	app, _ := setupSessionDeckApp(t)
	j := &dividerJourney{App: app}
	switch name {
	case "rail":
		j.id = shelltree.DividerID
		root := t.TempDir()
		for _, path := range []string{"internal/child-one", "internal/child-two", "internal/child-three", "lsp", "scripts", "site", "tools"} {
			if err := os.MkdirAll(filepath.Join(root, path), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for i := range 40 {
			if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("guide-%02d.txt", i)), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		j.setup = func() {
			model := filetree.NewFileTreeModel(root)
			model.Expand(filepath.Join(root, "internal"))
			app.Tree = NewTreeState(model, 43)
			app.Tree.Visible = true
			app.tree.screen.SetModel(model)
			app.View()
			model.SetScrollOffset(1)
			app.rootHost.MarkLayout()
		}
	case "settings":
		j.id, j.overlay, j.footer = activitylist.DividerID, "", false
		j.setup = app.openApplicationSettings
	case "question":
		j.id, j.overlay = question.RailDividerID, ui.OverlayAgentPrompt
		j.setup = func() {
			state := openTestAgentPrompt(t, app, nil, agentPromptRequest{kind: agentPromptQuestions, questionsJSON: `[
				{"header":"Build selection","question":"Which build should run after the changes?","options":["Quick check","Full test"]},
				{"header":"Review preference","question":"Who should review the result?","options":["Maintainer","Team"]}
			]`})
			app.agents.prompt = state
			app.openAgentQuestionPrompt(state)
		}
	case "restore":
		j.id, j.overlay = ui.NewID(historyscreen.ScreenID, "divider"), ui.OverlayLocalHistory
		j.setup = func() {
			screen := app.restoreScreen()
			screen.Begin(historyscreen.PreviewRequest{SnapshotID: "preview"})
			app.deliverRestoreState(historyscreen.PlanReady(localhistory.RestorePlan{
				ID: "review", Changes: []localhistory.Change{
					{Path: "guide.txt", Action: localhistory.ChangeRestore, TextDiff: "--- a/guide.txt\n+++ b/guide.txt\n@@ -1 +1 @@\n-later draft\n+earlier draft\n"},
					{Path: "notes.txt", Action: localhistory.ChangeRestore, TextDiff: "--- a/notes.txt\n+++ b/notes.txt\n@@ -1 +1 @@\n-note two\n+note one\n"},
				},
			}, screen.Request().Generation), false)
		}
	case "merge":
		j.id, j.overlay = ui.NewID(gitmerge.ScreenID, "divider"), gitMergeOverlay
		j.setup = func() {
			snapshot := gitrepo.Snapshot{Operation: gitrepo.OperationMerge, Changes: []gitrepo.Change{
				{Path: "guide.txt", Area: gitrepo.AreaConflict},
				{Path: "notes.txt", Area: gitrepo.AreaConflict},
			}}
			app.git.panel.SetSnapshot(snapshot)
			app.openGitMergeDialog() // The prepared fixture below supplies the read result.
			segments, err := gitrepo.ParseConflicts("<<<<<<< HEAD\ncurrent draft\n=======\nincoming draft\n>>>>>>> topic\n")
			if err != nil {
				t.Fatal(err)
			}
			file := gitrepo.ConflictFile{Path: "guide.txt", Fingerprint: "review", Segments: segments}
			prepared, err := gitmerge.Prepare(t.Context(), file)
			if err != nil {
				t.Fatal(err)
			}
			app.git.merge.resolver.SetFile(file, prepared)
		}
	case "diff":
		j.setup = func() {
			view := app.openGitReviewTab(gitReviewResource("guide.txt", ""), "Compare drafts")
			j.id = ui.NewID(view.screen.Document().ID(), "divider")
			app.showGitReviewChanges(view, gitdiff.PrepareChanges([]gitrepo.ChangeComparison{{
				Change: gitrepo.Change{Path: "guide.txt", Code: "M", Area: gitrepo.AreaWorking},
				Comparison: gitrepo.Comparison{Path: "guide.txt", Before: []byte("first line\nold draft\nthird line\nfourth line\nlast line\n"),
					After: []byte("first line\nnew draft\nthird line\nfourth line\nlast line\n"), BeforePresent: true, AfterPresent: true},
			}}), "work")
			view.screen.SetPresentation(gitdiff.Split)
			app.activateGitReviewTab(view)
		}
	default:
		t.Fatalf("unknown divider journey %q", name)
	}
	return j
}

func (*dividerJourney) Init() tea.Cmd { return nil }

func (j *dividerJourney) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := message.(tea.KeyPressMsg); ok && key.Code == tea.KeyF12 {
		return j, tea.Quit
	}
	_, cmd := j.App.Update(message)
	if size, ok := message.(tea.WindowSizeMsg); ok && size.Width > 0 && size.Height > 0 && j.setup != nil {
		j.setup()
		j.setup = nil
		if j.evidence != "" {
			j.start, j.ready = j.handle()
			if j.ready {
				j.err = os.WriteFile(j.evidence, fmt.Appendf(nil, "divider-ready\ncell %d,%d\n", j.start.X, j.start.Y), 0o600)
			}
		}
	}
	return j, cmd
}

func (j *dividerJourney) handle() (ui.Rect, bool) {
	j.View()
	host, left, top := j.App.rootHost, 0, 0
	if j.overlay != "" {
		win := j.App.overlayHost.Window(j.overlay)
		if win == nil {
			return ui.Rect{}, false
		}
		host = win.Content.(*ui.WindowFrameWidget).Host()
		left, top = win.Position()
	}
	rect, ok := host.ScreenRect(j.id)
	if !ok || rect.Empty() {
		return ui.Rect{}, false
	}
	x, y := rect.X+rect.W/2, rect.Y+min(3, rect.H-1)
	if j.footer {
		y = rect.Y + rect.H - 1
	}
	for ; y < rect.Y+rect.H; y++ {
		if host.HitTest(x, y) == j.id {
			rect.X, rect.Y = x+left, y+top
			return rect, true
		}
	}
	return ui.Rect{}, false
}
