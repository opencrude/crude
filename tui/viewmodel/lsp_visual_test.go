package viewmodel

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"crude/core/shellport"
	"crude/tui/screens/problems"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/shirou/gopsutil/v4/process"
)

// Capture sequentially with scripts/tuishot.sh, a prebuilt viewmodel test binary,
// CRUDE_VISUAL_LSP=1 and CRUDE_ARGS=-test.run=^TestLSPVisualAcceptance$.
// F2: live diagnostics; F3: hover; F4: references; F5: definition; F6: completion;
// F7: explicit parameter information through the actual connected editor;
// F8 x3: numeric snippet setup, edited-source verification, undo verification.
// Native captures drive Ctrl+Space, Tab, typing and Ctrl+Z between those checks;
// the headless driver sends the same ordinary product inputs itself.
// quit:F9 verifies all phases and joins the real gopls process. Optional
// CRUDE_LSP_VISUAL_RESULT receives per-phase proof and the final cleanup result.
// CRUDE_LSP_VISUAL_GOPLS selects an installed executable, never a protocol fake.
func TestLSPVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_LSP") != "1" {
		t.Skip("dedicated-terminal visual acceptance only")
	}
	runLSPVisual(t, false, 0, 0)
}

func TestLSPVisualHarnessHeadless(t *testing.T) {
	for _, size := range [][2]int{{160, 45}, {60, 20}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			runLSPVisual(t, true, size[0], size[1])
		})
	}
}

const lspVisualMain = "package journey\n\nvar Result = Answer() + missing\n"
const lspVisualLib = "package journey\n\n// Answer returns the LSP_HOVER_SENTINEL value.\nfunc Answer() int { return 42 }\n"
const lspVisualParameters = "package journey\n\n// Repeat returns the SIGNATURE_HELP_SENTINEL prefix.\nfunc Repeat(prefix string, count int) string { return prefix }\n\nvar SignatureValue = Repeat(\"x\", 2)\n"
const lspVisualSnippet = "package journey\n\nvar CompletionValue = Rep\n"

// Both releases produce the same literal inlay labels and navigation targets.
// Keep CI's pinned provider and check the exact local version, not a prefix.
var visualGoplsVersions = []string{"v0.22.0", "v0.24.0"}

func qualifiedVisualGopls(t *testing.T) (string, string) {
	t.Helper()
	path, err := visualGoplsPath()
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(path, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("gopls version: %v: %s", err, out)
	}
	version := strings.TrimSpace(string(out))
	for _, release := range visualGoplsVersions {
		if version == "golang.org/x/tools/gopls "+release {
			return path, version
		}
	}
	t.Fatalf("set CRUDE_LSP_VISUAL_GOPLS to gopls %s; %s reported %q", strings.Join(visualGoplsVersions, " or "), path, version)
	return "", ""
}

