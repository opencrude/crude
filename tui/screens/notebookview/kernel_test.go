package notebookview

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/workspace/kernelruntime"
)

// withKernels mounts a screen on the fake service. A running kernel of the
// notebook is listed when running is true.
func withKernels(t *testing.T, running bool) (*harness, *fakeKernels) {
	t.Helper()
	hs := newHarness(t, 85, 30)
	fake := newFakeKernels()
	if running {
		fake.kernels = append(fake.kernels,
			kernelruntime.Info{ID: "other", Notebook: "/elsewhere/x.ipynb", Spec: "python3", Generation: 1,
				State: kernelruntime.KernelIdle},
			kernelruntime.Info{ID: "k1", Notebook: hs.path, Spec: "python3", DisplayName: "Python 3",
				Language: "python", Generation: 1, State: kernelruntime.KernelIdle})
	}
	hs.s.SetKernels(fake)
	hs.open(notebook(
		testCell{typ: "code", source: "name = input('Name: ')", id: "c0"},
		testCell{typ: "code", source: "print(name)", id: "c1"},
	))
	return hs, fake
}

func TestAttachPicksTheNotebookKernel(t *testing.T) {
	hs, fake := withKernels(t, true)
	hs.pump(func() bool { return hs.s.kernel.id == "k1" && hs.s.k.synced })
	executes, _, _, requests := fake.snapshot()
	if len(executes) != 0 || len(fake.startPaths()) != 0 {
		t.Fatal("attaching ran a cell or started a kernel")
	}
	if len(requests) == 0 || requests[0].After != math.MaxUint64 || requests[0].WaitMs != 0 {
		t.Fatalf("the first poll does not learn the newest event: %+v", requests)
	}
	// Old events are not replayed into the document.
	if len(hs.texts) != 0 {
		t.Fatal("attaching changed the document")
	}
	if hs.s.Status() != "Python 3 · Idle" {
		t.Fatalf("status = %q", hs.s.Status())
	}
	// Closing stops the poller but not the kernel.
	hs.s.Close()
	hs.drain(100 * time.Millisecond)
	_, _, controls, _ := fake.snapshot()
	if len(controls) != 0 {
		t.Fatalf("closing the view changed the kernel: %q", controls)
	}
}

func TestFirstRunStartsTheKernelLazily(t *testing.T) {
	hs, fake := withKernels(t, false)
	hs.pump(func() bool { return hs.s.k.discovered })
	if len(fake.startPaths()) != 0 {
		t.Fatal("the kernel started before a run")
	}
	hs.key("ctrl+enter")
	hs.pump(func() bool {
		executes, _, _, _ := fake.snapshot()
		return len(executes) == 1 && len(hs.s.runs) == 1
	})
	executes, _, _, _ := fake.snapshot()
	if starts := fake.startPaths(); starts[0] != hs.path {
		t.Fatalf("started for %q", starts[0])
	}
	req := executes[0]
	if req.CellID != "c0" || req.Code != "name = input('Name: ')" || !req.AllowStdin || req.SourceDigest == "" {
		t.Fatalf("execute request = %+v", req)
	}
}

func TestStdinPromptTakesTheAnswer(t *testing.T) {
	hs, fake := withKernels(t, true)
	hs.pump(func() bool { return hs.s.kernel.id == "k1" && hs.s.k.synced })
	hs.key("shift+enter")
	hs.pump(func() bool { return len(hs.s.runs) == 1 })
	fake.emit(
		event("run1", "c0", "status", map[string]any{"execution_state": "busy"}),
		event("run1", "c0", "input_request", map[string]any{"prompt": "Password: ", "password": true}),
	)
	hs.pump(func() bool { return hs.s.input != nil })
	hs.layout()
	if !hs.s.childMounted(hs.s.field) {
		t.Fatal("the stdin field is not shown")
	}
	hs.typeText("secret")
	rows := hs.paint()
	if !containsRow(rows, "Password:") {
		t.Fatalf("the prompt is not shown:\n%s", joinRows(rows))
	}
	if containsRow(rows, "secret") {
		t.Fatal("a password answer is shown")
	}
	hs.key("enter")
	hs.pump(func() bool {
		_, answers, _, _ := fake.snapshot()
		return len(answers) == 1
	})
	_, answers, _, _ := fake.snapshot()
	if answers[0] != "run1=secret" {
		t.Fatalf("answer = %q", answers[0])
	}
	fake.emit(event("run1", "c0", kernelruntime.MsgInputReply, map[string]any{}))
	hs.pump(func() bool { return hs.s.input == nil })
}

