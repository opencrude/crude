package viewmodel

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/lsp/lspclient"
	"crude/lsp/lspclient/lspclienttest"
	"crude/tui/screens/problems"
	"crude/tui/screens/termdock"
	"crude/types/setting"
	"crude/workspace"
)

func TestClosedGoProblemsConnected(t *testing.T) {
	shell, path := closedGoProblems(t)
	fixed := "package fixture\nimport \"fmt\"\nfunc Report() { fmt.Printf(\"%s\", \"text\") }\n"
	if err := os.WriteFile(path, []byte(fixed), 0o600); err != nil {
		t.Fatal(err)
	}
	remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 25*time.Second, func() bool {
		node := shell.app.Tree.Model.NodeByPath(path)
		return node != nil && node.DiagWarnings == 0 && len(shell.app.problemsModel().Problems) == 0
	})
	if len(shell.app.EditorState.Tabs) != 0 {
		t.Fatal("workspace analysis opened an editor")
	}
}

// Exercise the installed providers in one workspace: two Go module roots
// and a separate Python configuration, with enough slots for just those roots.
func TestInstalledPolyglotWorkspaceReportsEachRootBeforeOpeningFiles(t *testing.T) {
	if testing.Short() {
		t.Skip("starts installed language servers")
	}
	for _, server := range []string{"gopls", "pyright-langserver"} {
		if _, err := exec.LookPath(server); err != nil {
			t.Skip(server + " is not installed")
		}
	}
	root := t.TempDir()
	goName, nestedName, pythonName := "main.go", "tools/tool.go", "python/broken.py"
	files := map[string]string{
		"go.mod": "module example.org/main\n\ngo 1.22\n", goName: "package main\nimport \"fmt\"\nfunc main(){fmt.Printf(\"%d\", \"text\")}\n",
		"tools/go.mod": "module example.org/tools\n\ngo 1.22\n", nestedName: "package tools\nvar X int = \"wrong\"\n",
		"python/pyrightconfig.json": "{}", pythonName: "value: int = 'wrong'\n",
	}
	for name, text := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rt := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
		cfg := w.AppDefaults()
		cfg.LSP = setting.DefaultLSP()
		cfg.LSP.ProjectCheck, cfg.LSP.MaxServers = setting.ProjectCheckAlways, 3
		w.SetAppDefaults(cfg)
		grantSemanticFixture(t, w)
	})
	shell := newRemoteJourneyShell(t, rt, root)
	remoteJourneyCreate(t, shell)
	shell.app.toggleWorkspacePanel(termdock.PanelProblems)
	severityAt := func(name string, severity problems.Severity) bool {
		path := filepath.Join(root, name)
		return slices.ContainsFunc(shell.app.problemsModel().Problems, func(problem problems.Problem) bool {
			return problem.Path == path && problem.Severity == severity
		})
	}
	remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 45*time.Second, func() bool {
		return severityAt(goName, problems.Warning) && severityAt(nestedName, problems.Error) && severityAt(pythonName, problems.Error)
	})
	fixed := "package main\nimport \"fmt\"\nfunc main(){fmt.Printf(\"%s\", \"text\")}\n"
	if err := os.WriteFile(filepath.Join(root, goName), []byte(fixed), 0o600); err != nil {
		t.Fatal(err)
	}
	remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 25*time.Second, func() bool {
		return !severityAt(goName, problems.Warning) && severityAt(nestedName, problems.Error) && severityAt(pythonName, problems.Error)
	})
	if len(shell.app.EditorState.Tabs) != 0 {
		t.Fatal("workspace analysis opened a tab")
	}
}

func TestClosedGoProblemsNativeCapture(t *testing.T) {
	if os.Getenv("CRUDE_CAPTURE_CLOSED_GO") != "1" {
		t.Skip("requires tuishot")
	}
	shell, _ := closedGoProblems(t)
	program := tea.NewProgram(&nativeLSPCapture{App: shell.app})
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
	if !hasClosedGoWarning(shell.app.problemsModel()) || len(shell.app.EditorState.Tabs) != 0 {
		t.Fatal("capture lost the unopened Go warning")
	}
}

type mixedProblemsRuntime struct{ lspclient.Runtime }

func (r mixedProblemsRuntime) NewClient(spec setting.LSPServerSpec, root string, admit func() error) lspclient.Client {
	if spec.LanguageID == "fixture-broken" {
		return &failedProblemsServer{lspclienttest.NewStub()}
	}
	return r.Runtime.NewClient(spec, root, admit)
}

type failedProblemsServer struct{ lspclienttest.Stub }

func (failedProblemsServer) Start(context.Context) error {
	return errors.New("the secondary project's required runtime is missing")
}

func closedGoProblems(t *testing.T) (remoteJourneyShell, string) {
	t.Helper()
	if testing.Short() {
		t.Skip("starts an installed language server")
	}
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	root := t.TempDir()
	path := filepath.Join(root, "unopened.go")
	for name, text := range map[string]string{
		"go.mod":              "module example.org/fixture\n\ngo 1.22\n",
		"unopened.go":         "package fixture\nimport \"fmt\"\nfunc Report() { fmt.Printf(\"%d\", \"text\") }\n",
		"other.brokenfixture": "source\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runtime := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
		settings := w.AppDefaults()
		settings.LSP = setting.DefaultLSP()
		settings.LSP.ProjectCheck = setting.ProjectCheckAlways
		settings.LSP.Languages = map[string]setting.LSPLanguage{"fixture-broken": {
			Enabled: true, Extensions: []string{".brokenfixture"}, LanguageID: "fixture-broken", Command: executable,
		}}
		w.SetAppDefaults(settings)
		w.LSPMgr.SetRuntime(mixedProblemsRuntime{lspclient.NewRuntime()})
		grantSemanticFixture(t, w)
	})
	shell := newRemoteJourneyShell(t, runtime, root)
	remoteJourneyCreate(t, shell)
	shell.app.toggleWorkspacePanel(termdock.PanelProblems)
	runAppCommand(t, shell.app, shell.app.beginClientFileTreeLoad())
	remoteJourneyUntilWithin(t, []remoteJourneyShell{shell}, 35*time.Second, func() bool {
		model := shell.app.problemsModel()
		node := shell.app.Tree.Model.NodeByPath(path)
		failed := slices.Contains(model.Status.Progress, filepath.Base(executable)+": Could not start")
		return failed && node != nil && node.DiagWarnings > 0 && hasClosedGoWarning(model)
	})
	if len(shell.app.EditorState.Tabs) != 0 {
		t.Fatal("warning appeared only after a file opened")
	}
	return shell, path
}

func hasClosedGoWarning(model problems.Model) bool {
	return slices.ContainsFunc(model.Problems, func(p problems.Problem) bool {
		return filepath.Base(p.Path) == "unopened.go" && p.Severity == problems.Warning &&
			p.Source == "printf" && strings.Contains(p.Message, "wrong type")
	})
}
