package notebookview

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/text/nbformat"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/kernelruntime"
)

// fakeKernels is a NotebookKernels that keeps kernels and events in memory.
type fakeKernels struct {
	mu       sync.Mutex
	specs    []kernelruntime.Spec
	kernels  []kernelruntime.Info
	events   []kernelruntime.Event
	seq      uint64
	wake     chan struct{}
	executes []kernelruntime.ExecuteRequest
	answers  []string
	requests []kernelruntime.EventsRequest
	starts   []string
	controls []string
	// eventErrs fail the next KernelEvents calls.
	eventErrs []error
	runSeq    int
	completes []string
	reply     kernelruntime.CompleteReply
}

func newFakeKernels() *fakeKernels {
	return &fakeKernels{
		specs: []kernelruntime.Spec{{Name: "python3", DisplayName: "Python 3", Language: "python"},
			{Name: "ir", DisplayName: "R", Language: "R"}},
		wake: make(chan struct{}),
	}
}

func (f *fakeKernels) KernelSpecs(context.Context, kernelruntime.SourceRequest) ([]kernelruntime.Spec, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]kernelruntime.Spec(nil), f.specs...), nil
}

func (f *fakeKernels) ListKernels(context.Context) ([]kernelruntime.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]kernelruntime.Info(nil), f.kernels...), nil
}

func (f *fakeKernels) StartKernel(_ context.Context, path, sourceID, spec string) (kernelruntime.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, path)
	info := kernelruntime.Info{ID: "k" + itoa(len(f.kernels)+1), Notebook: path, Spec: spec, Source: kernelruntime.Source{ID: sourceID}, DisplayName: "Python 3",
		Language: "python", Generation: 1, State: kernelruntime.KernelIdle}
	f.kernels = append(f.kernels, info)
	return info, nil
}

func (f *fakeKernels) info(kernel string) kernelruntime.Info {
	for _, k := range f.kernels {
		if k.ID == kernel {
			return k
		}
	}
	return kernelruntime.Info{}
}

func (f *fakeKernels) ExecuteCell(_ context.Context, req kernelruntime.ExecuteRequest) (kernelruntime.RunInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.executes = append(f.executes, req)
	f.runSeq++
	info := f.info(req.Kernel)
	return kernelruntime.RunInfo{RunID: "run" + itoa(f.runSeq), CellID: req.CellID, SourceDigest: req.SourceDigest,
		Generation: info.Generation, State: kernelruntime.RunQueued}, nil
}

// emit appends events to the log and wakes waiting pollers.
func (f *fakeKernels) emit(events ...kernelruntime.Event) {
	f.mu.Lock()
	for _, ev := range events {
		f.seq++
		ev.Seq = f.seq
		f.events = append(f.events, ev)
	}
	close(f.wake)
	f.wake = make(chan struct{})
	f.mu.Unlock()
}

func (f *fakeKernels) KernelEvents(ctx context.Context, req kernelruntime.EventsRequest) (kernelruntime.EventsPage, error) {
	deadline := time.After(time.Duration(req.WaitMs) * time.Millisecond)
	for {
		f.mu.Lock()
		f.requests = append(f.requests, req)
		if len(f.eventErrs) > 0 {
			err := f.eventErrs[0]
			f.eventErrs = f.eventErrs[1:]
			f.mu.Unlock()
			return kernelruntime.EventsPage{}, err
		}
		info := f.info(req.Kernel)
		if info.ID == "" {
			f.mu.Unlock()
			return kernelruntime.EventsPage{}, kernelruntime.ErrKernelNotFound
		}
		page := kernelruntime.EventsPage{Info: info}
		if req.After == math.MaxUint64 || req.After > f.seq {
			page.Next = f.seq
			f.mu.Unlock()
			return page, nil
		}
		for _, ev := range f.events {
			if ev.Seq > req.After {
				page.Events = append(page.Events, ev)
			}
		}
		if len(page.Events) > 0 || req.WaitMs == 0 {
			page.Next = req.After
			if n := len(page.Events); n > 0 {
				page.Next = page.Events[n-1].Seq
			}
			f.mu.Unlock()
			return page, nil
		}
		wake := f.wake
		f.mu.Unlock()
		select {
		case <-ctx.Done():
			return kernelruntime.EventsPage{}, ctx.Err()
		case <-deadline:
			return kernelruntime.EventsPage{Next: req.After, Info: info}, nil
		case <-wake:
		}
	}
}

func (f *fakeKernels) AnswerKernelInput(_ context.Context, _, runID, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, runID+"="+value)
	return nil
}

func (f *fakeKernels) InterruptKernel(_ context.Context, kernel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.controls = append(f.controls, "interrupt "+kernel)
	return nil
}

