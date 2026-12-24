package notebookview

import (
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"

	"crude/text/nbformat"
	"crude/workspace/kernelruntime"
)

// runningCell opens a one-cell notebook and binds run to it, as if the
// kernel accepted the run.
func runningCell(t *testing.T, run string) *harness {
	t.Helper()
	hs := newHarness(t, 80, 30)
	hs.open(notebook(testCell{typ: "code", source: "work()", id: "c0", outputs: []map[string]any{
		{"output_type": "stream", "name": "stdout", "text": "previous run\n"}}}))
	hs.s.kernel = kernelLink{id: "k1", generation: 1, state: kernelruntime.KernelIdle}
	hs.s.k.synced = true
	hs.s.runs[run] = &runRecord{cellKey: "c0", digest: nbformat.SourceDigest("work()"), generation: 1,
		state: kernelruntime.RunQueued, own: true, writes: true}
	return hs
}

// deliver applies events as one poller page.
func (hs *harness) deliver(events ...kernelruntime.Event) {
	hs.s.Apply(eventsMsg{id: hs.s.ID(), epoch: hs.s.k.epoch, kernel: hs.s.kernel.id,
		page: kernelruntime.EventsPage{Events: events, Next: uint64(len(events))}})
	hs.echo()
	hs.layout()
}

func TestEventsBecomeOutputs(t *testing.T) {
	hs := runningCell(t, "r1")
	hs.deliver(
		event("r1", "c0", "status", map[string]any{"execution_state": "busy"}),
		event("r1", "c0", "execute_input", map[string]any{"code": "work()", "execution_count": 5}),
	)
	if got := hs.s.nb.Cells[0].Outputs; len(got) != 1 || got[0].Text != "previous run\n" {
		t.Fatal("the old outputs went before the first new output")
	}
	if hs.s.cellRunState("c0") != "running" {
		t.Fatalf("run state = %q", hs.s.cellRunState("c0"))
	}
	hs.deliver(
		event("r1", "c0", "stream", map[string]any{"name": "stdout", "text": "50%\r"}),
		event("r1", "c0", "stream", map[string]any{"name": "stdout", "text": "100%\n"}),
		event("r1", "c0", "display_data", map[string]any{"data": map[string]any{"text/plain": "first"},
			"metadata": map[string]any{}, "transient": map[string]any{"display_id": "d1"}}),
		event("r1", "c0", "execute_result", map[string]any{"execution_count": 5,
			"data": map[string]any{"text/plain": "'ok'"}, "metadata": map[string]any{}}),
		event("r1", "c0", "update_display_data", map[string]any{"data": map[string]any{"text/plain": "second"},
			"metadata": map[string]any{}, "transient": map[string]any{"display_id": "d1"}}),
	)
	emitted := len(hs.texts)
	hs.deliver(event("r1", "c0", kernelruntime.MsgRunState, map[string]any{"state": kernelruntime.RunDone}))
	if len(hs.texts) == emitted {
		t.Fatal("the end of the run did not write the outputs")
	}
	c := hs.doc().Cells[0]
	if c.ExecutionCount == nil || *c.ExecutionCount != 5 {
		t.Fatalf("execution count = %v", c.ExecutionCount)
	}
	if len(c.Outputs) != 3 {
		t.Fatalf("outputs = %d", len(c.Outputs))
	}
	if c.Outputs[0].Text != "100%\n" {
		t.Errorf("stream = %q", c.Outputs[0].Text)
	}
	if text, _ := c.Outputs[1].DataText("text/plain"); text != "second" {
		t.Errorf("updated display = %q", text)
	}
	if text, _ := c.Outputs[2].DataText("text/plain"); text != "'ok'" || c.Outputs[2].Type != nbformat.OutputExecuteResult {
		t.Errorf("result = %q", text)
	}
	rows := hs.paint()
	if !containsRow(rows, "'ok'") || !containsRow(rows, "[5]") {
		t.Fatalf("labels are missing:\n%s", joinRows(rows))
	}
	if hs.s.cellRunState("c0") != "" {
		t.Fatal("the run did not end")
	}
}