func TestPollerBacksOff(t *testing.T) {
	steps := []time.Duration{}
	d := time.Duration(0)
	for range 6 {
		d = nextBackoff(d)
		steps = append(steps, d)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 10 * time.Second, 10 * time.Second}
	if !slices.Equal(steps, want) {
		t.Fatalf("backoff = %v", steps)
	}
	hs, fake := withKernels(t, true)
	fake.mu.Lock()
	fake.eventErrs = []error{errBroken}
	fake.mu.Unlock()
	hs.pump(func() bool { return strings.Contains(hs.s.message, "Crude cannot read the kernel output") })
	if hs.s.message != "Crude cannot read the kernel output. It tries again in 1 second." ||
		hs.s.detail != errBroken.Error() {
		t.Fatalf("message = %q, detail = %q", hs.s.message, hs.s.detail)
	}
	if !containsRow(hs.paint(), "It tries again in 1 second. connection r") {
		t.Fatalf("the detail is not shown:\n%s", joinRows(hs.paint()))
	}
	start := time.Now()
	hs.pump(func() bool { return hs.s.k.synced })
	if waited := time.Since(start); waited < 900*time.Millisecond {
		t.Fatalf("the poller tried again after %v", waited)
	}
	if hs.s.message != "" {
		t.Fatalf("the error stayed: %q", hs.s.message)
	}
}

func TestInterruptAndRestart(t *testing.T) {
	hs, fake := withKernels(t, true)
	hs.pump(func() bool { return hs.s.kernel.id == "k1" && hs.s.k.synced })
	hs.key("i", "i")
	hs.pump(func() bool { return hs.s.message == "The kernel got the interrupt." })
	hs.key("0", "0")
	if !hs.s.confirm || !containsRow(hs.paint(), "Restart the kernel?") {
		t.Fatal("restart does not ask first")
	}
	hs.key("esc")
	if hs.s.confirm {
		t.Fatal("Esc did not cancel the restart")
	}
	hs.key("0", "0", "enter")
	hs.pump(func() bool { return hs.s.message == "The kernel restarted. All variables are gone." })
	_, _, controls, _ := fake.snapshot()
	if !slices.Equal(controls, []string{"interrupt k1", "restart k1"}) {
		t.Fatalf("controls = %q", controls)
	}
	if hs.s.kernel.generation != 2 {
		t.Fatalf("generation = %d", hs.s.kernel.generation)
	}
}

func TestTabAsksForCompletions(t *testing.T) {
	hs, fake := withKernels(t, true)
	fake.reply = kernelruntime.CompleteReply{Matches: []string{"print", "property"}, CursorStart: 0, CursorEnd: 2,
		Status: "ok"}
	hs.pump(func() bool { return hs.s.kernel.id == "k1" && hs.s.k.synced })
	hs.key("b", "enter")
	hs.typeText("pr")
	hs.key("tab")
	hs.pump(func() bool { return hs.s.completion != nil })
	if hs.host.Component(hs.s.completions.ID()) != hs.s.completions {
		t.Fatal("the completion list is not shown")
	}
	hs.key("enter")
	if got := hs.s.nb.Cells[1].Source(); got != "print" {
		t.Fatalf("source = %q", got)
	}
	// Tab after a space uses the editor tab stop (column 6 to column 8).
	hs.typeText(" ")
	hs.key("tab")
	if got := hs.s.nb.Cells[1].Source(); got != "print   " {
		t.Fatalf("source = %q", got)
	}
}