func (f *fakeKernels) RestartKernel(_ context.Context, kernel string) (kernelruntime.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.controls = append(f.controls, "restart "+kernel)
	for i := range f.kernels {
		if f.kernels[i].ID == kernel {
			f.kernels[i].Generation++
			return f.kernels[i], nil
		}
	}
	return kernelruntime.Info{}, kernelruntime.ErrKernelNotFound
}

func (f *fakeKernels) ShutdownKernel(_ context.Context, kernel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.controls = append(f.controls, "shutdown "+kernel)
	return nil
}

func (f *fakeKernels) CompleteCode(_ context.Context, _, code string, cursor int) (kernelruntime.CompleteReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.completes = append(f.completes, code[:min(len(code), cursor)])
	return f.reply, nil
}

func (f *fakeKernels) snapshot() (executes []kernelruntime.ExecuteRequest, answers, controls []string, requests []kernelruntime.EventsRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]kernelruntime.ExecuteRequest(nil), f.executes...), append([]string(nil), f.answers...),
		append([]string(nil), f.controls...), append([]kernelruntime.EventsRequest(nil), f.requests...)
}

// harness mounts a screen in a Host and collects what its workers post.
type harness struct {
	restarts []restartAsk // questions without an answer
	t        *testing.T
	path     string
	s        *Screen
	host     *ui.Host
	msgs     chan tea.Msg
	texts    []string
	w, h     int
}

func newHarness(t *testing.T, w, h int) *harness {
	t.Helper()
	hs := &harness{t: t, msgs: make(chan tea.Msg, 4096), w: w, h: h}
	hs.path = filepath.Join(t.TempDir(), "test.ipynb")
	// The toolbar snapshots specify the icon font, not the machine's
	// auto-detected terminal preference.
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	hs.s = New(th, "pane/notebook", func(msg tea.Msg) { hs.msgs <- msg })
	hs.s.SetChangeHandler(func(text string) {
		hs.texts = append(hs.texts, text)
	})
	hs.s.SetRestartHandler(func(runAll bool, restart func()) { hs.restarts = append(hs.restarts, restartAsk{runAll, restart}) })
	t.Cleanup(hs.s.Close)
	hs.host = ui.NewHost(th, hs.s)
	hs.host.Resize(w, h)
	return hs
}

// restartAsk is one question to restart the kernel.
type restartAsk struct {
	runAll bool
	yes    func()
}

// agree answers the last question to restart with yes.
func (hs *harness) agree(runAll bool) {
	hs.t.Helper()
	if len(hs.restarts) == 0 {
		hs.t.Fatal("the restart does not ask first")
	}
	ask := hs.restarts[len(hs.restarts)-1]
	hs.restarts = hs.restarts[:len(hs.restarts)-1]
	if ask.runAll != runAll {
		hs.t.Fatalf("the question is about running all cells: %v", ask.runAll)
	}
	ask.yes()
	hs.layout()
}

// open sets a notebook and lays the screen out.
func (hs *harness) open(text string) {
	hs.t.Helper()
	hs.s.SetDocument(hs.path, text, 1)
	hs.layout()
	hs.host.Focus(hs.s.ID())
}

// layout lays the screen out again.
func (hs *harness) layout() {
	hs.host.RefreshLayout()
	hs.host.Layout()
}

// key sends key presses, written as Key.String values, to the focused
// component.
func (hs *harness) key(keys ...string) {
	hs.t.Helper()
	for _, k := range keys {
		hs.host.Handle(keyMsg(k))
		hs.echo()
		if hs.s.NeedsLayout() {
			hs.host.RefreshLayout()
		}
		hs.host.Layout()
	}
}

// typeText types text into the focused component.
func (hs *harness) typeText(text string) {
	hs.t.Helper()
	for _, r := range text {
		hs.host.Handle(tea.KeyPressMsg{Code: r, Text: string(r)})
		hs.echo()
		hs.host.RefreshLayout()
		hs.host.Layout()
	}
}

// keyMsg builds a key press from its Key.String form.
func keyMsg(k string) tea.KeyPressMsg {
	var mod tea.KeyMod
	parts := strings.Split(k, "+")
	name := parts[len(parts)-1]
	if strings.HasSuffix(k, "++") {
		name = "+"
		parts = parts[:len(parts)-1]
	}
	for _, p := range parts[:len(parts)-1] {
		switch p {
		case "ctrl":
			mod |= tea.ModCtrl
		case "shift":
			mod |= tea.ModShift
		case "alt":
			mod |= tea.ModAlt
		}
	}
	codes := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "up": tea.KeyUp, "down": tea.KeyDown,
		"tab": tea.KeyTab, "backspace": tea.KeyBackspace, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown,
		"home": tea.KeyHome, "end": tea.KeyEnd, "left": tea.KeyLeft, "right": tea.KeyRight, "space": tea.KeySpace}
	if code, ok := codes[name]; ok {
		return tea.KeyPressMsg{Code: code, Mod: mod}
	}
	r := []rune(name)[0]
	if mod == 0 {
		return tea.KeyPressMsg{Code: r, Text: name}
	}
	if mod == tea.ModShift && len(name) == 1 {
		return tea.KeyPressMsg{Code: r, Mod: mod, Text: strings.ToUpper(name)}
	}
	return tea.KeyPressMsg{Code: r, Mod: mod}
}

