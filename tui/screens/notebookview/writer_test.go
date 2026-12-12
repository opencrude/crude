package notebookview

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/text/nbformat"
	"crude/workspace/kernelruntime"
)

// sharedDoc joins two screens to one document, as two shells that edit one
// live document do: the text that one screen writes reaches the other.
type sharedDoc struct {
	t      *testing.T
	path   string
	screen []*harness
	seen   []int
	texts  []string
}

func (d *sharedDoc) step(wait time.Duration) {
	d.t.Helper()
	for i, hs := range d.screen {
		if hs.s.closed {
			continue
		}
		hs.drain(wait)
		for d.seen[i] < len(hs.texts) {
			text := hs.texts[d.seen[i]]
			d.seen[i]++
			d.texts = append(d.texts, text)
			for j, other := range d.screen {
				if j != i && !other.s.closed {
					other.s.SetDocument(d.path, text, other.s.revision+1)
					// The other screen's echo of this text is not a new write.
					other.texts = append(other.texts, text)
					d.seen[j] = len(other.texts)
					other.layout()
				}
			}
		}
	}
}

// stream returns the stdout stream text of the first cell in the newest
// shared text and the count of its outputs.
func (d *sharedDoc) stream() (string, int) {
	d.t.Helper()
	if len(d.texts) == 0 {
		return "", 0
	}
	nb, err := nbformat.Parse([]byte(d.texts[len(d.texts)-1]))
	if err != nil {
		d.t.Fatalf("shared text is not valid: %v", err)
	}
	var text strings.Builder
	for _, o := range nb.Cells[0].Outputs {
		text.WriteString(o.Text)
	}
	return text.String(), len(nb.Cells[0].Outputs)
}

// twoScreensOnOneKernel starts a python3 kernel through screen a, starts a
// long cell and attaches screen b while the cell runs.
func twoScreensOnOneKernel(t *testing.T, code string) (*sharedDoc, *harness, *harness) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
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
	path := filepath.Join(t.TempDir(), "shared.ipynb")
	text := notebook(testCell{typ: "code", source: code, id: "c0"})
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	a, b := newHarness(t, 80, 24), newHarness(t, 80, 24)
	d := &sharedDoc{t: t, path: path, screen: []*harness{a, b}, seen: []int{0, 0}}
	a.s.SetKernels(serviceKernels{service})
	a.s.SetDocument(path, text, 1)
	a.layout()
	a.host.Focus(a.s.ID())
	a.pump(func() bool { return a.s.k.discovered })
	a.key("ctrl+enter")
	d.waitFor(60*time.Second, "the first line", func() bool {
		got, _ := d.stream()
		return strings.Contains(got, "start")
	})
	b.s.SetKernels(serviceKernels{service})
	b.s.SetDocument(path, d.texts[len(d.texts)-1], 1)
	b.layout()
	b.pump(func() bool { return b.s.k.synced })
	if len(b.s.runs) != 1 {
		t.Fatalf("screen b shows %d runs, want the running cell", len(b.s.runs))
	}
	for _, rec := range b.s.runs {
		if rec.writes {
			t.Fatal("screen b writes the outputs of screen a's run")
		}
	}
	return d, a, b
}

func (d *sharedDoc) waitFor(limit time.Duration, what string, done func() bool) {
	d.t.Helper()
	deadline := time.Now().Add(limit)
	for !done() {
		if time.Now().After(deadline) {
			got, n := d.stream()
			d.t.Fatalf("no %s: %d outputs %q", what, n, got)
		}
		d.step(50 * time.Millisecond)
	}
}

// TestTwoScreensWriteEachOutputOnce runs a cell in one screen while another
// screen shows the same notebook on the same kernel. The outputs reach the
// shared document once.
func TestTwoScreensWriteEachOutputOnce(t *testing.T) {
	d, a, b := twoScreensOnOneKernel(t, "import time\nprint('start', flush=True)\ntime.sleep(1)\nprint('end')")
	d.waitFor(30*time.Second, "end of the run", func() bool {
		return a.s.cellRunState("c0") == "" && b.s.cellRunState("c0") == ""
	})
	d.step(300 * time.Millisecond)
	if got, n := d.stream(); got != "start\nend\n" || n != 1 {
		t.Fatalf("shared outputs = %d, %q; want one stream \"start\\nend\\n\"", n, got)
	}
}

// TestWatcherTakesOverTheOutputsWhenTheOwnerCloses closes the screen that
// started a run. The other screen becomes the writer and writes all of the
// run's outputs, also the ones that came before it took over.
func TestWatcherTakesOverTheOutputsWhenTheOwnerCloses(t *testing.T) {
	d, a, b := twoScreensOnOneKernel(t, "import time\nprint('start', flush=True)\ntime.sleep(6)\nprint('end')")
	a.s.Close()
	d.waitFor(40*time.Second, "end of the run", func() bool {
		got, _ := d.stream()
		return b.s.cellRunState("c0") == "" && strings.Contains(got, "end")
	})
	d.step(300 * time.Millisecond)
	if got, n := d.stream(); got != "start\nend\n" || n != 1 {
		t.Fatalf("shared outputs = %d, %q; want one stream \"start\\nend\\n\"", n, got)
	}
	nb, _ := nbformat.Parse([]byte(d.texts[len(d.texts)-1]))
	if c := nb.Cells[0]; c.ExecutionCount == nil || *c.ExecutionCount != 1 {
		t.Fatalf("execution count = %v, want 1", c.ExecutionCount)
	}
}