func TestChooseKernelWritesKernelspec(t *testing.T) {
	hs, _ := withKernels(t, false)
	hs.pump(func() bool { return hs.s.k.discovered })
	hs.s.HandleAction(hostContext(), uiAction(kernelAction))
	hs.layout()
	if hs.host.Component(hs.s.chooser.ID()) != hs.s.chooser {
		t.Fatal("the kernel list is not shown")
	}
	hs.s.chooseKernel(specItemPrefix + "ir")
	hs.layout()
	if hs.s.sources["c0"].doc.LanguageName() != "R" {
		t.Fatal("syntax did not follow the selected kernel")
	}
	ks, ok := hs.doc().Kernelspec()
	if !ok || ks.Name != "ir" || ks.DisplayName != "R" {
		t.Fatalf("kernelspec = %+v", ks)
	}
	if spec, _ := hs.s.chooseSpec(); spec.Name != "ir" {
		t.Fatalf("default spec = %q", spec.Name)
	}
}

func TestRunAfterKernelDiedStartsAnother(t *testing.T) {
	hs, fake := withKernels(t, true)
	hs.pump(func() bool { return hs.s.kernel.id == "k1" && hs.s.k.synced })
	fake.mu.Lock()
	fake.kernels[1].State = kernelruntime.KernelDead
	fake.mu.Unlock()
	fake.emit(kernelruntime.Event{Generation: 1, MsgType: kernelruntime.MsgKernelState,
		Content: []byte(`{"state":"dead","generation":1}`)})
	hs.pump(func() bool { return hs.s.kernel.state == kernelruntime.KernelDead })
	if hs.s.Status() != "Python 3 · Stopped" {
		t.Fatalf("status = %q", hs.s.Status())
	}
	hs.key("ctrl+enter")
	hs.pump(func() bool {
		executes, _, _, _ := fake.snapshot()
		return len(executes) == 1
	})
	executes, _, _, _ := fake.snapshot()
	if len(fake.startPaths()) != 1 || executes[0].Kernel == "k1" {
		t.Fatalf("the run went to the dead kernel: %+v", executes[0])
	}
}

func TestKernelChoiceNeverInfersExternalOrUnrelatedLanguage(t *testing.T) {
	hs, f := withKernels(t, false)
	hs.pump(func() bool { return hs.s.k.discovered })
	external := kernelruntime.Spec{Name: "python3", DisplayName: "On server", Language: "python", Source: kernelruntime.Source{ID: "abc", Remote: true, Label: "testhost"}}
	f.mu.Lock()
	f.specs = []kernelruntime.Spec{{Name: "ir", Language: "R"}, external}
	f.mu.Unlock()
	hs.s.refreshCatalog(kernelruntime.SourceRequest{})
	hs.pump(func() bool { return !hs.s.k.refreshing })
	hs.key("ctrl+enter")
	if len(f.startPaths()) != 0 || len(hs.s.queue) > 0 || !strings.Contains(hs.s.message, "No match") {
		t.Fatal("wrong-language kernel or unrequested server selected")
	}
	hs.s.chooseKernel(specItem(external))
	if len(hs.texts) != 0 || !strings.Contains(hs.s.Status(), "testhost") {
		t.Fatal("selecting a server wrote notebook metadata or hid the host")
	}
	f.mu.Lock()
	f.specs = []kernelruntime.Spec{{Name: "python3", Language: "python"}}
	f.mu.Unlock()
	hs.s.refreshCatalog(kernelruntime.SourceRequest{})
	hs.pump(func() bool { return !hs.s.k.refreshing })
	if _, ok := hs.s.chooseSpec(); ok || len(f.startPaths()) != 0 {
		t.Fatal("refresh fell back to local execution or replayed a cell")
	}
	hs.s.chooseKernel(specItemPrefix + "python3")
	hs.key("ctrl+enter")
	hs.pump(func() bool { runs, _, _, _ := f.snapshot(); return len(runs) > 0 })
	runs, _, _, _ := f.snapshot()
	if len(runs) != 1 {
		t.Fatal("the failed run replayed")
	}
}

