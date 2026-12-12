package viewmodel

import (
	"context"
	"crude/internal/fileuri"
	"crude/types/insight"
	"crude/types/setting"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
)

// Sequential scripts/tuishot.sh captures use a prebuilt test binary,
// CRUDE_VISUAL_AUTOMATIC_SIGNATURE=1,
// CRUDE_ARGS=-test.run=^TestAutomaticSignatureVisualAcceptance$, and optionally
// CRUDE_AUTOMATIC_SIGNATURE_VISUAL_RESULT=/absolute/evidence.txt.
// Use COLS=160 ROWS=40, then (after that window closes) COLS=80 ROWS=24.
//
// External driver (wait for F3 SETUP):
// key:F3 sleep:3
// key:ctrl+End key:Up key:End key:F4
// 'type:(' key:F4
// type:x key:F4
// key:ctrl+space key:F4
// key:Escape key:F4
// key:comma key:F4
// key:Escape key:F4
// key:alt+i key:F4
// key:shift+Right key:F4
// key:Escape key:Escape key:F4 quit:F9
//
// F3 sets up. F4 only observes; no requests, edits, caret setters or focus repair.
func TestAutomaticSignatureVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_AUTOMATIC_SIGNATURE") != "1" {
		t.Skip("dedicated-terminal installed-gopls automatic parameter-help acceptance")
	}
	runAutomaticSignatureVisual(t, false, 0, 0)
}

func TestAutomaticSignatureVisualHeadless(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {80, 24}} {
		if !t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			runAutomaticSignatureVisual(t, true, size[0], size[1])
		}) {
			return
		}
	}
}

const automaticSignatureVisualSource = "package journey\n\nvar _ = join\n"
const automaticSignatureVisualOpen = "package journey\n\nvar _ = join()\n"
const automaticSignatureVisualArg = "package journey\n\nvar _ = join(x)\n"
const automaticSignatureVisualComma = "package journey\n\nvar _ = join(x,)\n"
const automaticSignatureVisualLib = "package journey\n\n// join returns the AUTOMATIC_SIGNATURE_NATIVE_SENTINEL first value.\nfunc join(first string, count int) string { return first }\n\nvar x = \"literal native argument\"\nvar xray = \"another literal argument\"\n"
const automaticSignatureVisualMod = "module journey\n\ngo 1.22\n"
const automaticSignatureVisualDraft = "Private automatic parameter draft stays unsent."
const automaticSignatureVisualLabel = "join(first string, count int) string"

type automaticSignatureVisualModel struct {
	*featureVisualModel
	retained   *workspace.Workspace
	phase      int
	executable string
	tracePath  string
	pids       []int
	transcript strings.Builder
	initial    insight.Source
	last       insight.Source
	settings   setting.LSP
	trust      setting.WorkspaceAnalysis
	reader     *richReader
}

type automaticSignatureVisualDone struct {
	phase int
	err   error
}

