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

	"crude/types/insight"
	"crude/types/setting"
	"crude/types/statuscenter"
)

// Real gopls: a type error is reported once analysis settles, the fix clears
// it, navigation resolves across files, and closing the manager leaves no
// server behind. Skipped where gopls is not installed.
func TestProbeAgainstRealGopls(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real language server")
	}
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is not installed")
	}
	root := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("go.mod", "module probe\n\ngo 1.22\n")
	lib := write("lib.go", "package probe\n\nfunc Answer() int { return 42 }\n")
	main := write("main.go", "package probe\n\nvar x int = Answer() + missing\n")
	m := New(nil)
	t.Cleanup(m.Close)
	probeSources(t, m, root)
	m.SetWorkspaceRoot(root)
	trustAnalysis(t, m, root)
	settings := editorDisabledSettings()
	m.SetSettings(settings)

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	diags, settled, view, err := m.ProbeDiagnostics(ctx, main)
	if err != nil || !settled {
		t.Fatalf("diagnostics err=%v settled=%v", err, settled)
	}
	if len(diags.Diagnostics) != 1 || !strings.Contains(diags.Diagnostics[0].Message, "missing") || diags.Diagnostics[0].Line != 2 {
		t.Fatalf("diagnostics = %+v", diags)
	}
	if diags.ID == "" || diags.Boundary.Source != view.Source || view.SourceText != "package probe\n\nvar x int = Answer() + missing\n" ||
		diags.State != insight.Provisional || len(diags.Boundary.Context.UnknownInputs) == 0 {
		t.Fatalf("real server quiescence lost source or implied complete context: answer=%+v view=%+v", diags, view)
	}

	write("main.go", "package probe\n\nvar X int = Answer() + 1\n")
	if diags, settled, _, err = m.ProbeDiagnostics(ctx, main); err != nil || !settled || len(diags.Diagnostics) != 0 {
		t.Fatalf("after the fix: %+v settled=%v err=%v", diags, settled, err)
	}

	locs, sourceView, err := m.ProbeNavigation(ctx, main, insight.LSPNavigationDefinition, insight.LSPSourcePosition{Line: 3, Symbol: "Answer"}, false)
	if err != nil || locs.Answer != insight.LSPNavigationTargets || len(locs.Targets) != 1 || filepath.Clean(locs.Targets[0].Path) != lib || locs.Targets[0].Selection.Start.Line != 2 {
		t.Fatalf("definition = %+v err=%v", locs, err)
	}
	if locs.Boundary.Source != sourceView.Source || locs.Boundary.Producer.InstanceID == "" ||
		locs.Boundary.Context.Generation == 0 || len(locs.Boundary.Context.UnknownInputs) == 0 ||
		locs.Kind != insight.LSPNavigationDefinition || locs.Line != 2 || locs.Col != 12 || locs.WireVersion <= 0 ||
		locs.Targets[0].URI == "" || locs.Targets[0].UnavailableReason != "" || locs.Targets[0].External {
		t.Fatalf("definition lost source/query/target qualification: %+v view=%+v", locs, sourceView)
	}
	refs, sourceView, err := m.ProbeNavigation(ctx, lib, insight.LSPNavigationReferences, insight.LSPSourcePosition{Line: 3, Symbol: "Answer"}, true)
	if err != nil || refs.Answer != insight.LSPNavigationTargets || len(refs.Targets) != 2 {
		t.Fatalf("references = %+v err=%v", refs, err)
	}
	if refs.Boundary.Source != sourceView.Source || refs.Kind != insight.LSPNavigationReferences || !refs.IncludeDeclaration ||
		refs.Boundary.Producer.InstanceID == "" || len(refs.Boundary.Context.UnknownInputs) == 0 {
		t.Fatalf("references lost qualification: %+v view=%+v", refs, sourceView)
	}

	if runtime.GOOS != "linux" {
		m.Close()
		return
	}
	if !goplsRunningIn(root) {
		t.Fatal("no gopls process found for the probe root; the leak check below would prove nothing")
	}
	m.Close()
	deadline := time.Now().Add(5 * time.Second)
	for goplsRunningIn(root) {
		if time.Now().After(deadline) {
			t.Fatal("gopls survived Close")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// goplsRunningIn reports a live gopls whose working directory is root.
func goplsRunningIn(root string) bool {
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		dir := filepath.Join("/proc", entry.Name())
		cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err != nil || !strings.Contains(filepath.Base(strings.SplitN(string(cmdline), "\x00", 2)[0]), "gopls") {
			continue
		}
		if cwd, err := os.Readlink(filepath.Join(dir, "cwd")); err == nil && cwd == root {
			return true
		}
	}
	return false
}

func TestLanguageToolRealGoplsRootsAndWorkspaceIsolation(t *testing.T) {
	if testing.Short() {
		t.Skip("starts native gopls")
	}
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	create := func(root string, limit int) *Manager {
		m := New(nil)
		t.Cleanup(m.Close)
		m.SetWorkspaceRoot(root)
		trustAnalysis(t, m, root)
		settings := m.Settings()
		settings.MaxServers = limit
		settings.ProjectCheck = setting.ProjectCheckOff
		m.SetSettings(settings)
		return m
	}
	document := func(m *Manager, dir string) {
		t.Helper()
		writeTree(t, filepath.Join(dir, "go.mod"), "module example.test/"+filepath.Base(dir)+"\n\ngo 1.22\n")
		path := filepath.Join(dir, "main.go")
		writeTree(t, path, "package sample\nvar X = 1\n")
		editorSource(t, m, path, "package sample\nvar X = 1\n")
	}
	root, otherRoot := t.TempDir(), t.TempDir()
	nested := filepath.Join(root, "inner")
	first, other := create(root, 1), create(otherRoot, 1)
	document(first, root)
	document(first, nested)
	document(other, otherRoot)
	await := func(m *Manager, predicate func([]statuscenter.LSPServerHealth) bool) []statuscenter.LSPServerHealth {
		t.Helper()
		for {
			_, changed := m.Changed()
			health := m.ServerHealthSnapshots()
			if predicate(health) {
				return health
			}
			select {
			case <-changed:
			case <-ctx.Done():
				t.Fatalf("server state: %+v: %v", health, ctx.Err())
			}
		}
	}
	otherHealth := await(other, func(h []statuscenter.LSPServerHealth) bool { return statuscenter.RunningLSPCount(h) == 1 })
	one := await(first, func(h []statuscenter.LSPServerHealth) bool {
		return len(h) == 2 && statuscenter.RunningLSPCount(h) == 1 && (h[0].Status == "Waiting for slot" || h[1].Status == "Waiting for slot")
	})
	for _, item := range one {
		if item.WorkspaceRoot != root {
			t.Fatal("wrong workspace", item)
		}
	}
	cfg := first.Settings()
	cfg.MaxServers = 2
	first.SetSettings(cfg)
	both := await(first, func(h []statuscenter.LSPServerHealth) bool { return statuscenter.RunningLSPCount(h) == 2 })
	if both[0].InstanceID == both[1].InstanceID || both[0].ID == both[1].ID || both[0].RootURI == both[1].RootURI || both[0].Executable == "" || both[0].Executable != both[1].Executable {
		t.Fatalf("two slots did not serve two exact go roots: %+v", both)
	}
	if err := first.ControlServers(ctx, insight.LSPServerControl{WorkspaceRoot: root, Action: "stop", All: true}); err != nil {
		t.Fatal(err)
	}
	await(first, func(h []statuscenter.LSPServerHealth) bool { return len(h) == 0 })
	if h := other.ServerHealthSnapshots(); len(h) != 1 || h[0].InstanceID != otherHealth[0].InstanceID || !h[0].Connected {
		t.Fatalf("foreign workspace changed: %+v", h)
	}
}