func TestKernelChoiceReattachRequiresConsentToSend(t *testing.T) {
	hs := newHarness(t, 44, 16)
	f := newFakeKernels()
	sp := f.specs[0]
	sp.Source = kernelruntime.Source{ID: "remote", Label: "host", Remote: true}
	f.specs = append(f.specs, sp)
	f.kernels = []kernelruntime.Info{{ID: "k", Notebook: hs.path, Spec: sp.Name, Source: sp.Source, State: kernelruntime.KernelIdle, Generation: 1}}
	hs.s.SetKernels(f)
	hs.open(notebook(testCell{typ: "code", source: "private", id: "a"}))
	hs.pump(func() bool { return hs.s.k.synced })
	hs.key("ctrl+enter")
	if hs.s.complete("private", 7) || len(hs.s.queue) > 0 || hs.s.inflight != nil {
		t.Fatal("reopening authorized sending code")
	}
	hs.s.chooseKernel(specItem(sp))
	hs.key("ctrl+enter")
	hs.pump(func() bool { runs, _, _, _ := f.snapshot(); return len(runs) == 1 })
}

func TestKernelChoiceCanShutDownDisconnectedServerAfterReopen(t *testing.T) {
	hs := newHarness(t, 54, 18)
	f := newFakeKernels()
	sp := f.specs[0]
	sp.Source = kernelruntime.Source{ID: "server", Label: "host", Remote: true}
	f.specs = append(f.specs, sp)
	f.kernels = []kernelruntime.Info{{ID: "unconfirmed", Notebook: hs.path, Spec: sp.Name, Source: sp.Source, State: kernelruntime.KernelDead, Generation: 1}}
	hs.s.SetKernels(f)
	hs.open(notebook(testCell{typ: "code", source: "private", id: "a"}))
	hs.pump(func() bool { return hs.s.k.discovered })
	hs.s.HandleAction(hostContext(), uiAction(kernelAction))
	hs.layout()
	var stopped, shutdown bool
	for _, item := range hs.s.chooser.Items() {
		if item.ID == specItem(sp) && item.Detail == "Stopped" {
			stopped = true
		}
		if item.ID == shutdownItem && item.Selectable() {
			shutdown = true
		}
	}
	if !stopped || !shutdown {
		t.Fatal("a disconnected server kernel must remain available for shutdown")
	}
	hs.host.Focus(hs.s.chooser.ID())
	hs.key("end", "enter")
	hs.pump(func() bool { return hs.s.kernel.id == "" })
	runs, _, controls, _ := f.snapshot()
	if len(runs) != 0 || len(f.startPaths()) != 0 || !slices.Equal(controls, []string{"shutdown unconfirmed"}) {
		t.Fatalf("wrong shutdown target or implicit execution: %v", controls)
	}
}

func TestStdinAfterTallOutputIsReachableByTouch(t *testing.T) {
	hs, fake := withKernels(t, true)
	hs.pump(func() bool { return hs.s.kernel.id == "k1" && hs.s.k.synced })
	hs.w, hs.h = 34, 12
	hs.host.Resize(hs.w, hs.h)
	hs.layout()
	hs.key("shift+enter")
	hs.pump(func() bool { return len(hs.s.runs) == 1 })
	fake.emit(event("run1", "c0", "stream", map[string]any{"name": "stdout", "text": strings.Repeat("before\n", 70)}), event("run1", "c0", "input_request", map[string]any{"prompt": "Which result should the notebook use?"}))
	hs.pump(func() bool { return hs.s.input != nil })
	hs.layout()
	if !containsRow(hs.paint(), "Which result") || !containsRow(hs.paint(), "Send") {
		t.Fatalf("hidden input:\n%s", joinRows(hs.paint()))
	}
	hs.typeText("second")
	box := hs.s.send.Bounds()
	hs.host.Handle(tea.MouseClickMsg{X: box.X + 2, Y: box.Y, Button: tea.MouseLeft})
	hs.host.Handle(tea.MouseReleaseMsg{X: box.X + 2, Y: box.Y, Button: tea.MouseLeft})
	hs.pump(func() bool { _, a, _, _ := fake.snapshot(); return len(a) > 0 })
	_, answers, _, _ := fake.snapshot()
	if !slices.Equal(answers, []string{"run1=second"}) {
		t.Fatalf("answers: %v", answers)
	}
}

