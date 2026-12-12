package remote

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/core"
	"crude/core/coreclient"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/kernelruntime"
)

// realJupyterPath holds the Jupyter data folders of the real user. init runs
// before TestMain replaces HOME, so the core can still find installed kernels.
var realJupyterPath = func() string {
	dirs := filepath.SplitList(os.Getenv("JUPYTER_PATH"))
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "share", "jupyter"), filepath.Join(home, "Library", "Jupyter"))
	}
	if data := os.Getenv("APPDATA"); data != "" {
		dirs = append(dirs, filepath.Join(data, "jupyter"))
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}()

// TestNotebookKernelsRunThroughTheCore starts a real python3 kernel through
// the core protocol, runs a cell, reads its output from a second shell and
// stops the kernel. It is skipped when no python3 Jupyter kernel is installed.
func TestNotebookKernelsRunThroughTheCore(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	t.Run("installed", func(t *testing.T) { exerciseKernel(t, "") })
	if dir := os.Getenv("CRUDE_TEST_JUPYTER_ENV"); dir != "" {
		t.Run("environment", func(t *testing.T) { exerciseKernel(t, dir) })
	}
}

func exerciseKernel(t *testing.T, dir string) {
	t.Setenv("CRUDE_HOME", t.TempDir())
	t.Setenv("JUPYTER_PATH", realJupyterPath)
	r, err := core.New(func(root string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, nil)
		ws.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	dial := func(ctx context.Context, id string) (*coreclient.Client, error) {
		a, b := net.Pipe()
		go func() { _ = core.ServeConnection(t.Context(), r, a) }()
		return coreclient.Dial(ctx, coreclient.SingleCarrier(b), id)
	}
	root := t.TempDir()
	first, err := Attach(t.Context(), Options{Root: root, Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	if _, err := first.StartKernel(ctx, "nb.ipynb", "", "python3"); err == nil || !strings.Contains(err.Error(), "Trust") {
		t.Fatal("kernel start did not check trust", err)
	}
	if _, err := first.KernelSpecs(ctx, kernelruntime.SourceRequest{ServerURL: "invalid"}); err == nil || !strings.Contains(err.Error(), "Trust") {
		t.Fatal("source change did not check trust", err)
	}
	grant := first.PreparePreferencesSave(setting.ScopeWorkspace, []setting.Edit{{Path: []string{"analysis", "trust"}, After: json.RawMessage(`"trusted"`)}})()
	if grant.Err != nil {
		t.Fatal(grant.Err)
	}
	specs, err := first.KernelSpecs(ctx, kernelruntime.SourceRequest{Environment: dir})
	if err != nil {
		t.Fatal(err)
	}
	var source string
	if dir != "" {
		for _, sp := range specs {
			if sp.Source.ID != "" && sp.Name == "python3" {
				source = sp.Source.ID
			}
		}
		if source == "" {
			t.Fatal("no environment kernel")
		}
	}
	if !slices.ContainsFunc(specs, func(s kernelruntime.Spec) bool { return s.Name == "python3" }) {
		t.Skipf("the python3 Jupyter kernel is not installed: %+v", specs)
	}
	if err := os.WriteFile(filepath.Join(root, "nb.ipynb"), []byte(`{"cells":[],"metadata":{},"nbformat":4,"nbformat_minor":5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := first.StartKernel(ctx, "", source, "python3"); err == nil {
		t.Fatal("a notebook without a path started a kernel")
	}
	info, err := first.StartKernel(ctx, "nb.ipynb", source, "python3")
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := filepath.Abs(filepath.Join(root, "nb.ipynb")); filepath.Clean(info.Notebook) != filepath.Clean(want) && !strings.HasSuffix(info.Notebook, string(filepath.Separator)+"nb.ipynb") {
		t.Fatalf("kernel notebook %q, want %q", info.Notebook, want)
	}

	// A second shell finds the running kernel: kernels outlive their tab.
	second, err := Attach(t.Context(), Options{Root: root, Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	kernels, err := second.ListKernels(ctx)
	if err != nil || len(kernels) != 1 || kernels[0].ID != info.ID {
		t.Fatalf("second shell kernels %+v, %v", kernels, err)
	}
	start, err := second.KernelEvents(ctx, kernelruntime.EventsRequest{Kernel: info.ID, After: ^uint64(0)})
	if err != nil {
		t.Fatal(err)
	}

	run, err := first.ExecuteCell(ctx, kernelruntime.ExecuteRequest{Kernel: info.ID, CellID: "c1", Code: "print(40+2)", SourceDigest: "d1"})
	if err != nil {
		t.Fatal(err)
	}
	after, out, done := start.Next, "", false
	for !done {
		page, err := second.KernelEvents(ctx, kernelruntime.EventsRequest{Kernel: info.ID, After: after, WaitMs: 5000})
		if err != nil {
			t.Fatal(err)
		}
		after = page.Next
		for _, e := range page.Events {
			if e.RunID != run.RunID {
				continue
			}
			if e.MsgType == "stream" {
				var content struct{ Text string }
				if err := json.Unmarshal(e.Content, &content); err != nil {
					t.Fatal(err)
				}
				out += content.Text
			}
			if e.MsgType == kernelruntime.MsgRunState && e.State == kernelruntime.RunDone {
				done = true
			}
		}
	}
	if strings.TrimSpace(out) != "42" {
		t.Fatalf("output %q", out)
	}
	reply, err := first.CompleteCode(ctx, info.ID, "import o", 8)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(reply.Matches, "os") {
		t.Fatalf("completions %v", reply.Matches)
	}
	if err := first.InterruptKernel(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	restarted, err := first.RestartKernel(ctx, info.ID)
	if err != nil || restarted.Generation != info.Generation+1 || restarted.Source.ID != source {
		t.Fatal("restart", err)
	}
	if err := first.ShutdownKernel(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	if kernels, err := second.ListKernels(ctx); err != nil || len(kernels) != 0 {
		t.Fatalf("kernels after shutdown %+v, %v", kernels, err)
	}
}
