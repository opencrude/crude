package commandrun

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"crude/types/command"
)

func interactiveContractCommand(mode string) (string, command.Shell) {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`set CRUDE_INTERACTIVE_CONTRACT_HELPER=%s&&"%s" -test.run=^TestInteractiveContractHelperProcess$`, mode, strings.ReplaceAll(os.Args[0], `"`, `""`)), SystemShell()
	}
	return fmt.Sprintf("CRUDE_INTERACTIVE_CONTRACT_HELPER=%s %q -test.run=^TestInteractiveContractHelperProcess$", mode, os.Args[0]), shTestShell
}

func BenchmarkInteractiveSnapshot(b *testing.B) {
	for _, size := range []int{0, 8 << 20} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			state := &asyncCmdState{info: Info{Status: AsyncRunning}}
			state.output.WriteString(strings.Repeat("data", size/4))
			b.ReportAllocs()
			for b.Loop() {
				state.outputCursor = 0
				result := interactiveResultSnapshot(1, state, time.Now(), 1000)
				if result.OutputDescriptor.TotalBytes != size || len(result.Output) > 4100 {
					b.Fatalf("bad snapshot: %+v", result.OutputDescriptor)
				}
			}
		})
	}
}

func TestInteractiveContractHelperProcess(t *testing.T) {
	switch os.Getenv("CRUDE_INTERACTIVE_CONTRACT_HELPER") {
	case "large-fail":
		fmt.Fprint(os.Stdout, strings.Repeat("界", 12000))
		fmt.Fprint(os.Stderr, strings.Repeat("stderr-evidence-", 3000))
		os.Exit(7)
	case "empty":
		os.Exit(0)
	case "running-empty":
		time.Sleep(30 * time.Second)
	case "priority":
		fmt.Printf("priority=%d;", ownPriority())
		os.Exit(0)
	case "partial-block":
		fmt.Fprint(os.Stdout, "partial stdout before cancellation\n")
		fmt.Fprint(os.Stderr, "partial stderr before cancellation\n")
		time.Sleep(30 * time.Second)
	}
}

func TestInteractiveReadDoesNotWaitOrStopTheJob(t *testing.T) {
	m := New()
	defer m.CloseAndWait()
	line, shell := interactiveContractCommand("partial-block")
	first, err := m.StartInteractive(t.Context(), InteractiveOptions{Command: line, Shell: shell}, time.Millisecond, 1000)
	if err != nil || first.SessionID == 0 {
		t.Fatalf("start: %+v %v", first, err)
	}
	info, ok := m.Check(first.OutputDescriptor.Handle)
	if !ok {
		t.Fatal("missing job")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		raw, _, _, changed, err := m.ObserveOutput(info.Ref(), 0, 1024)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "partial stderr before cancellation") {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("helper never produced output")
		}
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, err := m.WriteInteractive(cancelled, first.SessionID, "", time.Hour, 1000, nil); !errors.Is(err, context.Canceled) || !m.Running() {
		t.Fatalf("cancelled observation stopped its job: %v", err)
	}
	bound, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	seen := first.Output
	for range 2 {
		next, err := m.WriteInteractive(bound, first.SessionID, "", time.Hour, 1000, nil)
		if err != nil || next.SessionID != first.SessionID || next.ExitCode != nil || next.ExecutionID != first.ExecutionID {
			t.Fatalf("output check waited or lost ownership: %+v %v", next, err)
		}
		seen += next.Output
	}
	if strings.Count(seen, "partial stdout") != 1 || strings.Count(seen, "partial stderr") != 1 {
		t.Fatalf("output lost or repeated: %q", seen)
	}
}

func TestInteractiveReadDuringOutcomePublication(t *testing.T) {
	m := New()
	defer m.CloseAndWait()
	publishing := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	m.SetSettleObserver(func(Info) {
		close(publishing)
		<-release
	})
	line, shell := interactiveContractCommand("running-empty")
	first, err := m.StartInteractive(t.Context(), InteractiveOptions{Command: line, Shell: shell}, time.Millisecond, 1000)
	if err != nil || first.SessionID == 0 {
		t.Fatalf("start: %+v %v", first, err)
	}
	if err := m.Kill(first.OutputDescriptor.Handle); err != nil {
		t.Fatal(err)
	}
	select {
	case <-publishing:
	case <-time.After(10 * time.Second):
		t.Fatal("no settlement")
	}
	read := make(chan command.Result, 1)
	go func() {
		result, _ := m.WriteInteractive(t.Context(), first.SessionID, "", time.Hour, 1000, nil)
		read <- result
	}()
	select {
	case result := <-read:
		if !result.Cancelled || result.ExitCode != nil || result.ExecutionID != first.ExecutionID {
			t.Fatalf("wrong command outcome: %+v", result)
		}
	case <-time.After(time.Second):
		t.Fatal("read waited for the owner to finish handling the event")
	}
}