func TestNotebookControlQueuesExactCellAndProtectsInput(t *testing.T) {
	hs, fake := withKernels(t, true)
	hs.pump(func() bool { return hs.s.kernel.id == "k1" && hs.s.k.synced })
	hs.key("down")
	if err := hs.s.Control("notebook.run", "c0", nil); err != nil {
		t.Fatal(err)
	}
	hs.pump(func() bool { return len(hs.s.runs) == 1 })
	if got := executedCells(hs, fake, 1); !slices.Equal(got, []string{"c0"}) || hs.s.SelectedCell() != "c1" {
		t.Fatal("run followed or moved selection", got)
	}
	if err := hs.s.Control("notebook.run", "c0", nil); err == nil {
		t.Fatal("queued same cell twice")
	}
	fake.emit(event("run1", "c0", "input_request", map[string]any{"prompt": "Secret prompt", "password": true}))
	hs.pump(func() bool { return hs.s.input != nil })
	value := "answer"
	if status := hs.s.RunStatus("ed"); status.Prompt != "" || !status.Waiting || hs.s.Control("notebook.input", "", &value) == nil {
		t.Fatal("agent reached password prompt")
	}
}

func TestStdinLateAnswerCannotCloseNextPrompt(t *testing.T) {
	hs := runningCell(t, "run1")
	ask := func(prompt string) { hs.s.setPending(&kernelruntime.InputRequest{RunID: "run1", Prompt: prompt}) }
	ask("First")
	old := hs.s.input
	hs.s.setPending(nil)
	ask("Second")
	hs.s.field.SetValue("draft")
	hs.s.applyAnswer(answerMsg{prompt: old})
	if hs.s.input == nil || hs.s.input.prompt != "Second" || hs.s.field.Value() != "draft" {
		t.Fatal("a delayed answer removed the user's next prompt")
	}
}

func TestNotebookKernelPickerPreservesLiveKernelWithoutSpec(t *testing.T) {
	hs, f := withKernels(t, true)
	hs.pump(func() bool { return hs.s.k.synced })
	f.mu.Lock()
	f.specs = nil
	f.mu.Unlock()
	hs.s.openChooser()
	hs.s.refreshCatalog(kernelruntime.SourceRequest{})
	hs.pump(func() bool { return !hs.s.k.refreshing && !hs.s.k.discovering })
	hs.layout()
	rows := joinRows(hs.paint())
	if !strings.Contains(rows, "Running") || strings.Contains(rows, "No installed kernels") || hs.s.Status() != "Python 3 · Idle" {
		t.Fatalf("live kernel missing: %s", rows)
	}
}

func TestNotebookKernelRefreshAttachesAnotherShell(t *testing.T) {
	hs, f := withKernels(t, false)
	hs.pump(func() bool { return hs.s.k.discovered })
	f.mu.Lock()
	f.kernels = []kernelruntime.Info{{ID: "k2", Notebook: hs.path, Spec: "ir", DisplayName: "R", Language: "R", Generation: 1, State: kernelruntime.KernelBusy}}
	f.mu.Unlock()
	hs.s.openChooser()
	hs.s.refreshCatalog(kernelruntime.SourceRequest{})
	hs.pump(func() bool { return !hs.s.k.refreshing && !hs.s.k.discovering })
	if hs.s.Status() != "R · Busy" || hs.s.kernel.id != "k2" {
		t.Fatalf("did not find active kernel: %s", hs.s.Status())
	}
}