func runAutomaticSignatureVisual(t *testing.T, headless bool, width, height int) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("exact provider process ownership oracle requires Linux /proc")
	}
	executable, err := visualGoplsPath()
	if err != nil {
		t.Fatalf("installed real gopls required: %v", err)
	}
	version, err := exec.Command(executable, "version").CombinedOutput()
	if err != nil || !strings.Contains(string(version), "golang.org/x/tools/gopls") {
		t.Fatalf("installed real gopls version: %s %v", version, err)
	}
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CRUDE_HOME", home)
	sources := map[string]string{
		"go.mod": automaticSignatureVisualMod, "source.go": automaticSignatureVisualSource,
		"lib.go": automaticSignatureVisualLib,
	}
	for name, text := range sources {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	tracePath := filepath.Join(home, "gopls-automatic-signature-rpc.log")
	var retained *workspace.Workspace
	coreRuntime := remoteJourneyRuntime(t, "http://127.0.0.1:1", func(w *workspace.Workspace) {
		retained = w
		settings := w.AppDefaults()
		settings.LSP = setting.DefaultLSP()
		settings.LSP.AutoDetect, settings.LSP.AutoComplete = false, false
		settings.LSP.Languages = map[string]setting.LSPLanguage{"go": {
			Enabled: true, Command: executable, Args: []string{"serve", "-rpc.trace", "-logfile=" + tracePath},
			RootMarkers: []string{"go.mod"},
			Environment: map[string]string{
				"HOME": home, "GOROOT": strings.TrimSpace(string(goroot)), "GOPATH": filepath.Join(home, "go"),
				"GOCACHE": filepath.Join(home, "cache"), "GOENV": "off", "GOPROXY": "off",
				"GOSUMDB": "off", "GOTOOLCHAIN": "local",
			},
		}}
		w.SetAppDefaults(settings)
		grantSemanticFixture(t, w)
	})
	shell := newRemoteJourneyShell(t, coreRuntime, root)
	remoteJourneyCreate(t, shell)
	m := &automaticSignatureVisualModel{
		featureVisualModel: &featureVisualModel{
			controlVisualModel: &controlVisualModel{
				captureShell: captureShell{App: shell.app}, runtime: coreRuntime, root: root, path: filepath.Join(root, "source.go"),
				ctx: t.Context(), completed: map[int]bool{},
			},
			settled: make(chan struct{}, 1), resultPath: os.Getenv("CRUDE_AUTOMATIC_SIGNATURE_VISUAL_RESULT"),
		},
		retained: retained, executable: executable, tracePath: tracePath,
	}
	defer func() {
		if len(m.pids) == 0 {
			if observed, err := lspVisualProcesses(root, executable); err == nil {
				m.pids = observed
			}
		}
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
		remaining, processErr := lspVisualProcesses(root, executable)
		joined := processErr == nil && len(m.pids) > 0 && len(remaining) == 0
		if !joined {
			t.Errorf("automatic parameter provider join unproven: started=%v remaining=%v err=%v", m.pids, remaining, processErr)
		}
		if err := m.recordAutomaticSignature(fmt.Sprintf("AUTOMATIC_SIGNATURE_PROVIDER_JOIN started=%v remaining=%v joined=%t err=%v",
			m.pids, remaining, joined, processErr)); err != nil {
			t.Error(err)
		}
		for name, want := range sources {
			got, err := os.ReadFile(filepath.Join(root, name))
			if err != nil || string(got) != want {
				t.Errorf("native unsaved journey changed disk %s: %q err=%v", name, got, err)
			}
		}
		if t.Failed() {
			if data, err := os.ReadFile(tracePath); err == nil {
				if len(data) > 16<<10 {
					data = data[len(data)-(16<<10):]
				}
				t.Logf("private installed-gopls RPC tail:\n%s", data)
			}
		} else if err := m.recordAutomaticSignature("AUTOMATIC_SIGNATURE_VISUAL_SUCCESS native delimiters; argument continuity; coexisting completion; first/second parameters; passive caret card; Escape; selectable Alt+I reader; exact unsaved edits; unchanged disk/draft; joined local framed core"); err != nil {
			t.Error(err)
		}
		t.Log(m.transcript.String())
	}()
	if err := m.recordAutomaticSignature(fmt.Sprintf("AUTOMATIC_SIGNATURE_PROVIDER %s executable=%s viewport=%dx%d fixture=%s path=%s diskSHA256=%x trace=%s",
		strings.TrimSpace(string(version)), executable, width, height, root, m.path, sha256.Sum256([]byte(automaticSignatureVisualSource)), tracePath)); err != nil {
		t.Fatal(err)
	}
	opts := []tea.ProgramOption{tea.WithWidthMethod(ansi.GraphemeWidth)}
	if headless {
		opts = append(opts, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutRenderer(), tea.WithWindowSize(width, height))
	}
	program := tea.NewProgram(m, opts...)
	m.program = program
	m.App.SetProgram(program)
	pumpCtx, stopPump := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	defer func() {
		stopPump()
		workers.Wait()
	}()
	workers.Go(func() {
		for {
			select {
			case msg := <-shell.fifo:
				program.Send(msg)
			case <-pumpCtx.Done():
				return
			}
		}
	})
	m.App.ws.(shellport.ShellControl).StartShellControl()
	if headless {
		workers.Go(func() {
			m.driveAutomaticSignatureVisual(pumpCtx)
		})
	}
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if m.failure != nil {
		if err := m.recordAutomaticSignature("AUTOMATIC_SIGNATURE_VISUAL_BLOCKED " + m.failure.Error()); err != nil {
			t.Error(err)
		}
		t.Fatal(m.failure)
	}
	if m.phase != 11 {
		t.Fatalf("automatic parameter observations incomplete: %d/11", m.phase)
	}
	if m.App.rootHost.HasPointerCapture() {
		t.Error("automatic parameter journey left pointer capture armed")
	}
}

