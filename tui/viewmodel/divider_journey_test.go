package viewmodel

import (
	"fmt"
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitmerge"
	historyscreen "crude/tui/screens/localhistory"
	"crude/tui/screens/question"
	"crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/workspace"
	"crude/workspace/localhistory"
)

func TestPaneDividerJourneys(t *testing.T) {
	for _, name := range []string{"settings", "question", "restore", "merge", "diff"} {
		t.Run(name, func(t *testing.T) {
			for _, size := range []tea.WindowSizeMsg{{Width: 132, Height: 34}, {Width: 76, Height: 24}} {
				journey := newDividerJourney(t, name)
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
	journey.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	journey.SetProgram(nil)
	journey.StopAsyncIO()
	if journey.err != nil {
		t.Fatal(journey.err)
	}
	end, ok := journey.handle()
	if !journey.ready || !ok || end.X == journey.start.X {
		t.Fatalf("physical drag did not move %s: %v -> %v", name, journey.start, end)
	}
}

type dividerJourney struct {
	*App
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
	case "settings":
		j.id, j.overlay, j.footer = settingspages.WorkspaceSettingsDividerID, ui.OverlayWorkspaceSettings, true
		j.setup = app.openApplicationSettings
	case "question":
		j.id, j.overlay = question.RailDividerID, ui.OverlayAgentPrompt
		j.setup = func() {
			state := openTestAgentPrompt(t, app, nil, agentPromptRequest{kind: agentPromptQuestions, questionsJSON: `[
				{"header":"Build selection","question":"Which build should run after the changes?","options":["Quick check","Full test"]},
				{"header":"Review preference","question":"Who should review the result?","options":["Maintainer","Team"]}
			]`})
			app.agentPrompt = state
			app.openAgentQuestionPrompt(state)
		}
	case "restore":
		j.id, j.overlay = ui.NewID(historyscreen.ScreenID, "divider"), ui.OverlayLocalHistory
		j.setup = func() {
			screen := app.restoreScreen()
			screen.Begin(historyscreen.PreviewRequest{SnapshotID: "preview"})
			app.deliverRestoreState(historyscreen.PlanMsg{Generation: screen.Request().Generation, Plan: localhistory.RestorePlan{
				ID: "review", Changes: []localhistory.Change{
					{Path: "guide.txt", Action: localhistory.ChangeRestore, TextDiff: "@@ -1 +1 @@\n-later draft\n+earlier draft\n"},
					{Path: "notes.txt", Action: localhistory.ChangeRestore, TextDiff: "@@ -1 +1 @@\n-note two\n+note one\n"},
				},
			}}, false)
		}
	case "merge":
		j.id, j.overlay = ui.NewID(gitmerge.ScreenID, "divider"), gitMergeOverlay
		j.setup = func() {
			snapshot := workspace.GitSnapshot{Operation: workspace.GitOperationMerge, Changes: []workspace.GitChange{
				{Path: "guide.txt", Area: workspace.GitAreaConflict},
				{Path: "notes.txt", Area: workspace.GitAreaConflict},
			}}
			app.gitPanel.SetSnapshot(snapshot)
			app.openGitMergeDialog() // The prepared fixture below supplies the read result.
			segments, err := workspace.ParseGitConflicts("<<<<<<< HEAD\ncurrent draft\n=======\nincoming draft\n>>>>>>> topic\n")
			if err != nil {
				t.Fatal(err)
			}
			file := workspace.GitConflictFile{Path: "guide.txt", Fingerprint: "review", Segments: segments}
			prepared, err := gitmerge.Prepare(t.Context(), file)
			if err != nil {
				t.Fatal(err)
			}
			app.gitMerge.resolver.SetFile(file, prepared)
		}
	case "diff":
		j.setup = func() {
			view := app.openGitReviewTab(gitReviewResource("guide.txt", ""), "Compare drafts")
			j.id = ui.NewID(view.screen.Document().ID(), "divider")
			app.showGitReviewChanges(view, gitdiff.PrepareChanges([]workspace.GitChangeComparison{{
				Change: workspace.GitChange{Path: "guide.txt", Code: "M", Area: workspace.GitAreaWorking},
				Comparison: workspace.GitComparison{Path: "guide.txt", Before: []byte("first line\nold draft\nlast line\n"),
					After: []byte("first line\nnew draft\nlast line\n"), BeforePresent: true, AfterPresent: true},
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
				j.err = os.WriteFile(j.evidence, []byte(fmt.Sprintf("divider-ready\ncell %d,%d\n", j.start.X, j.start.Y)), 0o600)
			}
		}
	}
	return j, cmd
}

func (j *dividerJourney) handle() (ui.Rect, bool) {
	j.View()
	host, left, top := j.rootHost, 0, 0
	if j.overlay != "" {
		win := j.overlayHost.Window(j.overlay)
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