// visualGoplsPath resolves an explicit fixture override or the installed tool.
func visualGoplsPath() (string, error) {
	path := os.Getenv("CRUDE_LSP_VISUAL_GOPLS")
	if path == "" {
		var err error
		path, err = exec.LookPath("gopls")
		if err != nil {
			return "", fmt.Errorf("install gopls %s or set CRUDE_LSP_VISUAL_GOPLS: %w", strings.Join(visualGoplsVersions, " or "), err)
		}
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

func runLSPVisual(t *testing.T, headless bool, width, height int) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("exact process-join oracle currently requires Linux /proc")
	}
	gopls, err := visualGoplsPath()
	if err != nil {
		if headless {
			t.Skipf("installed gopls unavailable: %v", err)
		}
		t.Fatal(err)
	}
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CRUDE_HOME", home)
	sources := map[string]string{"go.mod": "module journey\n\ngo 1.22\n", "main.go": lspVisualMain, "lib.go": lspVisualLib, "parameters.go": lspVisualParameters, "snippet.go": lspVisualSnippet}
	for name, text := range sources {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	coreRuntime := remoteJourneyRuntime(t, "http://127.0.0.1:1", func(w *workspace.Workspace) {
		settings := w.AppDefaults()
		settings.LSP = setting.DefaultLSP()
		settings.LSP.AutoDetect, settings.LSP.AutoComplete = false, false
		settings.LSP.Languages = map[string]setting.LSPLanguage{"go": {
			Enabled: true, Command: gopls, Args: []string{"serve"}, RootMarkers: []string{"go.mod"},
			Settings:    map[string]any{"gopls": map[string]any{"usePlaceholders": true}},
			Environment: map[string]string{"HOME": home, "GOROOT": strings.TrimSpace(string(goroot)), "GOPATH": filepath.Join(home, "go"), "GOCACHE": filepath.Join(home, "cache"), "GOENV": "off", "GOPROXY": "off", "GOSUMDB": "off", "GOTOOLCHAIN": "local"},
		}}
		// Launch settings are fixture-private. Execution separately requires a
		// durable explicit grant for this exact temporary workspace directory.
		w.SetAppDefaults(settings)
		grantSemanticFixture(t, w)
	})
	shell := newRemoteJourneyShell(t, coreRuntime, root)
	m := &lspVisualModel{featureVisualModel: &featureVisualModel{
		controlVisualModel: &controlVisualModel{App: shell.app, runtime: coreRuntime, root: root, path: filepath.Join(root, "main.go"), ctx: t.Context(), completed: map[int]bool{}},
		settled:            make(chan struct{}, 1),
	}, executable: gopls, headless: headless}
	if !headless {
		m.resultPath = os.Getenv("CRUDE_LSP_VISUAL_RESULT")
	}
	// Run before Test.Context cancellation: the control carrier must remain alive
	// for its graceful close receipt. This also runs on every phase failure.
	defer func() {
		if m.client != nil {
			if err := m.client.Close(); err != nil {
				t.Error(err)
			}
		}
		m.App.StopAsyncIO()
		if err := m.App.CloseWorkspaceAttachment(); err != nil {
			t.Error(err)
		}
		if err := coreRuntime.Close(); err != nil {
			t.Error(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			pids, err := lspVisualProcesses(root, gopls)
			if err != nil {
				t.Error(err)
				break
			}
			if len(pids) == 0 {
				if !t.Failed() {
					if err := m.evidence(fmt.Sprintf("LSP_VISUAL_SUCCESS F2 F3 F4 F5 F6 F7 F8x3; real gopls pids=%v joined; local framed core only", m.pids)); err != nil {
						t.Error(err)
					}
				}
				break
			}
			if time.Now().After(deadline) {
				for _, pid := range pids {
					proc := filepath.Join("/proc", strconv.Itoa(pid))
					command, _ := os.ReadFile(filepath.Join(proc, "cmdline"))
					status, _ := os.ReadFile(filepath.Join(proc, "stat"))
					t.Logf("surviving gopls command=%q stat=%s", strings.ReplaceAll(string(command), "\x00", " "), status)
				}
				t.Errorf("gopls survived core shutdown: %v", pids)
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	opts := []tea.ProgramOption{tea.WithWidthMethod(ansi.GraphemeWidth)}
	if headless {
		opts = append(opts, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutRenderer(), tea.WithWindowSize(width, height))
	}
	program := tea.NewProgram(m, opts...)
	m.program = program
	m.App.SetProgram(program)
	pumpCtx, stopPump := context.WithCancel(t.Context())
	defer stopPump()
	go func() {
		for {
			select {
			case msg := <-shell.fifo:
				program.Send(msg)
			case <-pumpCtx.Done():
				return
			}
		}
	}()
	m.App.ws.(shellport.ShellControl).StartShellControl()
	if headless {
		go func() {
			for key := tea.KeyF2; key <= tea.KeyF8; key++ {
				phases := 1
				if key == tea.KeyF8 {
					phases = 3
				}
				for phase := 0; phase < phases; phase++ {
					program.Send(tea.KeyPressMsg{Code: key})
					select {
					case <-m.settled:
					case <-pumpCtx.Done():
						return
					}
				}
			}
			program.Send(tea.KeyPressMsg{Code: tea.KeyF9})
		}()
	}
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if m.failure != nil {
		if err := m.evidence("LSP_VISUAL_FAILED " + m.failure.Error()); err != nil {
			t.Error(err)
		}
		t.Fatal(m.failure)
	}
	for key := 2; key <= 8; key++ {
		if !m.completed[key] {
			t.Errorf("F%d not completed", key)
		}
	}
	if m.App.rootHost.HasPointerCapture() {
		t.Error("pointer capture remained armed")
	}
	for name, want := range sources {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(got) != want {
			t.Errorf("read-only journey changed %s: %q, %v", name, got, err)
		}
	}
}

type lspVisualModel struct {
	*featureVisualModel
	executable   string
	pids         []int
	snippetPhase int
	headless     bool
}
type lspVisualDone struct {
	key, phase int
	err        error
}

func (m *lspVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case controlVisualCheck:
		v.reply <- v.check(m.controlVisualModel)
		return m, nil
	case featureVisualAction:
		return m, v.run(m.App)
	case lspVisualDone:
		m.busy = false
		if v.err != nil {
			m.failure = fmt.Errorf("F%d: %w", v.key, v.err)
			return m, tea.Quit
		}
		if v.key == 8 {
			m.snippetPhase = v.phase + 1
		}
		m.completed[v.key] = v.key != 8 || m.snippetPhase == 3
		select {
		case m.settled <- struct{}{}:
		default: // Native capture advances with keys, not the headless driver.
		}
		return m, nil
	case tea.KeyPressMsg:
		if v.Code == tea.KeyF9 && !m.busy {
			return m, tea.Quit
		}
		if v.Code >= tea.KeyF2 && v.Code <= tea.KeyF8 {
			key := int(v.Code-tea.KeyF2) + 2
			if m.busy || m.completed[key] {
				return m, nil
			}
			if key > 2 && !m.completed[key-1] {
				m.failure = fmt.Errorf("F%d requires previous phase", key)
				return m, tea.Quit
			}
			m.busy = true
			phase := m.snippetPhase
			return m, func() tea.Msg { return lspVisualDone{key, phase, m.journeyLSP(key, phase)} }
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}

func (m *lspVisualModel) journeyLSP(key, phase int) error {
	if err := m.connect(); err != nil {
		return err
	}
	do := func(id string, input any) error { _, err := m.execute(id, input, nil); return err }
	paint := func(v *controlVisualModel, markers ...string) error {
		insights := v.App.ws.LSPMgr().ProjectInsights()
		if !insights.ServerReady || insights.ServerStarting || insights.ServerSyncing || insights.ServerFailed || insights.ServerError != "" {
			return fmt.Errorf("language server not settled: %+v", insights)
		}
		frame := ansi.Strip(v.View().RenderContent())
		for _, absent := range []string{"LSP not ready", "No matching language server", "No symbol documentation", "No references found", "No completions", "No definition found", "Loading…", "Hover:"} {
			if strings.Contains(frame, absent) {
				return fmt.Errorf("unexpected %q in settled frame:\n%s", absent, frame)
			}
		}
		return featureVisualPaint(v, markers...)
	}
	// Position only on Update; real keyboard shortcuts own every LSP request.
	position := func(line, col int, input tea.KeyPressMsg) {
		m.action(func(app *App) tea.Cmd {
			app.hideWorkspacePanel()
			app.setFocusEditor()
			app.EditorState.Editor.SetCursorPosition(line, col)
			app.View()
			_, cmd := app.Update(input)
			return cmd
		})
	}
	var err error
	label := ""
	switch key {
	case 2:
		if err = do("file.open", map[string]any{"path": m.path}); err != nil {
			return err
		}
		if err = do("tree.set_visible", map[string]any{"visible": false}); err != nil {
			return err
		}
		if err = do("panel.show", map[string]any{"id": termdock.PanelProblems}); err != nil {
			return err
		}
		err = m.await(func(v *controlVisualModel) error {
			diags := diagnosticList(v.App.ws.LSPMgr(), m.path)
			if len(diags) != 1 || diags[0].Message != "undefined: missing" || diags[0].Line != 2 || diags[0].Col != 24 || diags[0].Severity != insight.DiagError || diags[0].Source != "compiler" {
				return fmt.Errorf("real compiler diagnostics not installed: %+v", diags)
			}
			if got := v.App.EditorState.Editor.Diagnostics(); len(got) != 1 || got[0].Message != "undefined: missing" {
				return fmt.Errorf("diagnostic publication did not reach editor: %+v", got)
			}
			if v.App.EditorState.Editor.Value() != lspVisualMain {
				return fmt.Errorf("document API source differs")
			}
			return nil
		})
		if err != nil {
			return err
		}
		if err = m.check(func(v *controlVisualModel) error {
			app := v.App
			app.syncWorkspacePanels()
			app.View()
			facts, ok := app.ws.LSPMgr().FileDiagnostics(m.path)
			if _, listed := problemByRef(app.problemsModel(), facts.ID, 0); !ok || facts.ID == "" || !listed {
				return fmt.Errorf("diagnostic row not in Problems")
			}
			app.rootHost.Focus(problems.ListID)
			return nil
		}); err != nil {
			return err
		}
		err = m.await(func(v *controlVisualModel) error { return paint(v, "undefined: missing") })
		if err == nil {
			m.pids, err = lspVisualProcesses(m.root, m.executable)
			if err == nil && len(m.pids) == 0 {
				err = fmt.Errorf("no real gopls process; shutdown check would be vacuous")
			}
		}
		label = "compiler undefined: missing at main.go:3:25; diagnostic topic and editor agree"
	case 3:
		position(2, 14, tea.KeyPressMsg{Code: 'k', Mod: tea.ModAlt})
		err = m.await(func(v *controlVisualModel) error {
			if !v.App.overlayHost.IsOpen(ui.OverlayID("lsp-hover")) {
				return fmt.Errorf("hover not mounted")
			}
			return paint(v, "Symbol documentation", "Answer", "LSP_HOVER_SENTINEL")
		})
		label = "Alt+K real hover Answer() int and LSP_HOVER_SENTINEL from lib.go"
	case 4:
		m.action(func(app *App) tea.Cmd { _, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEsc}); return cmd })
		position(2, 14, tea.KeyPressMsg{Code: ';', Mod: tea.ModAlt})
		err = m.await(func(v *controlVisualModel) error {
			if v.App.lsp.navigation == nil || !v.App.lsp.navigation.shown || v.App.lsp.navigation.result == nil {
				return fmt.Errorf("qualified references not mounted")
			}
			rows := v.App.lsp.navigation.result.Targets
			if len(rows) != 2 {
				return fmt.Errorf("want declaration and call, got %+v", rows)
			}
			seen := map[string]bool{}
			for _, row := range rows {
				seen[fmt.Sprintf("%s:%d:%d", filepath.Base(row.Path), row.Selection.Start.Line, row.Selection.Start.Character)] = true
			}
			if !seen["lib.go:3:5"] || !seen["main.go:2:13"] {
				return fmt.Errorf("references disagree with independent source oracle: %+v", rows)
			}
			return paint(v, "References", "lib.go", "main.go")
		})
		label = "Alt+; references lib.go:4:6 and main.go:3:14"
	case 5:
		m.action(func(app *App) tea.Cmd { _, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEsc}); return cmd })
		if err = m.await(func(v *controlVisualModel) error {
			if v.App.lsp.navigation != nil || v.App.overlayHost.IsOpen(navigationOverlay) {
				return fmt.Errorf("references Close has not yet settled")
			}
			return nil
		}); err != nil {
			return err
		}
		position(2, 14, tea.KeyPressMsg{Code: '.', Mod: tea.ModAlt})
		err = m.await(func(v *controlVisualModel) error {
			ed := v.App.EditorState.Editor
			if filepath.Base(ed.FilePath()) != "lib.go" || ed.Value() != lspVisualLib || ed.CursorLine() != 3 || ed.CursorCol() != 5 {
				return fmt.Errorf("definition did not navigate to literal source lib.go:4:6; path=%s cursor=%d:%d navigation=%+v\n%s",
					ed.FilePath(), ed.CursorLine(), ed.CursorCol(), v.App.lsp.navigation, ansi.Strip(v.View().RenderContent()))
			}
			if v.App.lsp.navigation != nil || v.App.overlayHost.IsOpen(ui.OverlayID("lsp-hover")) {
				return fmt.Errorf("previous popup remained mounted")
			}
			return paint(v, "lib.go", "func Answer() int", "return 42")
		})
		label = "Alt+. cross-file definition at exact lib.go:4:6, source and cursor verified"
	case 6:
		if err = do("file.open", map[string]any{"path": m.path}); err != nil {
			return err
		}
		position(2, 16, tea.KeyPressMsg{Code: ' ', Mod: tea.ModCtrl})
		err = m.await(func(v *controlVisualModel) error {
			if v.App.lsp.completion == nil || v.App.lsp.completion.screen == nil || v.App.lsp.completion.set == nil {
				return fmt.Errorf("Ctrl+Space completion not mounted")
			}
			for _, entry := range v.App.lsp.completion.set.Entries {
				item := entry.Insertion
				if strings.HasPrefix(item.Label, "Answer") && strings.Contains(item.Detail, "int") {
					return paint(v, "Answer", "func() int")
				}
			}
			return fmt.Errorf("actual completion missing Answer() int: %+v", v.App.lsp.completion.set.Entries)
		})
		label = "Ctrl+Space actual Answer completion and int signature; no insertion or disk mutation"
	case 7:
		m.action(func(app *App) tea.Cmd { _, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEsc}); return cmd })
		path := filepath.Join(m.root, "parameters.go")
		if err = do("file.open", map[string]any{"path": path}); err != nil {
			return err
		}
		if err = m.await(func(v *controlVisualModel) error {
			source, current := v.App.EditorState.Editor.CurrentInsightSource()
			facts, ok := v.App.ws.LSPMgr().FileDiagnostics(path)
			if !current || !ok || !facts.HasExactSource() || facts.Boundary.Source != source {
				return fmt.Errorf("parameter source not yet synchronized and independently observed")
			}
			return nil
		}); err != nil {
			return err
		}
		position(5, 33, tea.KeyPressMsg{Code: 'i', Mod: tea.ModAlt})
		err = m.await(func(v *controlVisualModel) error {
			if !v.App.overlayHost.IsOpen(signatureHelpID) || v.App.lsp.signature == nil || !v.App.lsp.signature.shown {
				return fmt.Errorf("Alt+I parameter information not mounted")
			}
			source, current := v.App.EditorState.Editor.CurrentInsightSource()
			if !current || v.App.lsp.signature.result.help.Boundary.Source != source || v.App.EditorState.Editor.Value() != lspVisualParameters {
				return fmt.Errorf("parameter information/source provenance differs")
			}
			if signatureHasNotice(v.App, "Requesting parameter information") {
				return fmt.Errorf("completed parameter reader still paints loading feedback")
			}
			return paint(v, "Parameter information", "Repeat(prefix string, count int) string", "Active parameter 2 of 2", "count int", "SIGNATURE_HELP_SENTINEL")
		})
		label = "Alt+I actual Repeat(prefix string, count int) string, active parameter count, current source/context and unchanged bytes"
	case 8:
		if err = m.journeyLSPNumericSnippet(phase, do, position, paint); err != nil {
			return err
		}
		label = fmt.Sprintf("numeric snippet phase %d/3: real gopls plan, rendered editor keys and connected author history", phase+1)
	}
	if err != nil {
		return err
	}
	return m.evidence(fmt.Sprintf("F%d VERIFIED %s", key, label))
}