// pump applies posted messages until done reports true.
func (hs *harness) pump(done func() bool) {
	hs.t.Helper()
	deadline := time.After(10 * time.Second)
	for !done() {
		select {
		case msg := <-hs.msgs:
			hs.s.Apply(msg)
			// The owner writes emitted text back into the editor.
			hs.echo()
			hs.layout()
		case <-deadline:
			hs.t.Fatal("timed out")
		}
	}
}

// drain applies the messages that arrive within d.
func (hs *harness) drain(d time.Duration) {
	hs.t.Helper()
	timer := time.After(d)
	for {
		select {
		case msg := <-hs.msgs:
			hs.s.Apply(msg)
			hs.echo()
			hs.layout()
		case <-timer:
			return
		}
	}
}

// echo writes the newest emitted text back as the shell does.
func (hs *harness) echo() {
	if n := len(hs.texts); n > 0 && hs.texts[n-1] != hs.s.lastText {
		return
	}
	if n := len(hs.texts); n > 0 {
		hs.s.SetDocument(hs.s.Path(), hs.texts[n-1], hs.s.revision+1)
	}
}

// doc parses the newest emitted text.
func (hs *harness) doc() *nbformat.Notebook {
	hs.t.Helper()
	if len(hs.texts) == 0 {
		hs.t.Fatal("no document was emitted")
	}
	nb, err := nbformat.Parse([]byte(hs.texts[len(hs.texts)-1]))
	if err != nil {
		hs.t.Fatalf("emitted text is not valid: %v", err)
	}
	return nb
}

// sources lists the cell types and sources of nb.
func sources(nb *nbformat.Notebook) []string {
	var out []string
	for _, c := range nb.Cells {
		out = append(out, string(c.Type)+":"+c.Source())
	}
	return out
}

// paint paints the host and returns its rows with trailing spaces removed.
func (hs *harness) paint() []string {
	buf := surface.NewCellBuffer(hs.w, hs.h)
	hs.host.Paint(buf)
	return bufferRows(buf)
}

func bufferRows(buf *surface.CellBuffer) []string {
	rows := make([]string, buf.Height())
	for y := range buf.Height() {
		var b strings.Builder
		for x := 0; x < buf.Width(); x++ {
			if c := buf.Get(x, y); c.Char != 0 {
				b.WriteRune(c.Char)
			}
		}
		rows[y] = strings.TrimRight(b.String(), " ")
	}
	return rows
}

// notebook builds notebook JSON from cells. A code cell may carry outputs.
type testCell struct {
	typ     string
	source  string
	outputs []map[string]any
	count   any
	id      string
}

func notebook(cells ...testCell) string {
	var list []map[string]any
	for i, c := range cells {
		m := map[string]any{"cell_type": c.typ, "metadata": map[string]any{}, "source": c.source}
		id := c.id
		if id == "" {
			id = "c" + itoa(i)
		}
		m["id"] = id
		if c.typ == "code" {
			outs := c.outputs
			if outs == nil {
				outs = []map[string]any{}
			}
			m["outputs"] = outs
			m["execution_count"] = c.count
		}
		list = append(list, m)
	}
	doc := map[string]any{"nbformat": 4, "nbformat_minor": 5, "cells": list, "metadata": map[string]any{
		"kernelspec":    map[string]any{"name": "python3", "display_name": "Python 3", "language": "python"},
		"language_info": map[string]any{"name": "python"},
	}}
	raw, err := json.MarshalIndent(doc, "", " ")
	if err != nil {
		panic(err)
	}
	return string(raw) + "\n"
}

func event(run, cell, msgType string, content any) kernelruntime.Event {
	raw, err := json.Marshal(content)
	if err != nil {
		panic(err)
	}
	return kernelruntime.Event{Generation: 1, RunID: run, CellID: cell, MsgType: msgType, Content: raw}
}

var errBroken = errors.New("connection refused")

func (f *fakeKernels) startPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.starts...)
}

func hostContext() ui.EventContext { return ui.EventContext{} }

func uiAction(id string) ui.Action { return ui.Action{ID: id} }
