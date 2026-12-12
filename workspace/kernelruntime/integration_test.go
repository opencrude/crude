package kernelruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const integrationTimeout = 60 * time.Second

// integrationService returns a service that can start the installed spec,
// or skips the test when Jupyter or the spec is not installed. Its cleanup
// closes the service and checks that no goroutine is left.
func integrationService(t *testing.T, specName string) *Service {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	baseline := runtime.NumGoroutine()
	s := New(Options{RuntimeDir: t.TempDir(), SearchPaths: realJupyterRoots, Logf: t.Logf})
	t.Cleanup(func() {
		s.Close()
		checkNoLeaks(t, baseline)
	})
	specs, err := s.Specs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(specs, func(spec Spec) bool { return spec.Name == specName }) {
		t.Skipf("the %q Jupyter kernel is not installed", specName)
	}
	return s
}

func checkNoLeaks(t *testing.T, baseline int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > baseline {
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<20)
			n := runtime.Stack(buf, true)
			t.Fatalf("goroutines: %d after Close, %d before\n%s", runtime.NumGoroutine(), baseline, buf[:n])
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startKernel(t *testing.T, s *Service, spec string) Info {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()
	info, err := s.Start(ctx, StartRequest{Notebook: filepath.Join(dir, "test.ipynb"), Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// collector reads a kernel's events in order.
type collector struct {
	t      *testing.T
	s      *Service
	kernel string
	next   uint64
	seen   []Event
}

func newCollector(t *testing.T, s *Service, kernel string) *collector {
	return &collector{t: t, s: s, kernel: kernel}
}

// until reads events until match returns true and returns that event.
func (c *collector) until(match func(Event) bool) Event {
	c.t.Helper()
	deadline := time.Now().Add(integrationTimeout)
	for _, e := range c.seen {
		if match(e) {
			return e
		}
	}
	for time.Now().Before(deadline) {
		page, err := c.s.Events(context.Background(), EventsRequest{Kernel: c.kernel, After: c.next, WaitMs: 1000})
		if err != nil {
			c.t.Fatalf("events: %v", err)
		}
		if page.Truncated {
			c.t.Fatal("events were truncated")
		}
		c.next = page.Next
		c.seen = append(c.seen, page.Events...)
		for _, e := range page.Events {
			if match(e) {
				return e
			}
		}
	}
	for _, e := range c.seen {
		c.t.Logf("seen %d %s run=%s state=%s %s", e.Seq, e.MsgType, e.RunID, e.State, e.Content[:min(len(e.Content), 120)])
	}
	c.t.Fatal("timed out waiting for a kernel event")
	return Event{}
}

// finish waits for the run's final state and returns its events.
func (c *collector) finish(runID string) (string, []Event) {
	c.t.Helper()
	final := c.until(func(e Event) bool {
		return e.RunID == runID && e.MsgType == MsgRunState && (e.State == RunDone || e.State == RunFailed || e.State == RunAborted)
	})
	var events []Event
	for _, e := range c.seen {
		if e.RunID == runID {
			events = append(events, e)
		}
	}
	return final.State, events
}

func (c *collector) execute(code string, stdin bool) RunInfo {
	c.t.Helper()
	info, err := c.s.Execute(context.Background(), ExecuteRequest{Kernel: c.kernel, CellID: "cell-" + newUUID()[:8], Code: code, SourceDigest: "digest", AllowStdin: stdin, StoreHistory: true})
	if err != nil {
		c.t.Fatal(err)
	}
	return info
}

func (c *collector) run(code string) (string, []Event) {
	c.t.Helper()
	return c.finish(c.execute(code, false).RunID)
}

func findEvent(events []Event, msgType string) (Event, bool) {
	for _, e := range events {
		if e.MsgType == msgType {
			return e, true
		}
	}
	return Event{}, false
}

func streamText(events []Event) string {
	var text strings.Builder
	for _, e := range events {
		if e.MsgType == "stream" {
			var c struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(e.Content, &c)
			text.WriteString(c.Text)
		}
	}
	return text.String()
}

func mimeData(t *testing.T, e Event) map[string]json.RawMessage {
	t.Helper()
	var c struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(e.Content, &c); err != nil {
		t.Fatal(err)
	}
	return c.Data
}

func (s *Service) testProcess(id string) *process {
	k, err := s.lookup(id)
	if err != nil {
		return nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.proc
}

func TestPythonKernel(t *testing.T) {
	s := integrationService(t, "python3")
	info := startKernel(t, s, "python3")
	if info.State != KernelIdle || info.Generation != 1 || info.LanguageInfo.Name != "python" || info.Banner == "" || info.Language != "python" {
		t.Fatalf("info %+v", info)
	}
	if info.LanguageInfo.MIMEType != "text/x-python" || info.LanguageInfo.FileExtension != ".py" || info.LanguageInfo.CodeMirrorMode != "ipython" {
		t.Fatalf("language info %+v", info.LanguageInfo)
	}
	p := s.testProcess(info.ID)
	if st, err := os.Stat(p.connFile); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Fatalf("connection file: %v %v", st, err)
	}
	if st, err := os.Stat(filepath.Dir(p.connFile)); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o700) {
		t.Fatalf("runtime folder: %v %v", st, err)
	}
	encoded, _ := json.Marshal(s.List())
	if strings.Contains(string(encoded), string(p.key)) || strings.Contains(string(encoded), p.connFile) {
		t.Fatal("kernel credentials leaked into Info")
	}
	c := newCollector(t, s, info.ID)
	c.until(func(e Event) bool { return e.MsgType == MsgKernelState && e.State == KernelIdle })

	t.Run("stream", func(t *testing.T) {
		c.t = t
		state, events := c.run("print('hello')")
		if state != RunDone || streamText(events) != "hello\n" {
			t.Fatalf("state %s text %q", state, streamText(events))
		}
		if _, ok := findEvent(events, "execute_input"); !ok {
			t.Fatal("no execute_input event")
		}
		if e, ok := findEvent(events, "execute_reply"); !ok || e.CellID == "" || e.Generation != 1 {
			t.Fatalf("execute_reply %+v", e)
		}
	})

	t.Run("execute_result", func(t *testing.T) {
		c.t = t
		state, events := c.run("1+1")
		e, ok := findEvent(events, "execute_result")
		if state != RunDone || !ok {
			t.Fatalf("state %s events %+v", state, events)
		}
		if string(mimeData(t, e)["text/plain"]) != `"2"` || e.ExecutionCount < 1 {
			t.Fatalf("execute_result %s count %d", e.Content, e.ExecutionCount)
		}
	})

	t.Run("error", func(t *testing.T) {
		c.t = t
		state, events := c.run("raise ValueError('x')")
		e, ok := findEvent(events, "error")
		if state != RunFailed || !ok || !strings.Contains(string(e.Content), `"ename": "ValueError"`) && !strings.Contains(string(e.Content), `"ename":"ValueError"`) {
			t.Fatalf("state %s error %s", state, e.Content)
		}
	})

	t.Run("matplotlib_png", func(t *testing.T) {
		c.t = t
		state, events := c.run("import matplotlib.pyplot as plt\nplt.plot([1, 2, 3])\nplt.show()")
		e, ok := findEvent(events, "display_data")
		if state != RunDone || !ok {
			t.Fatalf("state %s events %d", state, len(events))
		}
		if png := mimeData(t, e)["image/png"]; len(png) < 100 {
			t.Fatalf("no image/png in %s", e.Content[:min(200, len(e.Content))])
		}
	})

	t.Run("plotly_mimetype", func(t *testing.T) {
		c.t = t
		state, events := c.run("import plotly.io as pio\nimport plotly.graph_objects as go\npio.renderers.default = 'plotly_mimetype'\ngo.Figure(data=[go.Bar(y=[1, 3, 2])]).show()")
		e, ok := findEvent(events, "display_data")
		if state != RunDone || !ok {
			t.Fatalf("state %s events %+v", state, events)
		}
		if fig := mimeData(t, e)["application/vnd.plotly.v1+json"]; !strings.Contains(string(fig), `"bar"`) {
			t.Fatalf("no plotly figure in %s", e.Content[:min(300, len(e.Content))])
		}
	})

	t.Run("large_output_and_clear", func(t *testing.T) {
		c.t = t
		state, events := c.run("import sys\nsys.stdout.write('x' * 5_000_000)\nsys.stdout.flush()")
		if state != RunDone || len(streamText(events)) != 5_000_000 {
			t.Fatalf("state %s text %d bytes", state, len(streamText(events)))
		}
		state, events = c.run("from IPython.display import clear_output, display\nh = display('a', display_id=True)\nh.update('b')\nclear_output(wait=True)")
		for _, kind := range []string{"display_data", "update_display_data", "clear_output"} {
			if _, ok := findEvent(events, kind); !ok || state != RunDone {
				t.Fatalf("no %s event (state %s)", kind, state)
			}
		}
	})

	t.Run("stdin", func(t *testing.T) {
		c.t = t
		r := c.execute("name = input('name? ')\nprint('got', name)", true)
		req := c.until(func(e Event) bool { return e.RunID == r.RunID && e.MsgType == "input_request" })
		if !strings.Contains(string(req.Content), "name? ") {
			t.Fatalf("input_request %s", req.Content)
		}
		pending := s.List()[0].Pending
		if pending == nil || pending.RunID != r.RunID || pending.Prompt != "name? " || pending.Password {
			t.Fatalf("pending %+v", pending)
		}
		if err := s.InputReply(context.Background(), info.ID, "other-run", "x"); !errors.Is(err, ErrNoInputRequest) {
			t.Fatalf("reply to another run: %v", err)
		}
		if err := s.InputReply(context.Background(), info.ID, r.RunID, "crude"); err != nil {
			t.Fatal(err)
		}
		state, events := c.finish(r.RunID)
		if state != RunDone || streamText(events) != "got crude\n" {
			t.Fatalf("state %s text %q", state, streamText(events))
		}
		if _, ok := findEvent(events, MsgInputReply); !ok {
			t.Fatal("no input_reply event")
		}
		if s.List()[0].Pending != nil {
			t.Fatal("pending input was not cleared")
		}
	})

	t.Run("complete", func(t *testing.T) {
		c.t = t
		reply, err := s.Complete(context.Background(), info.ID, "import o", 8)
		if err != nil {
			t.Fatal(err)
		}
		if reply.Status != "ok" || !slices.Contains(reply.Matches, "os") || reply.CursorStart != 7 || reply.CursorEnd != 8 {
			t.Fatalf("complete %+v", reply)
		}
	})

	t.Run("queue_and_abort", func(t *testing.T) {
		c.t = t
		a := c.execute("import time; time.sleep(0.3); print('a')", false)
		b := c.execute("raise RuntimeError('stop')", false)
		d := c.execute("print('never')", false)
		if state, events := c.finish(a.RunID); state != RunDone || streamText(events) != "a\n" {
			t.Fatalf("first run %s", state)
		}
		if state, _ := c.finish(b.RunID); state != RunFailed {
			t.Fatalf("second run %s", state)
		}
		state, events := c.finish(d.RunID)
		if state != RunAborted || streamText(events) != "" {
			t.Fatalf("third run %s output %q", state, streamText(events))
		}
		queued := c.execute("print('next')", false)
		if state, events := c.finish(queued.RunID); state != RunDone || streamText(events) != "next\n" {
			t.Fatalf("run after abort %s", state)
		}
	})

	t.Run("concurrent_pollers", func(t *testing.T) {
		c.t = t
		start := c.next
		r := c.execute("for i in range(50): print(i)", false)
		var wg sync.WaitGroup
		results := make([]string, 2)
		for i := range results {
			wg.Go(func() {
				other := &collector{t: t, s: s, kernel: info.ID, next: start}
				_, events := other.finish(r.RunID)
				results[i] = streamText(events)
			})
		}
		wg.Wait()
		c.finish(r.RunID)
		if results[0] != results[1] || !strings.HasSuffix(results[0], "49\n") {
			t.Fatalf("pollers disagree: %q %q", results[0], results[1])
		}
	})

	t.Run("interrupt", func(t *testing.T) {
		c.t = t
		r := c.execute("import time\ntime.sleep(30)", false)
		c.until(func(e Event) bool { return e.RunID == r.RunID && e.MsgType == MsgRunState && e.State == RunRunning })
		time.Sleep(200 * time.Millisecond)
		started := time.Now()
		if err := s.Interrupt(context.Background(), info.ID); err != nil {
			t.Fatal(err)
		}
		state, events := c.finish(r.RunID)
		e, ok := findEvent(events, "error")
		if state != RunFailed || !ok || !strings.Contains(string(e.Content), "KeyboardInterrupt") {
			t.Fatalf("state %s error %s", state, e.Content)
		}
		if time.Since(started) > 10*time.Second {
			t.Fatal("the interrupt took too long")
		}
		if state, _ := c.run("1"); state != RunDone {
			t.Fatalf("kernel after interrupt: %s", state)
		}
		if got := s.List()[0].State; got != KernelIdle {
			t.Fatalf("kernel state %s", got)
		}
	})

	t.Run("restart", func(t *testing.T) {
		c.t = t
		if state, _ := c.run("foo = 42"); state != RunDone {
			t.Fatal(state)
		}
		old := s.testProcess(info.ID)
		pending := c.execute("import time; time.sleep(20)", false)
		c.until(func(e Event) bool { return e.RunID == pending.RunID && e.State == RunRunning })
		restarted, err := s.Restart(context.Background(), info.ID)
		if err != nil {
			t.Fatal(err)
		}
		if restarted.Generation != 2 || restarted.State != KernelIdle {
			t.Fatalf("restarted %+v", restarted)
		}
		if state, _ := c.finish(pending.RunID); state != RunAborted {
			t.Fatalf("pending run %s", state)
		}
		if _, err := os.Stat(old.connFile); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("old connection file: %v", err)
		}
		if processAlive(old.pid) {
			t.Fatal("the old kernel process is alive")
		}
		r := c.execute("foo", false)
		if r.Generation != 2 {
			t.Fatalf("run generation %d", r.Generation)
		}
		state, events := c.finish(r.RunID)
		e, _ := findEvent(events, "error")
		if state != RunFailed || !strings.Contains(string(e.Content), "NameError") {
			t.Fatalf("state %s error %s", state, e.Content)
		}
		for _, e := range c.seen {
			if e.RunID == r.RunID && e.Generation != 2 {
				t.Fatalf("event of generation %d after restart", e.Generation)
			}
		}
	})

	t.Run("shutdown", func(t *testing.T) {
		c.t = t
		p := s.testProcess(info.ID)
		if err := s.Shutdown(context.Background(), info.ID); err != nil {
			t.Fatal(err)
		}
		if processAlive(p.pid) {
			t.Fatal("the kernel process is alive after shutdown")
		}
		if _, err := os.Stat(p.connFile); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("connection file: %v", err)
		}
		if len(s.List()) != 0 {
			t.Fatal("the kernel is still listed")
		}
		if _, err := s.Execute(context.Background(), ExecuteRequest{Kernel: info.ID, Code: "1"}); !errors.Is(err, ErrKernelNotFound) {
			t.Fatalf("execute after shutdown: %v", err)
		}
	})
}

func TestPythonKernelQueuedDuringRestart(t *testing.T) {
	s := integrationService(t, "python3")
	info := startKernel(t, s, "python3")
	c := newCollector(t, s, info.ID)
	done := make(chan error, 1)
	go func() {
		_, err := s.Restart(context.Background(), info.ID)
		done <- err
	}()
	c.until(func(e Event) bool { return e.MsgType == MsgKernelState && e.State == KernelRestarting })
	r := c.execute("print('after restart')", false)
	if r.Generation != 2 {
		t.Fatalf("generation %d", r.Generation)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if state, events := c.finish(r.RunID); state != RunDone || streamText(events) != "after restart\n" {
		t.Fatalf("state %s text %q", state, streamText(events))
	}
}

func TestPythonKernelDeath(t *testing.T) {
	s := integrationService(t, "python3")
	info := startKernel(t, s, "python3")
	c := newCollector(t, s, info.ID)
	r := c.execute("import os\nos._exit(3)", false)
	state, _ := c.finish(r.RunID)
	if state != RunFailed {
		t.Fatalf("run state %s", state)
	}
	dead := c.until(func(e Event) bool { return e.MsgType == MsgKernelState && e.State == KernelDead })
	if !strings.Contains(string(dead.Content), `"died"`) {
		t.Fatalf("dead event %s", dead.Content)
	}
	if _, err := s.Execute(context.Background(), ExecuteRequest{Kernel: info.ID, Code: "1"}); !errors.Is(err, ErrKernelDead) {
		t.Fatalf("execute on a dead kernel: %v", err)
	}
	if _, err := s.Restart(context.Background(), info.ID); err != nil {
		t.Fatal(err)
	}
	if state, _ := c.run("1"); state != RunDone {
		t.Fatalf("after restart %s", state)
	}
}

func TestBashKernel(t *testing.T) {
	s := integrationService(t, "bash")
	info := startKernel(t, s, "bash")
	if info.Language != "bash" {
		t.Fatalf("info %+v", info)
	}
	c := newCollector(t, s, info.ID)
	state, events := c.run("echo hi")
	if state != RunDone || streamText(events) != "hi\n" {
		t.Fatalf("state %s text %q", state, streamText(events))
	}
}

func TestStartFailures(t *testing.T) {
	baseline := runtime.NumGoroutine()
	root := t.TempDir()
	writeSpec(t, root, "exits", `{"argv":["`+filepath.ToSlash(os.Args[0])+`","-test.run=^$","{connection_file}"],"display_name":"Exits","language":"none"}`)
	writeSpec(t, root, "missing", `{"argv":["crude-no-such-kernel-program"],"display_name":"Missing","language":"none"}`)
	s := New(Options{RuntimeDir: t.TempDir(), SearchPaths: []string{root}, Logf: t.Logf})
	ctx, cancel := context.WithTimeout(context.Background(), integrationTimeout)
	defer cancel()
	notebook := filepath.Join(t.TempDir(), "n.ipynb")
	if _, err := s.Start(ctx, StartRequest{Notebook: notebook, Spec: "exits"}); err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Fatalf("exiting kernel: %v", err)
	}
	if _, err := s.Start(ctx, StartRequest{Notebook: notebook, Spec: "missing"}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing program: %v", err)
	}
	if _, err := s.Start(ctx, StartRequest{Notebook: notebook, Spec: "nope"}); !errors.Is(err, ErrSpecNotFound) {
		t.Fatalf("unknown spec: %v", err)
	}
	if _, err := s.Start(ctx, StartRequest{Notebook: "relative.ipynb", Spec: "exits"}); err == nil {
		t.Fatal("relative notebook accepted")
	}
	if len(s.List()) != 0 {
		t.Fatalf("failed kernels are listed: %+v", s.List())
	}
	entries, _ := os.ReadDir(s.opts.RuntimeDir)
	if len(entries) != 0 {
		t.Fatalf("connection files left: %v", entries)
	}
	s.Close()
	if _, err := s.Start(ctx, StartRequest{Notebook: notebook, Spec: "exits"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("start after close: %v", err)
	}
	checkNoLeaks(t, baseline)
}

// Close during a start cancels it and joins the kernel.
func TestCloseCancelsStart(t *testing.T) {
	s := integrationService(t, "python3")
	errs := make(chan error, 1)
	go func() {
		_, err := s.Start(context.Background(), StartRequest{Notebook: filepath.Join(t.TempDir(), "n.ipynb"), Spec: "python3"})
		errs <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for len(s.List()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	s.Close()
	select {
	case err := <-errs:
		if err == nil {
			t.Fatal("start succeeded after Close")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Close did not end the start")
	}
}