func TestInteractiveCancellationRetainsPartialEvidenceAndUnknownExit(t *testing.T) {
	mgr := New()
	defer mgr.CloseAndWait()
	command, shell := interactiveContractCommand("partial-block")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Cancel only after the real child has produced both streams. A fixed
	// 200ms wall clock could kill a race-instrumented Windows child before its
	// process startup, testing empty output rather than evidence retention.
	ready := make(chan error, 1)
	go func() {
		deadline := time.NewTimer(10 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			page, readErr := mgr.ReadOutputPage("auto-1", 0, 4096)
			if readErr == nil && strings.Contains(page.Output, "partial stdout before cancellation") && strings.Contains(page.Output, "partial stderr before cancellation") {
				ready <- nil
				cancel()
				return
			}
			select {
			case <-tick.C:
			case <-deadline.C:
				ready <- errors.New("child did not publish partial output")
				cancel()
				return
			case <-t.Context().Done():
				ready <- t.Context().Err()
				cancel()
				return
			}
		}
	}()
	result, err := mgr.StartInteractive(ctx, InteractiveOptions{Command: command, Shell: shell}, 15*time.Second, 1000)
	if readyErr := <-ready; readyErr != nil {
		t.Fatal(readyErr)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v result=%+v", err, result)
	}
	if result.ExitCode != nil || result.OutputDescriptor.Status != AsyncKilled || result.OutputDescriptor.Handle == "" {
		t.Fatalf("cancelled result=%+v", result)
	}
	if !strings.Contains(result.Output, "partial stdout before cancellation") || !strings.Contains(result.Output, "partial stderr before cancellation") {
		t.Fatalf("partial evidence lost: %+v", result)
	}
	if !strings.Contains(result.Retrieval, "exit unavailable") || strings.Contains(result.Retrieval, "exit_code=-1") {
		t.Fatalf("retrieval=%q", result.Retrieval)
	}
	info, ok := mgr.Check(result.OutputDescriptor.Handle)
	if !ok || info.Command != command || info.Status != AsyncKilled {
		t.Fatalf("retained identity=%+v ok=%t", info, ok)
	}
}

func TestInteractiveOutputContractCrossPlatform(t *testing.T) {
	t.Run("large multibyte failure is byte bounded and pageable", func(t *testing.T) {
		mgr := New()
		defer mgr.CloseAndWait()
		command, shell := interactiveContractCommand("large-fail")
		result, err := mgr.StartInteractive(t.Context(), InteractiveOptions{Command: command, Shell: shell}, 5*time.Second, 100)
		if err != nil {
			t.Fatal(err)
		}
		if result.ExitCode == nil || *result.ExitCode != 7 || result.OutputDescriptor.Status != AsyncFailed {
			t.Fatalf("terminal result=%+v", result)
		}
		if len(result.Output) > 450 || !utf8.ValidString(result.Output) {
			t.Fatalf("visible output len=%d valid=%v", len(result.Output), utf8.ValidString(result.Output))
		}
		d := result.OutputDescriptor
		if d.TotalBytes <= MaxOutputChunkBytes || d.OmittedBytes <= 0 || len(d.ShownRanges) != 2 {
			t.Fatalf("descriptor=%+v", d)
		}
		firstOmitted := d.ShownRanges[0].EndByte
		for _, want := range []string{"status=failed", "exit_code=7", fmt.Sprintf("total_bytes=%d", d.TotalBytes), fmt.Sprintf("since_byte=%d", firstOmitted), fmt.Sprintf("max_bytes=%d", DefaultOutputChunkBytes), "do not rerun"} {
			if !strings.Contains(result.Retrieval, want) {
				t.Fatalf("retrieval %q lacks %q", result.Retrieval, want)
			}
		}
		page, err := mgr.ReadOutputPage(d.Handle, firstOmitted, DefaultOutputChunkBytes)
		if err != nil {
			t.Fatal(err)
		}
		visibleBytes := len(page.Output)
		if page.OutputEncoding == "base64" {
			decoded, decodeErr := base64.StdEncoding.DecodeString(page.Output)
			if decodeErr != nil {
				t.Fatal(decodeErr)
			}
			visibleBytes = len(decoded)
		}
		if page.SinceByte != firstOmitted || visibleBytes > DefaultOutputChunkBytes || page.Descriptor.Status != AsyncFailed || !utf8.ValidString(page.Output) {
			t.Fatalf("page=%+v output_len=%d", page, len(page.Output))
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Index(string(encoded), `"retrieval"`) > strings.Index(string(encoded), `"output"`) {
			t.Fatalf("mandatory retrieval header follows output: %s", encoded)
		}
	})

	t.Run("running empty and finished empty are distinct", func(t *testing.T) {
		mgr := New()
		defer mgr.CloseAndWait()
		runningCommand, shell := interactiveContractCommand("running-empty")
		running, err := mgr.StartInteractive(t.Context(), InteractiveOptions{Command: runningCommand, Shell: shell}, 20*time.Millisecond, 100)
		if err != nil {
			t.Fatal(err)
		}
		if running.SessionID == 0 || running.ExitCode != nil || !strings.Contains(running.Retrieval, "No new bytes yet") {
			t.Fatalf("running=%+v", running)
		}
		if err := mgr.Kill(running.OutputDescriptor.Handle); err != nil {
			t.Fatal(err)
		}

		emptyCommand, shell := interactiveContractCommand("empty")
		finished, err := mgr.StartInteractive(context.Background(), InteractiveOptions{Command: emptyCommand, Shell: shell}, 5*time.Second, 100)
		if err != nil {
			t.Fatal(err)
		}
		if finished.ExitCode == nil || *finished.ExitCode != 0 || !strings.Contains(finished.Retrieval, "complete and empty") {
			t.Fatalf("finished=%+v", finished)
		}
	})
}
