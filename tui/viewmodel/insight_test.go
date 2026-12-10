package viewmodel

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/cell"
	"crude/tui/editor"
	"crude/tui/theme"
	"crude/types/insight"
	"crude/workspace"
)

func TestInsightThreeRenderedShellsEditAuthorUndoAndSave(t *testing.T) {
	for _, test := range []struct {
		path, comment, source, language string
	}{
		{"shared.py", "#", "value = 42\n", "Python"},
		{"shared.rs", "//", "pub fn answer() -> u32 { 42 }\n", "Rust"},
	} {
		t.Run(test.language, func(t *testing.T) {
			insightThreeRenderedShells(t, test.path, test.comment, test.source, test.language)
		})
	}
}

func insightThreeRenderedShells(t *testing.T, name, comment, source, language string) {
	t.Helper()
	runtime := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
		restrictFixture(t, w)
	})
	root := t.TempDir()
	path := filepath.Join(root, name)
	baseline := comment + " shared remark\n" + source
	if err := os.WriteFile(path, []byte(baseline), 0600); err != nil {
		t.Fatal(err)
	}
	shells := []remoteJourneyShell{
		newRemoteJourneyShell(t, runtime, root),
		newRemoteJourneyShell(t, runtime, root),
		newRemoteJourneyShell(t, runtime, root),
	}
	editors := make([]*editor.Editor, len(shells))
	for i, shell := range shells {
		editors[i] = liveTestOpen(t, shell.app, path)
		size := [][2]int{{160, 40}, {80, 24}, {120, 40}}[i]
		_, cmd := shell.app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		runAppCommand(t, shell.app, cmd)
	}
	shared := func(want string) bool {
		for i, ed := range editors {
			state, _ := ed.InsightStatus()
			if ed.Value() != want || state != insight.Current || shells[i].app.editor.live[ed].sync {
				return false
			}
		}
		return true
	}
	remoteJourneyUntil(t, shells, func() bool { return shared(baseline) })
	for i, shell := range shells {
		shell.app.View()
		if got := editors[i].LanguageName(); got != language {
			t.Fatalf("shell %d selected %q, want %q", i, got, language)
		}
		if bufferContainsPlain(shell.app.mainSurf.Buffer(), "Syntax shared") {
			t.Fatalf("shell %d exposed internal syntax status", i)
		}
		// Inspect the actual mounted editor region, not only its cached
		// result. The comment's columns follow the gutter and content inset,
		// so find its painted text on the first row instead of fixing them.
		buf, rect := shell.app.mainSurf.Buffer(), shell.app.editor.rect
		x := -1
		for col := rect.X + editors[i].GutterWidth(); col+len(comment)+1 < rect.X+rect.W; col++ {
			if buf.Get(col, rect.Y).Char == rune(comment[0]) && buf.Get(col+len(comment)+1, rect.Y).Char == 's' {
				x = col + len(comment) + 1
				break
			}
		}
		if x < 0 {
			t.Fatalf("shell %d did not paint the shared comment on its first row", i)
		}
		r, g, b, _ := theme.SyntaxPalette(shell.app.Theme, shell.app.editor.settings.SyntaxTheme).Colors.Code.Comment.RGBA()
		wantInk := cell.NewTrueColor(uint8(r>>8), uint8(g>>8), uint8(b>>8))
		if got := buf.Get(x, rect.Y); !got.FG.Equal(wantInk) {
			t.Fatalf("shell %d failed to paint shared native comment: %+v", i, got)
		}
	}
	input := func(index int, messages ...tea.Msg) {
		t.Helper()
		for _, msg := range messages {
			_, cmd := shells[index].app.Update(msg)
			runAppCommand(t, shells[index].app, cmd)
		}
	}
	a, b := comment+" author A\n", comment+" author B\n"
	input(0, tea.KeyPressMsg{Code: tea.KeyHome, Mod: tea.ModCtrl}, tea.PasteMsg{Content: a})
	remoteJourneyUntil(t, shells, func() bool { return shared(a + baseline) })
	input(1, tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl}, tea.PasteMsg{Content: b})
	remoteJourneyUntil(t, shells, func() bool { return shared(a + baseline + b) })
	input(0, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	remoteJourneyUntil(t, shells, func() bool { return shared(baseline + b) })
	input(1, tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	remoteJourneyUntil(t, shells, func() bool {
		return shared(baseline+b) && !editors[0].Modified() && !editors[1].Modified() && !editors[2].Modified()
	})
	disk, err := os.ReadFile(path)
	if err != nil || string(disk) != baseline+b {
		t.Fatalf("canonical save lost the other author: %q %v", disk, err)
	}
	for _, shell := range shells {
		shell.app.View()
		if bufferContainsPlain(shell.app.mainSurf.Buffer(), "Syntax shared") {
			t.Fatal("save exposed internal syntax status")
		}
	}
}

func TestInsightPreMountAckAndStaleWorkspaceFence(t *testing.T) {
	app := newFullTestApp(t)
	acknowledged := 0
	valid := true
	message := shellport.DocumentInsightMsg{
		Owner: app.ws,
		View:  insight.DocumentInsight{DocumentID: "not-mounted-yet", Generation: "core", Version: 1, Revision: 1, State: insight.Pending},
		Valid: func() bool { return valid },
		Done: func(err error) {
			if err != nil {
				t.Error(err)
			}
			acknowledged++
		},
	}
	_, cmd := app.Update(message)
	runAppCommand(t, app, cmd)
	if acknowledged != 1 || len(app.lsp.pendingInsights) != 1 {
		t.Fatal("pre-mount insight stalled the independent push stream")
	}
	valid = false
	runAppCommand(t, app, app.drainLiveEditorCommands())
	if len(app.lsp.pendingInsights) != 0 {
		t.Fatal("expired open token retained a deferred insight")
	}
	message.Owner = nil
	message.Done = func(err error) {
		if err == nil {
			t.Error("foreign workspace insight was acknowledged as installed")
		}
	}
	app.Update(message)
	if len(app.lsp.pendingInsights) != 0 {
		t.Fatal("foreign workspace cached an analysis result")
	}
}

func TestInsightCoverageDoesNotMeanNoCompilerErrors(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
		// Syntax needs no execution grant. Keep this syntax-only fixture
		// restricted instead of probing language servers installed on the host.
		restrictFixture(t, w)
	})
	root := t.TempDir()
	path := filepath.Join(root, "unknown.cr")
	if err := os.WriteFile(path, []byte("puts \"unknown language\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, runtime, root)
	ed := liveTestOpen(t, shell.app, path)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		state, _ := ed.InsightStatus()
		return state == insight.Unsupported
	})
	shell.app.View()
	_, metrics, _ := shell.app.activeHeaderContext()
	if metrics != "Restricted mode" {
		t.Fatalf("unsupported native syntax must retain the real execution status, got %q", metrics)
	}
}
