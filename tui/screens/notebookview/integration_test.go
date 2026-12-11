package notebookview

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/workspace/kernelruntime"
)

// serviceKernels adapts a kernelruntime.Service to NotebookKernels, as the
// shell's adapter does.
type serviceKernels struct{ s *kernelruntime.Service }

func (a serviceKernels) KernelSpecs(ctx context.Context) ([]kernelruntime.Spec, error) {
	return a.s.Specs(ctx)
}

func (a serviceKernels) ListKernels(context.Context) ([]kernelruntime.Info, error) {
	return a.s.List(), nil
}

func (a serviceKernels) StartKernel(ctx context.Context, path, spec string) (kernelruntime.Info, error) {
	return a.s.Start(ctx, kernelruntime.StartRequest{Notebook: path, Spec: spec})
}

func (a serviceKernels) ExecuteCell(ctx context.Context, req kernelruntime.ExecuteRequest) (kernelruntime.RunInfo, error) {
	return a.s.Execute(ctx, req)
}

func (a serviceKernels) KernelEvents(ctx context.Context, req kernelruntime.EventsRequest) (kernelruntime.EventsPage, error) {
	return a.s.Events(ctx, req)
}

func (a serviceKernels) AnswerKernelInput(ctx context.Context, kernel, runID, value string) error {
	return a.s.InputReply(ctx, kernel, runID, value)
}

func (a serviceKernels) InterruptKernel(ctx context.Context, kernel string) error {
	return a.s.Interrupt(ctx, kernel)
}

func (a serviceKernels) RestartKernel(ctx context.Context, kernel string) (kernelruntime.Info, error) {
	return a.s.Restart(ctx, kernel)
}

func (a serviceKernels) ShutdownKernel(ctx context.Context, kernel string) error {
	return a.s.Shutdown(ctx, kernel)
}

func (a serviceKernels) CompleteCode(ctx context.Context, kernel, code string, cursor int) (kernelruntime.CompleteReply, error) {
	return a.s.Complete(ctx, kernel, code, cursor)
}

// TestRealKernelRunsACell runs print(1+1) in a real python3 kernel. It is
// skipped when python3 or ipykernel is not installed.
func TestRealKernelRunsACell(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	if err := exec.Command("python3", "-c", "import ipykernel").Run(); err != nil {
		t.Skip("ipykernel is not installed")
	}
	service := kernelruntime.New(kernelruntime.Options{RuntimeDir: t.TempDir(), Logf: t.Logf})
	t.Cleanup(service.Close)
	specs, err := service.Specs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(specs, func(s kernelruntime.Spec) bool { return s.Name == "python3" }) {
		t.Skip("the python3 kernel spec is not installed")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "real.ipynb")
	text := notebook(testCell{typ: "code", source: "print(1+1)", id: "c0"})
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	hs := newHarness(t, 80, 24)
	hs.s.SetKernels(serviceKernels{service})
	hs.s.SetDocument(path, text, 1)
	hs.layout()
	hs.host.Focus(hs.s.ID())
	hs.pump(func() bool { return hs.s.k.discovered })
	hs.key("ctrl+enter")
	deadline := time.Now().Add(90 * time.Second)
	for {
		if n := len(hs.texts); n > 0 {
			nb := hs.doc()
			c := nb.Cells[0]
			if len(c.Outputs) > 0 && strings.Contains(c.Outputs[0].Text, "2") && c.ExecutionCount != nil &&
				hs.s.cellRunState("c0") == "" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no output; status %q, message %q", hs.s.Status(), hs.s.message)
		}
		hs.drain(200 * time.Millisecond)
	}
	if got := hs.doc().Cells[0].Outputs[0].Text; got != "2\n" {
		t.Fatalf("output = %q", got)
	}
}