func (m *lspVisualModel) journeyLSPNumericSnippet(phase int, do func(string, any) error,
	position func(int, int, tea.KeyPressMsg), paint func(*controlVisualModel, ...string) error) error {
	input := func(msg tea.Msg) {
		m.action(func(app *App) tea.Cmd { _, cmd := app.Update(msg); return cmd })
	}
	settled := func(want string, active bool, selected string) error {
		return m.await(func(v *controlVisualModel) error {
			ed := v.App.EditorState.Editor
			ds := ed.DocumentState()
			if filepath.Base(ed.FilePath()) != "snippet.go" || ed.Value() != want ||
				ed.SnippetActive() != active || ed.SelectedText() != selected ||
				ds.Conflict != nil || ds.InFlight || ds.PendingEdits != 0 || ds.UndoPending || ds.HistoryQueued {
				return fmt.Errorf("snippet source/field/history not settled: value=%q selected=%q active=%t state=%+v",
					ed.Value(), ed.SelectedText(), ed.SnippetActive(), ds)
			}
			// Constrained editors legitimately truncate tab titles and scroll a
			// long line horizontally. Verify the exact source above, then require
			// the active field (or the final expression) in the actual viewport.
			marker := selected
			if marker == "" {
				marker = "CompletionValue = Rep"
				if strings.Contains(want, "Repeat(") {
					marker = "Repeat("
				}
			}
			return paint(v, marker)
		})
	}
	// The installed gopls spells its defaults with parameter names and types.
	// Keep literal oracles independent of the parser and returned occurrence plan.
	const accepted = "package journey\n\nvar CompletionValue = Repeat(prefix string, count int)\n"
	const firstEdit = "package journey\n\nvar CompletionValue = Repeat(\"\", count int)\n"
	const final = "package journey\n\nvar CompletionValue = Repeat(\"\", 2)\n"
	switch phase {
	case 0:
		input(tea.KeyPressMsg{Code: tea.KeyEsc})
		if err := do("file.open", map[string]any{"path": filepath.Join(m.root, "snippet.go")}); err != nil {
			return err
		}
		if err := m.await(func(v *controlVisualModel) error {
			source, current := v.App.EditorState.Editor.CurrentInsightSource()
			facts, ok := v.App.ws.LSPMgr().FileDiagnostics(filepath.Join(m.root, "snippet.go"))
			if !current || !ok || !facts.HasExactSource() || facts.Boundary.Source != source {
				return fmt.Errorf("snippet source has not reached its real provider")
			}
			return nil
		}); err != nil {
			return err
		}
		if !m.headless {
			position(2, 25, tea.KeyPressMsg{Code: tea.KeyEnd})
			return settled(lspVisualSnippet, false, "")
		}
		position(2, 25, tea.KeyPressMsg{Code: ' ', Mod: tea.ModCtrl})
		if err := m.await(func(v *controlVisualModel) error {
			if v.App.lsp.completion == nil || v.App.lsp.completion.screen == nil || v.App.lsp.completion.set == nil {
				return fmt.Errorf("gopls completion is not mounted")
			}
			for _, entry := range v.App.lsp.completion.set.Entries {
				item := entry.Insertion
				if strings.HasPrefix(item.Label, "Repeat") && item.Snippet != nil {
					if item.InsertText != "Repeat(prefix string, count int)" {
						return fmt.Errorf("unexpected real gopls primary insertion %q", item.InsertText)
					}
					return paint(v, "Repeat")
				}
			}
			return fmt.Errorf("gopls numeric plan did not traverse connected completion codec")
		}); err != nil {
			return err
		}
		m.action(func(app *App) tea.Cmd {
			if app.lsp.completion == nil || app.lsp.completion.screen == nil || app.lsp.completion.set == nil {
				return nil
			}
			for index, entry := range app.lsp.completion.set.Entries {
				item := entry.Insertion
				if strings.HasPrefix(item.Label, "Repeat") && item.Snippet != nil {
					for range index {
						app.Update(tea.KeyPressMsg{Code: tea.KeyDown})
					}
					if app.lsp.completion.screen.SelectedID() != entry.ID {
						return nil // observer reports failure; never patch native selection
					}
					_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
					return cmd
				}
			}
			return nil
		})
		return settled(accepted, true, "prefix string")
	case 1:
		if !m.headless {
			return settled(final, false, "")
		}
		input(tea.KeyPressMsg{Code: '"', Text: `"`})
		if err := settled(firstEdit, true, ""); err != nil {
			return err
		}
		input(tea.KeyPressMsg{Code: tea.KeyTab})
		if err := settled(firstEdit, true, "count int"); err != nil {
			return err
		}
		input(tea.KeyPressMsg{Code: '2', Text: "2"})
		if err := settled(final, true, ""); err != nil {
			return err
		}
		input(tea.KeyPressMsg{Code: tea.KeyTab})
		return settled(final, false, "")
	case 2:
		if !m.headless {
			return settled(lspVisualSnippet, false, "")
		}
		for _, step := range []struct{ text, selected string }{
			{firstEdit, "count int"}, {accepted, "prefix string"}, {lspVisualSnippet, ""},
		} {
			input(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
			if err := settled(step.text, false, step.selected); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown snippet phase")
	}
}

func lspVisualProcesses(root, executable string) ([]int, error) {
	rootInfo, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	executableInfo, err := os.Stat(executable)
	if err != nil {
		return nil, err
	}
	processes, err := process.Processes()
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, candidate := range processes {
		exe, err := candidate.Exe()
		if err != nil || exe == "" {
			continue
		}
		info, err := os.Stat(exe)
		if err != nil || !os.SameFile(executableInfo, info) {
			continue
		}
		cwd, err := candidate.Cwd()
		if err != nil || cwd == "" {
			continue
		}
		info, err = os.Stat(cwd)
		if err == nil && os.SameFile(rootInfo, info) {
			pids = append(pids, int(candidate.Pid))
		}
	}
	return pids, nil
}

// Retain the former no-server/settings fixture under an honest separate name.
func TestLSPSettingsVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_LSP_SETTINGS") != "1" {
		t.Skip("dedicated-terminal settings-only visual acceptance")
	}
	app, _ := newRealShellApp(t)
	model := &lspSettingsVisualModel{App: app}
	p := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(p)
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
}

type lspSettingsVisualModel struct{ captureShell }

func (m *lspSettingsVisualModel) Init() tea.Cmd { return tickCmd() }
func (m *lspSettingsVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF6:
			m.App.openApplicationSettings()
			fw := m.App.activeSettingsPage()
			if fw != nil {
				body := fw
				for i, category := range body.Model().Categories() {
					if category.Name == "Language Servers" {
						body.Model().SelectCategory(i)
						break
					}
				}
				body.SetModel(body.Model())
				if frame := settingsHostForTest(m.App, fw); frame != nil {
					frame.MarkLayout()
				}
				m.App.markSettingsChanged(fw)
			}
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