func TestClearOutputWaitAndError(t *testing.T) {
	hs := runningCell(t, "r2")
	hs.deliver(
		event("r2", "c0", "stream", map[string]any{"name": "stdout", "text": "old\n"}),
		event("r2", "c0", "clear_output", map[string]any{"wait": true}),
	)
	if got := hs.s.nb.Cells[0].Outputs; len(got) != 1 || got[0].Text != "old\n" {
		t.Fatal("clear_output with wait cleared before the next output")
	}
	hs.deliver(
		event("r2", "c0", "stream", map[string]any{"name": "stdout", "text": "new\n"}),
		event("r2", "c0", "error", map[string]any{"ename": "ZeroDivisionError", "evalue": "division by zero",
			"traceback": []string{"\x1b[0;31mZeroDivisionError\x1b[0m", "line 1"}}),
		event("r2", "c0", kernelruntime.MsgRunState, map[string]any{"state": kernelruntime.RunFailed}),
	)
	c := hs.doc().Cells[0]
	if len(c.Outputs) != 2 || c.Outputs[0].Text != "new\n" || c.Outputs[1].EName != "ZeroDivisionError" {
		t.Fatalf("outputs = %+v", c.Outputs)
	}
	rows := hs.paint()
	if !containsRow(rows, "ZeroDivisionError: division by zero") {
		t.Fatalf("the error is not shown:\n%s", joinRows(rows))
	}
}

func TestClearedOutputsLeaveTheLiveScreen(t *testing.T) {
	hs := runningCell(t, "r1")
	var discarded []weak.Pointer[nbformat.Output]
	for range 24 {
		hs.deliver(event("r1", "c0", "clear_output", map[string]any{"wait": true}),
			event("r1", "c0", "stream", map[string]any{"name": "stdout", "text": strings.Repeat("x", 64<<10) + strings.Repeat("\n", 501) + "last value\n"}))
		outputs := hs.s.nb.Cells[0].Outputs
		if len(outputs) != 1 {
			t.Fatalf("expected one replacement, got %d outputs", len(outputs))
		}
		discarded = append(discarded, weak.Make(outputs[0]))
	}
	hs.deliver(event("r1", "c0", kernelruntime.MsgRunState, map[string]any{"state": kernelruntime.RunDone}))
	hs.s.scrollBy(1000)
	hs.layout()
	if !containsRow(hs.paint(), "last value") {
		t.Fatal("the last output never appeared")
	}
	hs.key("O")
	hs.layout()
	if len(hs.doc().Cells[0].Outputs) != 0 || containsRow(hs.paint(), "last value") {
		t.Fatal("Clear output left text on screen or in the notebook")
	}
	runtime.GC()
	retained := 0
	for _, ref := range discarded {
		if ref.Value() != nil {
			retained++
		}
	}
	runtime.KeepAlive(hs)
	if retained != 0 {
		t.Fatalf("the open notebook retained %d discarded outputs", retained)
	}
}

func TestKernelOutputIsCoalesced(t *testing.T) {
	hs := runningCell(t, "r1")
	before := len(hs.texts)
	hs.deliver(event("r1", "c0", "stream", map[string]any{"name": "stdout", "text": "tick\n"}))
	hs.deliver(event("r1", "c0", "stream", map[string]any{"name": "stdout", "text": "tock\n"}))
	if len(hs.texts) != before {
		t.Fatal("streamed output was written at once")
	}
	start := time.Now()
	hs.pump(func() bool { return len(hs.texts) > before })
	if len(hs.texts) != before+1 {
		t.Fatalf("writes = %d", len(hs.texts)-before)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("the coalesced write took %v", d)
	}
	if got := hs.doc().Cells[0].Outputs[0].Text; got != "tick\ntock\n" {
		t.Fatalf("stream = %q", got)
	}
}

