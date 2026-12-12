package viewmodel

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/setting"
	"crude/workspace"
)

// symbolHoverFixture is one installed server's workspace. Points are source
// positions: a documented function, the same function inside a type error, and
// the same function after an unsaved edit moved it down one line.
type symbolHoverFixture struct {
	server, main, docs, signature, problem string
	files                                  map[string]string
	function, problemAt, dirtyAt           [2]int
}

var symbolHoverFixtures = []symbolHoverFixture{{
	server: "gopls", main: "main.go", docs: "GO_HOVER_SENTINEL", signature: "func Answer() int", problem: "cannot use",
	files: map[string]string{
		"go.mod":  "module example.org/hover\n\ngo 1.22\n",
		"lib.go":  "package hover\n\n// Answer returns the GO_HOVER_SENTINEL value.\nfunc Answer() int { return 42 }\n",
		"main.go": "package hover\n\nvar Result = Answer()\nvar Text string = Answer()\n",
	},
	function: [2]int{2, 15}, problemAt: [2]int{3, 20}, dirtyAt: [2]int{3, 15},
}, {
	server: "pyright-langserver", main: "main.py", docs: "PY_HOVER_SENTINEL", signature: "def answer() -> int", problem: "str",
	files: map[string]string{
		"pyrightconfig.json": `{"typeCheckingMode": "basic"}`,
		"lib.py":             "def answer() -> int:\n    \"\"\"Return the PY_HOVER_SENTINEL value.\"\"\"\n    return 42\n",
		"main.py":            "from lib import answer\n\nvalue = answer()\ntext: str = answer()\n",
	},
	function: [2]int{2, 10}, problemAt: [2]int{3, 14}, dirtyAt: [2]int{3, 10},
}}

// Installed servers answer through the real core, shell port and pointer path.
// CRUDE_CAPTURE_HOVER=<server> keeps the verified shell open for tuishot;
// CRUDE_HOVER_POINTS=1 prints the screen cells of the capture targets.
func TestSymbolDocumentationConnected(t *testing.T) {
	if testing.Short() {
		t.Skip("starts installed language servers")
	}
	for _, f := range symbolHoverFixtures {
		t.Run(f.server, func(t *testing.T) {
			if capture := os.Getenv("CRUDE_CAPTURE_HOVER"); capture != "" && capture != f.server {
				t.Skip("capturing another server")
			}
			if _, err := exec.LookPath(f.server); err != nil {
				t.Skip(f.server + " is not installed")
			}
			runSymbolHoverConnected(t, f)
		})
	}
}

func runSymbolHoverConnected(t *testing.T, f symbolHoverFixture) {
	root := t.TempDir()
	for name, text := range f.files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	main := filepath.Join(root, f.main)
	rt := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
		cfg := w.AppDefaults()
		cfg.LSP = setting.DefaultLSP()
		cfg.LSP.AutoComplete, cfg.LSP.ProjectCheck = false, setting.ProjectCheckOff
		w.SetAppDefaults(cfg)
		grantSemanticFixture(t, w)
	})
	shell := newRemoteJourneyShell(t, rt, root)
	shells := []remoteJourneyShell{shell}
	app := shell.app
	width, height := 160, 40
	if cols, err := strconv.Atoi(os.Getenv("COLS")); err == nil && cols > 0 {
		width = cols
	}
	if rows, err := strconv.Atoi(os.Getenv("ROWS")); err == nil && rows > 0 {
		height = rows
	}
	app.Update(tea.WindowSizeMsg{Width: width, Height: height})
	ed := liveTestOpen(t, app, main)
	app.Tree.Visible = false
	app.hideWorkspacePanel()
	app.setFocusEditor()
	if os.Getenv("CRUDE_HOVER_POINTS") == "1" {
		var points []string
		for _, p := range [][2]int{f.function, f.problemAt} {
			x, y := symbolHoverCell(t, app, p[0], p[1])
			points = append(points, fmt.Sprintf("%d,%d", x, y))
		}
		x, y := symbolHoverCell(t, app, 0, len(ed.LineText(0)))
		fmt.Printf("HOVER_POINTS %s %d,%d\n", strings.Join(points, " "), x, y)
		return
	}
	remoteJourneyUntilWithin(t, shells, 60*time.Second, func() bool {
		_, ready := ed.CurrentInsightSource()
		return ready && app.ws.LSPMgr().ServerReady() && app.ws.LSPMgr().AssistanceCapabilities(main).Hover && len(ed.Diagnostics()) == 1
	})

	// rest moves off the source, then onto the target, until the server's
	// answer opens a card. An analysing server may first answer with nothing.
	rest := func(p [2]int) (*wm.FloatingWindow, string) {
		t.Helper()
		var fw *wm.FloatingWindow
		remoteJourneyUntilWithin(t, shells, 45*time.Second, func() bool {
			runAppCommand(t, app, symbolHoverMove(t, app, 0, len(ed.LineText(0))))
			runAppCommand(t, app, symbolHoverMove(t, app, p[0], p[1]))
			fw = app.overlayHost.Window(ui.OverlaySymbolHover)
			return fw != nil
		})
		paint, _ := symbolHoverPaint(app, fw)
		if app.focusedPopup() == fw || app.focusTarget() != FocusEditor || strings.Contains(paint, "```") {
			t.Fatalf("%s card is focused or shows Markdown source:\n%s", f.server, paint)
		}
		return fw, paint
	}

	_, paint := rest(f.function)
	if !strings.Contains(paint, "Symbol documentation") || !strings.Contains(paint, f.signature) || !strings.Contains(paint, f.docs) {
		t.Fatalf("%s function documentation:\n%s", f.server, paint)
	}
	_, paint = rest(f.problemAt)
	problem, docs := strings.Index(paint, f.problem), strings.Index(paint, f.docs)
	if app.overlayHost.IsOpen(ui.OverlayDiagHover) || !strings.Contains(paint, "Error") || problem < 0 || docs < problem {
		t.Fatalf("%s problem and documentation:\n%s", f.server, paint)
	}
	if os.Getenv("CRUDE_CAPTURE_HOVER") != "" {
		runAppCommand(t, app, symbolHoverMove(t, app, 0, len(ed.LineText(0))))
		if evidence := os.Getenv("CRUDE_CAPTURE_EVIDENCE"); evidence != "" {
			if err := os.WriteFile(evidence, []byte("HOVER_READY\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		symbolHoverCaptureRun(t, app, shell)
		return
	}

	// An unsaved edit moves the symbol; the question uses the edited source.
	ed.SetCursorPosition(1, 0)
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if !ed.Modified() {
		t.Fatal("the fixture edit did not make the buffer dirty")
	}
	_, paint = rest(f.dirtyAt)
	if !strings.Contains(paint, f.docs) {
		t.Fatalf("%s documentation after an unsaved edit:\n%s", f.server, paint)
	}
	t.Logf("%s: function, problem with documentation and unsaved edit", f.server)
}

type symbolHoverCapture struct{ captureShell }

func (m symbolHoverCapture) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Code == tea.KeyF9 {
		return m, tea.Quit
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}

func symbolHoverCaptureRun(t *testing.T, app *App, shell remoteJourneyShell) {
	program := tea.NewProgram(symbolHoverCapture{captureShell{App: app}})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case msg := <-shell.fifo:
				program.Send(msg)
			case <-ctx.Done():
				return
			}
		}
	}()
	_, err := program.Run()
	cancel()
	<-done
	if err != nil {
		t.Fatal(err)
	}
}
