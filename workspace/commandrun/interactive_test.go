//go:build !windows

package commandrun

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestInteractiveExecPipesAndPTY(t *testing.T) {
	for _, tty := range []bool{false, true} {
		t.Run(map[bool]string{false: "pipes", true: "pty"}[tty], func(t *testing.T) {
			mgr := New()
			defer mgr.CloseAndWait()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result, err := mgr.StartInteractive(ctx, InteractiveOptions{Command: "printf ready; read x; printf 'reply:%s' \"$x\"", Shell: shTestShell, TTY: tty}, 50*time.Millisecond, 1000)
			if err != nil || result.SessionID == 0 {
				t.Fatalf("start %+v %v", result, err)
			}
			output := result.Output
			// Completion, not a one-second scheduling budget, owns the result.
			result, err = mgr.WriteInteractive(ctx, result.SessionID, "hello\n", time.Hour, 1000, nil)
			if err != nil || result.ExitCode == nil || *result.ExitCode != 0 || !strings.Contains(output+result.Output, "ready") || !strings.Contains(result.Output, "reply:hello") {
				t.Fatalf("continue %+v %v", result, err)
			}
		})
	}
}

func TestInteractiveExecCancellationAndShutdown(t *testing.T) {
	mgr := New()
	result, err := mgr.StartInteractive(t.Context(), InteractiveOptions{Command: "sleep 60", Shell: shTestShell}, time.Millisecond, 1000)
	if err != nil || result.SessionID == 0 {
		t.Fatalf("%+v %v", result, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := mgr.WriteInteractive(ctx, result.SessionID, "", time.Second, 1000, nil); err == nil {
		t.Fatal("cancel not observed")
	}
	mgr.CloseAndWait()
	if mgr.Running() {
		t.Fatal("process survived close")
	}
	if _, err := mgr.StartInteractive(t.Context(), InteractiveOptions{Command: "echo no"}, time.Millisecond, 10); err == nil {
		t.Fatal("closed manager launched a process")
	}
}

func TestInteractiveReadWhileWriterAwaitsExit(t *testing.T) {
	m := New()
	defer m.CloseAndWait()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	first, err := m.StartInteractive(ctx, InteractiveOptions{
		Command: `read line; printf 'received:%s' "$line"; read more`, Shell: shTestShell,
	}, time.Millisecond, 1000)
	if err != nil || first.SessionID == 0 {
		t.Fatalf("launch: %+v %v", first, err)
	}
	job, ok := m.Check(first.OutputDescriptor.Handle)
	if !ok {
		t.Fatal("lost job")
	}
	writer, stop := context.WithCancel(ctx)
	defer stop()
	reply := make(chan error, 1)
	go func() {
		_, err := m.WriteInteractive(writer, first.SessionID, "hello\n", time.Hour, 1000, nil)
		reply <- err
	}()
	for {
		raw, _, _, changed, err := m.ObserveOutput(job.Ref(), 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) == "received:hello" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("writer did not reach command")
		case <-changed:
		}
	}
	read, err := m.WriteInteractive(ctx, first.SessionID, "", time.Hour, 1000, nil)
	if err != nil || read.Output != "received:hello" || read.SessionID != first.SessionID {
		t.Fatalf("read waited behind input: %+v %v", read, err)
	}
	stop()
	if err := <-reply; !errors.Is(err, context.Canceled) || m.Running() {
		t.Fatalf("cancelling the actual write did not stop its process: %v", err)
	}
}

func TestInteractiveExecRetainsTruncatedOutputWithExactRetrieval(t *testing.T) {
	mgr := New()
	defer mgr.CloseAndWait()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result, err := mgr.StartInteractive(ctx, InteractiveOptions{
		Command: "printf '%05000d' 0",
		Shell:   shTestShell,
	}, time.Hour, 100) // wakes on exact process completion, not elapsed time
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode == nil || *result.ExitCode != 0 || result.OriginalTokenCount == 0 {
		t.Fatalf("terminal result=%+v", result)
	}
	d := result.OutputDescriptor
	if d.Handle == "" || d.Status != AsyncCompleted || d.TotalBytes != 5000 || d.OmittedBytes <= 0 || len(d.ShownRanges) != 2 {
		t.Fatalf("descriptor=%+v", d)
	}
	if !strings.Contains(result.Retrieval, `read_async_output(handle="`+d.Handle+`"`) || !strings.Contains(result.Retrieval, "do not rerun") {
		t.Fatalf("retrieval=%q", result.Retrieval)
	}
	page, err := mgr.ReadOutputPage(d.Handle, d.ShownRanges[0].EndByte, 128)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Output) != 128 || page.NextByte != d.ShownRanges[0].EndByte+128 || page.Descriptor.Status != AsyncCompleted {
		t.Fatalf("page=%+v", page)
	}
}
