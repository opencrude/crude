package langserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"crude/types/setting"
)

// Exercise the installed provider through the real closed-file scheduler.
func TestClosedWindowsFilesWithRealGoplsOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("CRUDE_TEST_GOPLS_TARGET") != "1" {
		t.Skip("requires opt-in installed gopls on Linux")
	}
	gopls, err := exec.LookPath("gopls")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	native := filepath.Join(root, "active_linux.go")
	foreign := filepath.Join(root, "windows", "native_windows.go")
	writeTree(t, filepath.Join(root, "go.mod"), "module example.org/fixture\n\ngo 1.22\n")
	writeTree(t, native, "package fixture\nimport \"fmt\"\nfunc Report() { fmt.Printf(\"%d\", \"not an int\") }\n")
	writeTree(t, foreign, "package platform\nimport \"syscall\"\nvar _ = syscall.NewLazyDLL\n")
	m := New(nil)
	t.Cleanup(m.Close)
	probeSources(t, m, root)
	m.SetWorkspaceRoot(root)
	trustAnalysis(t, m, root)
	cfg := setting.DefaultLSP()
	cfg.ProjectCheck = setting.ProjectCheckAlways
	goServer := cfg.Languages["go"]
	goServer.Command = gopls
	goServer.Environment = map[string]string{"GOOS": "linux"}
	cfg.Languages["go"] = goServer
	m.SetSettings(cfg)

	startProjectCheck(t, m, root, map[string][]string{"go": {foreign, native}})
	awaitProjectFact(t, m, native)
	awaitProjectCheckEnd(t, m)
	if report, ok := m.FileDiagnostics(native); !ok || len(report.Diagnostics) == 0 ||
		!strings.Contains(report.Diagnostics[0].Message, "wrong type") {
		t.Fatalf("the active closed-file analyzer did not report the real warning: %+v", report)
	}
	if report, ok := m.FileDiagnostics(foreign); ok {
		t.Fatalf("a Windows-only file got a closed-file report in a Linux build view: %+v", report)
	}

	// A user-requested check still opens the file with gopls's normal
	// cross-target behavior. The result is not guessed from its name.
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	report := m.ProbeDiagnosticsBatch(ctx, []string{foreign})[0]
	if report.Error != "" || !report.Settled || len(report.Diagnostics.Diagnostics) != 0 {
		t.Fatalf("the explicit Windows-file check did not use the correct build view: %+v", report)
	}
}

// The VS Code JSON server stops pushing once a client announces pull
// diagnostics, so every answer here comes through textDocument/diagnostic.
// Closed files checked through disk views get an exact answer, clean or not,
// and a fix on disk is seen on the next check.
func TestPullOnlyServerAgainstRealJSONServer(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real language server")
	}
	const server = "vscode-json-language-server"
	if _, err := exec.LookPath(server); err != nil {
		t.Skip("vscode-json-language-server is not installed")
	}
	root := t.TempDir()
	broken, clean := filepath.Join(root, "broken.json"), filepath.Join(root, "clean.json")
	for path, text := range map[string]string{broken: "{ \"a\": 1,, }\n", clean: "{ \"a\": 1 }\n"} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := New(nil)
	t.Cleanup(m.Close)
	probeSources(t, m, root)
	m.SetWorkspaceRoot(root)
	trustAnalysis(t, m, root)
	// Use the real catalog recipe. LookPath above checks presence only: on
	// Windows it may name an npm shim, not the runtime the catalog starts.
	settings := setting.DefaultLSP()
	if spec, ok := settings.ResolveServer(broken); !ok || spec.Command != server {
		t.Fatalf("catalog did not select the fixture server: %q", spec.Command)
	}
	settings.Enabled = false // Only the probe opens a disk view.
	m.SetSettings(settings)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	check := func(want map[string]bool) {
		t.Helper()
		paths := []string{broken, clean}
		for i, result := range m.ProbeDiagnosticsBatch(ctx, paths) {
			if result.Error != "" || !result.Settled || result.Diagnostics.ID == "" {
				t.Fatalf("%s got no exact answer: %+v", filepath.Base(paths[i]), result)
			}
			if problems := len(result.Diagnostics.Diagnostics) > 0; problems != want[paths[i]] {
				t.Fatalf("%s: problems=%v, want %v: %+v", filepath.Base(paths[i]), problems, want[paths[i]], result.Diagnostics.Diagnostics)
			}
		}
	}
	check(map[string]bool{broken: true, clean: false})
	if err := os.WriteFile(broken, []byte("{ \"a\": 1 }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check(map[string]bool{broken: false, clean: false})
	for _, server := range m.ServerHealthSnapshots() {
		for _, line := range server.Evidence {
			if strings.Contains(line, "workspace/didChangeConfiguration") && strings.Contains(line, "failed") {
				t.Fatalf("the server rejected its settings: %s", line)
			}
		}
	}
}

// dockerfile-language-server-nodejs 0.15 registers for configuration changes
// after initialization. A rejected registration terminates its Node process.
func TestDockerfileConfigurationRegistrationKeepsDiagnosticsAlive(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real language server")
	}
	if _, err := exec.LookPath("docker-langserver"); err != nil {
		t.Skip("docker-langserver is not installed")
	}
	root := t.TempDir()
	path := filepath.Join(root, "Dockerfile")
	m := New(nil)
	t.Cleanup(m.Close)
	probeSources(t, m, root)
	m.SetWorkspaceRoot(root)
	trustAnalysis(t, m, root)
	settings := setting.DefaultLSP()
	settings.Enabled = false
	m.SetSettings(settings)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for _, tc := range []struct {
		text   string
		broken bool
	}{{"FROM alpine\nNOTANINSTRUCTION abc\n", true}, {"FROM alpine\n", false}} {
		if err := os.WriteFile(path, []byte(tc.text), 0600); err != nil {
			t.Fatal(err)
		}
		got := m.ProbeDiagnosticsBatch(ctx, []string{path})[0]
		if got.Error != "" || !got.Settled || got.Diagnostics.ID == "" || (len(got.Diagnostics.Diagnostics) > 0) != tc.broken {
			t.Fatalf("broken=%v diagnostics=%+v health=%+v", tc.broken, got, m.ServerHealthSnapshots())
		}
		health := m.ServerHealthSnapshots()
		if len(health) != 1 || !health[0].Connected || health[0].Restarts != 0 {
			t.Fatalf("server did not stay connected: %+v", health)
		}
	}
}