func (m *automaticSignatureVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case controlVisualCheck:
		v.reply <- v.check(m.controlVisualModel)
		return m, nil
	case automaticSignatureVisualDone:
		m.busy = false
		if v.err != nil {
			m.failure = fmt.Errorf("automatic signature boundary %d: %w", v.phase, v.err)
			return m, tea.Quit
		}
		m.phase = v.phase + 1
		select {
		case m.settled <- struct{}{}:
		default:
		}
		return m, nil
	case tea.KeyPressMsg:
		if v.Code == tea.KeyF9 && !m.busy {
			return m, tea.Quit
		}
		if v.Code == tea.KeyF3 || v.Code == tea.KeyF4 {
			if m.busy || v.Code == tea.KeyF3 && m.phase != 0 || v.Code == tea.KeyF4 && (m.phase == 0 || m.phase >= 11) {
				return m, nil
			}
			m.busy = true
			phase := m.phase
			return m, func() tea.Msg {
				return automaticSignatureVisualDone{phase, m.observeAutomaticSignature(phase)}
			}
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}

func (m *automaticSignatureVisualModel) driveAutomaticSignatureVisual(ctx context.Context) {
	send := func(code rune, mod tea.KeyMod) { m.program.Send(tea.KeyPressMsg{Code: code, Mod: mod}) }
	observe := func(code rune) bool {
		send(code, 0)
		select {
		case <-m.settled:
			return true
		case <-ctx.Done():
			return false
		}
	}
	if !observe(tea.KeyF3) {
		return
	}
	send(tea.KeyEnd, tea.ModCtrl)
	send(tea.KeyUp, 0)
	send(tea.KeyEnd, 0)
	if !observe(tea.KeyF4) {
		return
	}
	for _, r := range "(x" {
		m.program.Send(tea.KeyPressMsg{Code: r, Text: string(r)})
		if !observe(tea.KeyF4) {
			return
		}
	}
	send(' ', tea.ModCtrl)
	if !observe(tea.KeyF4) {
		return
	}
	send(tea.KeyEscape, 0)
	if !observe(tea.KeyF4) {
		return
	}
	m.program.Send(tea.KeyPressMsg{Code: ',', Text: ","})
	if !observe(tea.KeyF4) {
		return
	}
	send(tea.KeyEscape, 0)
	if !observe(tea.KeyF4) {
		return
	}
	send('i', tea.ModAlt)
	if !observe(tea.KeyF4) {
		return
	}
	send(tea.KeyRight, tea.ModShift)
	if !observe(tea.KeyF4) {
		return
	}
	send(tea.KeyEscape, 0) // Native text selection, then the reader itself.
	send(tea.KeyEscape, 0)
	if !observe(tea.KeyF4) {
		return
	}
	send(tea.KeyF9, 0)
}

func (m *automaticSignatureVisualModel) recordAutomaticSignature(line string) error {
	fmt.Fprintln(&m.transcript, line)
	return m.evidence(line)
}

// Only F3 may dispatch setup actions.
func (m *automaticSignatureVisualModel) setupAutomaticSignature() error {
	if err := m.connect(); err != nil {
		return err
	}
	m.program.Send(tea.KeyPressMsg{Code: 'P', Text: automaticSignatureVisualDraft})
	if err := m.await(func(v *controlVisualModel) error {
		if v.App.composer.input.Value() != automaticSignatureVisualDraft {
			return fmt.Errorf("ordinary fixture draft input not retained: %q", v.App.composer.input.Value())
		}
		return nil
	}); err != nil {
		return err
	}
	for _, setup := range []struct {
		id string
		in map[string]any
	}{
		{"file.open", map[string]any{"path": m.path}},
		{"tree.set_visible", map[string]any{"visible": false}},
	} {
		if _, err := m.execute(setup.id, setup.in, nil); err != nil {
			return err
		}
	}
	if err := m.await(func(v *controlVisualModel) error {
		ed := v.App.EditorState.Editor
		source, ready := ed.CurrentInsightSource()
		if !ready || !v.App.ws.LSPMgr().ServerReady() || v.App.focusTarget() != FocusEditor ||
			ed.Value() != automaticSignatureVisualSource || ed.Modified() || ed.HasSelection() ||
			ed.DocumentState().PendingEdits != 0 || source.Kind != "canonical" || source.Path != m.path ||
			source.DocumentID == "" || source.Lifetime == "" || source.WorkspaceGeneration == "" {
			return fmt.Errorf("fixture lacks focused, acknowledged literal source and ready installed provider")
		}
		if v.App.lsp.signature != nil || v.App.overlayHost.IsOpen(signatureHelpID) {
			return fmt.Errorf("opening a source file fabricated parameter help")
		}
		m.initial, m.last = source, source
		m.settings = setting.CloneLSP(v.App.ws.LSPMgr().Settings())
		m.trust = m.retained.LoadAppSettings().Analysis
		return featureVisualPaint(v, "var _ = join")
	}); err != nil {
		return err
	}
	pids, err := lspVisualProcesses(m.root, m.executable)
	if err != nil || len(pids) == 0 {
		return fmt.Errorf("installed provider ownership missing: pids=%v err=%v", pids, err)
	}
	m.pids = pids
	snapshot, err := m.retained.LiveDocuments.Snapshot(m.initial.DocumentID)
	if err != nil || snapshot.Revision != m.initial.Revision || string(snapshot.Text) != automaticSignatureVisualSource {
		return fmt.Errorf("initial canonical source mismatch: %+v err=%v", snapshot, err)
	}
	return m.recordAutomaticSignature(fmt.Sprintf("F3 SETUP pids=%v source=%+v draftSHA256=%x; next native Ctrl+End Up End; F4 is read-only",
		pids, m.initial, sha256.Sum256([]byte(automaticSignatureVisualDraft))))
}

func (m *automaticSignatureVisualModel) observeAutomaticSignature(phase int) error {
	if phase == 0 {
		return m.setupAutomaticSignature()
	}
	wantText, wantCol, requests := automaticSignatureVisualComma, 15, 3
	switch phase {
	case 1:
		wantText, wantCol, requests = automaticSignatureVisualSource, 12, 0
	case 2:
		wantText, wantCol, requests = automaticSignatureVisualOpen, 13, 1
	case 3, 4, 5:
		wantText, wantCol, requests = automaticSignatureVisualArg, 14, 2
	case 8, 9, 10:
		requests = 4
	}
	var observed insight.Source
	var editorRevision uint64
	var help insight.LSPSignatureHelp
	var paint string
	var caretX, caretY, cardX, cardY, cardW, cardH int
	if err := m.await(func(v *controlVisualModel) error {
		ed := v.App.EditorState.Editor
		source, ready := ed.CurrentInsightSource()
		line, col := ed.LSPCursorPosition()
		if !ready || source.Kind != "canonical" || source.Path != m.path ||
			source.DocumentID != m.initial.DocumentID || source.Lifetime != m.initial.Lifetime ||
			source.WorkspaceGeneration != m.initial.WorkspaceGeneration ||
			ed.Value() != wantText || ed.Modified() != (phase >= 2) ||
			ed.DocumentState().PendingEdits != 0 || ed.HasSelection() || line != 2 || col != wantCol ||
			v.App.composer.input.Value() != automaticSignatureVisualDraft || len(v.App.EditorState.Tabs) != 1 || !ed.IsOpen() {
			return fmt.Errorf("native source/caret/draft/tab mismatch: ready=%t source=%+v revision=%d text=%q modified=%t pending=%d caret=%d:%d draft=%q tabs=%d",
				ready, source, ed.Revision(), ed.Value(), ed.Modified(), ed.DocumentState().PendingEdits,
				line, col, v.App.composer.input.Value(), len(v.App.EditorState.Tabs))
		}
		mutated := phase == 2 || phase == 3 || phase == 6
		if mutated && source.Revision <= m.last.Revision || !mutated && source != m.last {
			return fmt.Errorf("native source revision failed to advance only for literal edits: previous=%+v now=%+v", m.last, source)
		}
		if !reflect.DeepEqual(v.App.ws.LSPMgr().Settings(), m.settings) ||
			!reflect.DeepEqual(m.retained.LoadAppSettings().Analysis, m.trust) {
			return fmt.Errorf("native feature journey changed trust/master/provider settings")
		}
		paint = ansi.Strip(v.View().RenderContent())
		automatic := phase >= 2 && phase <= 6
		shown := automatic || phase == 8 || phase == 9
		state := v.App.lsp.signature
		if !shown {
			if state != nil || v.App.lsp.signatureIntent != nil || v.App.overlayHost.IsOpen(signatureHelpID) ||
				v.App.focusedPopup() != nil || v.App.focusTarget() != FocusEditor ||
				strings.Contains(paint, "Parameter information") || strings.Contains(paint, "Alt+I details") {
				return fmt.Errorf("ordinary input/Escape retained help or stole editor focus:\n%s", paint)
			}
			if !strings.Contains(paint, strings.TrimSpace(strings.TrimPrefix(wantText, "package journey\n\n"))) {
				return fmt.Errorf("native edited source not painted:\n%s", paint)
			}
		} else {
			if state == nil || !state.shown || state.result == nil || state.result.err != nil ||
				state.automatic != automatic || state.source != source || state.editor != ed ||
				state.path != m.path || state.revision != ed.Revision() || state.line != 2 || state.col != wantCol ||
				!v.App.overlayHost.IsOpen(signatureHelpID) {
				caps := v.App.ws.LSPMgr().AssistanceCapabilities(m.path)
				contextOwner, contextGeneration := v.App.ws.LSPMgr().ContextCursor(m.path)
				detail := "no request state"
				if state != nil {
					detail = fmt.Sprintf("shown=%t automatic=%t sameSource=%t caret=%d:%d revision=%d/%d open=%t",
						state.shown, state.automatic, state.source == source, state.line, state.col, state.revision, ed.Revision(),
						v.App.overlayHost.IsOpen(signatureHelpID))
					if state.result != nil && state.result.err != nil {
						detail += " error=" + state.result.err.Error()
					}
				}
				return fmt.Errorf("native delimiter/Alt+I has no exact-source installed reader: %s; intent=%t "+
					"fileSignatureHelp=%t triggers=%q producer=%q fileContext=%s/%d synchronized=%t",
					detail, v.App.lsp.signatureIntent != nil, caps.SignatureHelp, caps.SignatureTriggers, caps.Producer.InstanceID,
					contextOwner, contextGeneration, caps.MatchesSynchronizedSource(source, contextGeneration))
			}
			help = state.result.help
			b := help.Boundary
			owner, generation := v.App.ws.LSPMgr().ContextCursor("")
			if b.Source != source || b.Source.WorkspaceGeneration != owner ||
				b.Context.Generation != generation || b.Context.ID == "" || b.Context.Root != m.root ||
				b.Producer.Provider != m.executable || b.Producer.InstanceID == "" ||
				b.Producer.ToolIdentity != "launch-config:"+b.Context.ID || len(b.Context.UnknownInputs) == 0 {
				return fmt.Errorf("answer lost source/provider/context qualification: %+v cursor=%s/%d", b, owner, generation)
			}
			active := 1
			if phase >= 2 && phase <= 5 {
				active = 0
			}
			if len(help.Signatures) != 1 || help.ActiveSignature != 0 {
				return fmt.Errorf("real provider signature count/selection: %+v", help)
			}
			sig := help.Signatures[0]
			if sig.Label != automaticSignatureVisualLabel || sig.ActiveParameter != active ||
				len(sig.Parameters) != 2 || sig.Parameters[0].Label != "first string" || sig.Parameters[1].Label != "count int" {
				return fmt.Errorf("literal real-gopls signature/first/second parameter mismatch: %+v", sig)
			}
			fw := v.App.overlayHost.Window(signatureHelpID)
			frame, ok := fw.Content.(*ui.WindowFrameWidget)
			if !ok {
				return fmt.Errorf("parameter reader is not a shared WindowFrame")
			}
			reader, ok := frame.Body().(*richReader)
			if !ok {
				return fmt.Errorf("parameter reader has no native text body")
			}
			area := reader
			if !strings.Contains(area.Text(), automaticSignatureVisualLabel) ||
				!strings.Contains(area.Text(), fmt.Sprintf("Active parameter %d of 2: %s", active+1, []string{"first string", "count int"}[active])) {
				return fmt.Errorf("actual mounted native TextArea lost literal provider parameter")
			}
			for _, marker := range []string{automaticSignatureVisualLabel, "Parameter information",
				fmt.Sprintf("Active parameter %d of 2:", active+1)} {
				if !strings.Contains(paint, marker) {
					return fmt.Errorf("native frame lacks %q:\n%s", marker, paint)
				}
			}
			rect, mounted := v.App.rootHost.ScreenRect(v.App.editor.screen.ID())
			if !mounted || rect.Empty() {
				return fmt.Errorf("reader source editor is not mounted")
			}
			caretX, caretY = ed.CursorScreenPosition(rect.X, rect.Y)
			cardX, cardY = fw.Position()
			cardW, cardH = fw.Size()
			if cardX > caretX || cardX+cardW <= caretX ||
				(phase != 4 && cardY != caretY+1 && cardY+cardH != caretY && cardY+cardH+1 != caretY) ||
				cardX < 0 || cardY < 0 || cardX+cardW > v.App.width || cardY+cardH > v.App.height {
				return fmt.Errorf("reader detached from painted source caret: caret=%d,%d card=%d,%d %dx%d shell=%dx%d",
					caretX, caretY, cardX, cardY, cardW, cardH, v.App.width, v.App.height)
			}
			if automatic {
				if v.App.focusedPopup() != nil || v.App.focusTarget() != FocusEditor || area.HasActiveSelection() {
					return fmt.Errorf("automatic card captured input instead of remaining passive")
				}
			} else {
				if v.App.focusedPopup() != fw || !strings.Contains(area.Text(), "AUTOMATIC_SIGNATURE_NATIVE_SENTINEL") {
					return fmt.Errorf("Alt+I did not focus full qualified provider reader")
				}
				if phase == 8 {
					m.reader = area
				} else if area != m.reader || !area.HasActiveSelection() {
					return fmt.Errorf("native shifted arrow did not select the explicit reader")
				}
			}
		}
		if phase == 4 {
			suggestions := v.App.overlayHost.Window(ui.OverlayCompletion)
			if v.App.lsp.completion == nil || !v.App.lsp.completion.shown || suggestions == nil || !strings.Contains(paint, "xray") {
				return fmt.Errorf("native Ctrl+Space did not show real argument suggestions beside parameter help:\n%s", paint)
			}
			x, y := suggestions.Position()
			w, h := suggestions.Size()
			if x < cardX+cardW && cardX < x+w && y < cardY+cardH && cardY < y+h {
				return fmt.Errorf("native suggestions cover parameter information: completion=%d,%d %dx%d signature=%d,%d %dx%d",
					x, y, w, h, cardX, cardY, cardW, cardH)
			}
		} else if v.App.lsp.completion != nil || v.App.overlayHost.IsOpen(ui.OverlayCompletion) {
			return fmt.Errorf("completion survived its own native Escape")
		}
		observed, editorRevision = source, ed.Revision()
		return nil
	}); err != nil {
		return err
	}
	snapshot, err := m.retained.LiveDocuments.Snapshot(observed.DocumentID)
	if err != nil || snapshot.Revision != observed.Revision || string(snapshot.Text) != wantText {
		return fmt.Errorf("canonical unsaved source differs from native literal edit: source=%+v snapshot=%+v err=%v", observed, snapshot, err)
	}
	if err := m.verifyAutomaticSignatureTrace(requests); err != nil {
		return err
	}
	raw, err := json.Marshal(help)
	if err != nil {
		return err
	}
	m.last = observed
	return m.recordAutomaticSignature(fmt.Sprintf("F4 VERIFIED phase=%d source=%+v editorRevision=%d canonicalRevision=%d sourceUTF16=2:%d sourceByte=%d canonicalSHA256=%x requests=%d caret=%d,%d card=%d,%d %dx%d draftUnchanged=true\nRESULT %s\nFRAME\n%s",
		phase, observed, editorRevision, snapshot.Revision, wantCol, len("package journey\n\n")+wantCol,
		sha256.Sum256([]byte(wantText)), requests, caretX, caretY, cardX, cardY, cardW, cardH, raw, paint))
}

type automaticSignatureTraceEvent struct {
	offset int
	raw    json.RawMessage
}

func automaticSignatureTraceEvents(trace, marker, field string) ([]automaticSignatureTraceEvent, error) {
	var events []automaticSignatureTraceEvent
	for offset := 0; ; {
		index := strings.Index(trace[offset:], marker)
		if index < 0 {
			return events, nil
		}
		index += offset
		value := strings.Index(trace[index:], field)
		if value < 0 {
			return nil, fmt.Errorf("installed provider trace lacks %s after %s", field, marker)
		}
		var raw json.RawMessage
		if err := json.NewDecoder(strings.NewReader(trace[index+value+len(field):])).Decode(&raw); err != nil {
			return nil, fmt.Errorf("original provider trace %s: %w", marker, err)
		}
		events = append(events, automaticSignatureTraceEvent{index, raw})
		offset = index + len(marker)
	}
}

func (m *automaticSignatureVisualModel) verifyAutomaticSignatureTrace(count int) error {
	f, err := os.Open(m.tracePath)
	if err != nil {
		return err
	}
	data, readErr := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	closeErr := f.Close()
	if readErr != nil {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if len(data) > 1<<20 {
		return fmt.Errorf("private signature RPC trace exceeded 1 MiB observation bound")
	}
	trace := string(data)
	requests, err := automaticSignatureTraceEvents(trace, "request 'textDocument/signatureHelp -", "Params: ")
	if err != nil {
		return err
	}
	responses, err := automaticSignatureTraceEvents(trace, "response 'textDocument/signatureHelp -", "Result: ")
	if err != nil {
		return err
	}
	if len(requests) != count || len(responses) != count {
		return fmt.Errorf("ordinary native input signature request/response count=%d/%d want=%d (observer must not request help)",
			len(requests), len(responses), count)
	}
	changes, err := automaticSignatureTraceEvents(trace, "notification 'textDocument/didChange", "Params: ")
	if err != nil {
		return err
	}
	// These three literal edits are independent of Crude's range builder. The
	// installed provider negotiates incremental sync; each signature request
	// must follow the exact edits it needs, never a synthesized full update.
	type position struct{ Line, Character int }
	edits := [...]struct {
		column int
		text   string
	}{{12, "()"}, {13, "x"}, {14, ","}}
	uri := fileuri.FromPath(m.path)
	applied, nextChange, wireVersion := 0, 0, 0
	for i, request := range requests {
		wantCol, wantActive := 15, 1
		switch i {
		case 0:
			wantCol, wantActive = 13, 0
		case 1:
			wantCol, wantActive = 14, 0
		}
		var params struct {
			TextDocument struct{ URI string } `json:"textDocument"`
			Position     position             `json:"position"`
		}
		if err := json.Unmarshal(request.raw, &params); err != nil {
			return err
		}
		if params.TextDocument.URI != uri || params.Position != (position{2, wantCol}) {
			return fmt.Errorf("original request not at literal typed call: %s", request.raw)
		}
		for nextChange < len(changes) && changes[nextChange].offset < request.offset {
			raw := changes[nextChange].raw
			nextChange++
			var change struct {
				TextDocument struct {
					URI     string `json:"uri"`
					Version int    `json:"version"`
				} `json:"textDocument"`
				ContentChanges []struct {
					Text  string                         `json:"text"`
					Range *struct{ Start, End position } `json:"range"`
				} `json:"contentChanges"`
			}
			if err := json.Unmarshal(raw, &change); err != nil {
				return err
			}
			if change.TextDocument.URI != uri {
				continue
			}
			if applied >= len(edits) || len(change.ContentChanges) != 1 || change.TextDocument.Version <= wireVersion {
				return fmt.Errorf("unexpected or out-of-order signature source update: %s", raw)
			}
			want, got := edits[applied], change.ContentChanges[0]
			at := position{2, want.column}
			if got.Range == nil || got.Range.Start != at || got.Range.End != at || got.Text != want.text {
				return fmt.Errorf("original incremental signature source update: want %q at %+v, got %s", want.text, at, raw)
			}
			applied++
			wireVersion = change.TextDocument.Version
		}
		if want := min(i+1, len(edits)); applied != want {
			return fmt.Errorf("before original signature request %d: provider got %d exact edits, want %d", i+1, applied, want)
		}
		var response struct {
			Signatures []struct {
				Label           string                            `json:"label"`
				Parameters      []struct{ Label json.RawMessage } `json:"parameters"`
				ActiveParameter *int                              `json:"activeParameter"`
			} `json:"signatures"`
			ActiveSignature int `json:"activeSignature"`
			ActiveParameter int `json:"activeParameter"`
		}
		if err := json.Unmarshal(responses[i].raw, &response); err != nil {
			return err
		}
		if len(response.Signatures) != 1 || response.ActiveSignature != 0 ||
			response.Signatures[0].Label != automaticSignatureVisualLabel || len(response.Signatures[0].Parameters) != 2 {
			return fmt.Errorf("independent original gopls signature differs: %s", responses[i].raw)
		}
		active := response.ActiveParameter
		if override := response.Signatures[0].ActiveParameter; override != nil {
			active = *override
		}
		if active != wantActive {
			return fmt.Errorf("original provider active parameter=%d want=%d: %s", active, wantActive, responses[i].raw)
		}
		for p, parameter := range response.Signatures[0].Parameters {
			// Literal ASCII fixture UTF-16 spans.
			wantLabel := []string{"first string", "count int"}[p]
			wantSpan := [][2]int{{5, 17}, {19, 28}}[p]
			var label string
			if json.Unmarshal(parameter.Label, &label) == nil {
				if label != wantLabel {
					return fmt.Errorf("original parameter label=%q want=%q", label, wantLabel)
				}
			} else {
				var span [2]int
				if err := json.Unmarshal(parameter.Label, &span); err != nil || span != wantSpan {
					return fmt.Errorf("original parameter span=%s want=%v err=%v", parameter.Label, wantSpan, err)
				}
			}
		}
		if err := m.recordAutomaticSignature(fmt.Sprintf("GOPLS_ORIGINAL request=%d sourceWireVersion=%d sourceUTF16=2:%d standardResponseVersion=unreported\nPARAMS %s\nRESPONSE %s",
			i+1, wireVersion, wantCol, request.raw, responses[i].raw)); err != nil {
			return err
		}
	}
	return nil
}