func TestStaleResultsAreDropped(t *testing.T) {
	hs := runningCell(t, "r1")
	// An event of an older kernel generation.
	old := event("r1", "c0", "stream", map[string]any{"name": "stdout", "text": "ghost\n"})
	old.Generation = 7
	hs.deliver(old)
	// A page of a retired attachment.
	if !hs.s.Apply(eventsMsg{id: hs.s.ID(), epoch: hs.s.k.epoch + 5, kernel: "k1", page: kernelruntime.EventsPage{
		Events: []kernelruntime.Event{event("r1", "c0", "stream", map[string]any{"name": "stdout", "text": "ghost\n"})}}}) {
		t.Fatal("a stale message of this screen was not taken")
	}
	// An event of a run this screen did not start.
	hs.deliver(event("other", "c0", "stream", map[string]any{"name": "stdout", "text": "ghost\n"}))
	// An ExecuteCell answer for a run that is not in flight.
	hs.s.Apply(executeMsg{id: hs.s.ID(), epoch: hs.s.k.epoch, local: 99, run: kernelruntime.RunInfo{RunID: "x"}})
	if got := hs.s.nb.Cells[0].Outputs; len(got) != 1 || got[0].Text != "previous run\n" {
		t.Fatalf("a stale result changed the outputs: %q", got[0].Text)
	}
	if _, ok := hs.s.runs["x"]; ok {
		t.Fatal("a stale ExecuteCell answer added a run")
	}
	if hs.s.Apply(eventsMsg{id: "pane/other"}) {
		t.Fatal("a message of another screen was taken")
	}
	if hs.s.Apply("not a notebook message") {
		t.Fatal("an unknown message was taken")
	}
}

func TestSourceChangedDuringRunMarksOutputs(t *testing.T) {
	hs := runningCell(t, "r1")
	hs.deliver(event("r1", "c0", "status", map[string]any{"execution_state": "busy"}))
	hs.key("enter", "end")
	hs.typeText("!")
	hs.key("esc")
	hs.deliver(
		event("r1", "c0", "stream", map[string]any{"name": "stdout", "text": "done\n"}),
		event("r1", "c0", kernelruntime.MsgRunState, map[string]any{"state": kernelruntime.RunDone}),
	)
	c := hs.doc().Cells[0]
	if c.Source() != "work()!" || c.Outputs[0].Text != "done\n" {
		t.Fatalf("source = %q, output = %q", c.Source(), c.Outputs[0].Text)
	}
	if !containsRow(hs.paint(), "These outputs are from an older version of the cell.") {
		t.Fatal("outputs of older source are not marked")
	}
}

func TestTruncatedPageSaysSo(t *testing.T) {
	hs := runningCell(t, "r1")
	hs.s.Apply(eventsMsg{id: hs.s.ID(), epoch: hs.s.k.epoch, kernel: "k1",
		page: kernelruntime.EventsPage{Truncated: true, Next: 40}})
	if hs.s.message != "Some kernel output came too fast and is not shown." {
		t.Fatalf("message = %q", hs.s.message)
	}
	if hs.s.k.after != 40 {
		t.Fatalf("after = %d", hs.s.k.after)
	}
}

func TestLongStreamShowsItsEnd(t *testing.T) {
	hs := runningCell(t, "r1")
	text := ""
	for i := range 700 {
		text += "line " + itoa(i) + "\n"
	}
	hs.deliver(event("r1", "c0", "stream", map[string]any{"name": "stdout", "text": text}),
		event("r1", "c0", kernelruntime.MsgRunState, map[string]any{"state": kernelruntime.RunDone}))
	r := hs.s.renderCell(hs.s.nb.Cells[0])
	found := false
	for _, row := range r.rows {
		if row.line.PlainText() == "200 earlier lines are hidden." {
			found = true
		}
		if row.line.PlainText() == "line 0" {
			t.Fatal("the start of a long stream is shown")
		}
	}
	if !found {
		t.Fatal("the hidden lines are not counted")
	}
}
