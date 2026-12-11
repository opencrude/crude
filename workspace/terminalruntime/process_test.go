//go:build cgo

package terminalruntime

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"crude/internal/terminalvt"
	"crude/internal/testterminal"
)

func TestTerminalServiceRetainsNativeChildLifecycle(t *testing.T) {
	svc, _ := testTerminalService(t)
	owner := Controller{"controller", 1}
	cmd, args := testterminal.Command(t, "echo", "LIFECYCLE-READY\r\n")
	info, err := svc.Create(CreateOptions{Command: cmd, Args: args, Cols: 40, Rows: 5})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := svc.Acquire(info.ID, owner)
	if err != nil {
		t.Fatal(err)
	}
	latest := uint64(0)
	wait := func(text, kind string) OutputEvent {
		t.Helper()
		hit, err := svc.WaitOutput(t.Context(), owner, OutputWait{IDs: []string{info.ID}, After: map[string]uint64{info.ID: latest}, Text: text, Exit: kind == "exit", TimeoutMS: 3000})
		if err != nil || hit.Kind != kind {
			t.Fatalf("wait %s/%s: %+v %v", kind, text, hit, err)
		}
		latest = hit.Sequence
		return hit
	}
	status := func(state ProcessState) {
		t.Helper()
		got, err := svc.ProcessStatus(info.ID, owner)
		if err != nil || got.State != state || got.ObservedAt.IsZero() {
			t.Fatalf("want %s: %+v %v", state, got, err)
		}
	}
	wait("LIFECYCLE-READY", "match")
	status(ProcessRunning)
	quiet, err := svc.WaitOutput(t.Context(), owner, OutputWait{IDs: []string{info.ID}, QuietMS: 25, TimeoutMS: 2000})
	if err != nil || quiet.Kind != "quiet" {
		t.Fatalf("no quiet observation: %+v %v", quiet, err)
	}
	status(ProcessRunning)
	if err := svc.ControlProcess(lease, "stop"); err != nil {
		t.Fatal(err)
	}
	status(ProcessStopped)
	if err := svc.Input(lease, []byte("after-resume\r\n")); err != nil {
		t.Fatal(err)
	}
	silent, err := svc.WaitOutput(t.Context(), owner, OutputWait{IDs: []string{info.ID}, After: map[string]uint64{info.ID: latest}, Text: "after-resume", TimeoutMS: 80})
	if err != nil || silent.Kind != "timeout" {
		t.Fatalf("suspended process handled input: %+v %v", silent, err)
	}
	if err := svc.ControlProcess(lease, "resume"); err != nil {
		t.Fatal(err)
	}
	wait("after-resume", "match")
	status(ProcessRunning)
	if err := svc.ControlProcess(lease, "kill"); err != nil {
		t.Fatal(err)
	}
	if got := wait("", "exit"); got.ProcessState != ProcessKilled {
		t.Fatalf("kill looked like a normal exit: %+v", got)
	}
	status(ProcessKilled)
	if err := svc.ControlProcess(lease, "resume"); err == nil {
		t.Fatal("a killed terminal accepted resume")
	}
}

func TestTerminalServiceHundredPTYLifecycle(t *testing.T) {
	if testing.Short() || os.Getenv("CRUDE_TEST_TERMINAL_SCALE") != "1" {
		t.Skip("opt-in 100 live PTY workload")
	}
	svc, _ := testTerminalService(t)
	owner := Controller{"scale", 1}
	leases := make([]Lease, 0, 100)
	var before, during, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	for i := range 100 {
		role := []string{"burst-after-key", "echo", "idle", "idle"}[i%4]
		var payload []string
		switch role {
		case "burst-after-key":
			payload = []string{fmt.Sprintf("BURST-FINAL-%03d", i)}
		case "echo":
			payload = []string{"ECHO-READY"}
		}
		cmd, args := testterminal.Command(t, role, payload...)
		info, err := svc.Create(CreateOptions{Command: cmd, Args: args, Cols: 40, Rows: 5})
		if err != nil {
			t.Fatalf("create PTY %d: %v", i, err)
		}
		lease, err := svc.Acquire(info.ID, owner)
		if err != nil {
			t.Fatal(err)
		}
		leases = append(leases, lease)
	}
	runtime.GC()
	runtime.ReadMemStats(&during)
	if got := len(svc.manager.List()); got != 100 {
		t.Fatalf("expected 100 distinct PTYs, found %d", got)
	}
	wait := func(lease Lease, filter OutputWait, kind string) OutputEvent {
		t.Helper()
		filter.IDs = []string{lease.TerminalID}
		filter.TimeoutMS = 15000
		result, err := svc.WaitOutput(t.Context(), owner, filter)
		if err != nil || result.Kind != kind {
			t.Fatalf("PTY %s: want %s, got %+v %v", lease.TerminalID, kind, result, err)
		}
		return result
	}
	status := func(lease Lease, want ProcessState) {
		t.Helper()
		got, err := svc.ProcessStatus(lease.TerminalID, owner)
		if err != nil || got.State != want {
			t.Fatalf("PTY %s: want %s, got %+v %v", lease.TerminalID, want, got, err)
		}
	}
	for i, lease := range leases {
		status(lease, ProcessRunning)
		if i%4 == 0 {
			wait(lease, OutputWait{After: map[string]uint64{lease.TerminalID: 0}, Text: "CHILD_READY"}, "match")
		}
	}
	for i, lease := range leases {
		if i%4 == 0 {
			if err := svc.Input(lease, []byte{' '}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i, lease := range leases {
		switch i % 4 {
		case 1:
			ready := wait(lease, OutputWait{After: map[string]uint64{lease.TerminalID: 0}, Text: "ECHO-READY"}, "match")
			if err := svc.ControlProcess(lease, "stop"); err != nil {
				t.Fatal(err)
			}
			status(lease, ProcessStopped)
			if err := svc.Input(lease, []byte("RESUMED")); err != nil {
				t.Fatal(err)
			}
			if err := svc.ControlProcess(lease, "resume"); err != nil {
				t.Fatal(err)
			}
			wait(lease, OutputWait{After: map[string]uint64{lease.TerminalID: ready.Sequence}, Text: "RESUMED"}, "match")
			status(lease, ProcessRunning)
		case 2:
			wait(lease, OutputWait{QuietMS: 20}, "quiet")
			status(lease, ProcessRunning)
		}
		if i%4 != 0 {
			if err := svc.ControlProcess(lease, "kill"); err != nil {
				t.Fatalf("kill PTY %d: %v", i, err)
			}
		}
	}
	var retained, responseBytes int
	for i, lease := range leases {
		exit := wait(lease, OutputWait{Exit: true}, "exit")
		if i%4 != 0 {
			if exit.ProcessState != ProcessKilled {
				t.Fatalf("kill PTY %d: %+v", i, exit)
			}
			continue
		}
		if exit.ProcessState != ProcessExited || exit.ExitCode != 0 {
			t.Fatalf("burst PTY %d: %+v", i, exit)
		}
		status(lease, ProcessExited)
		zero := uint64(0)
		page, err := svc.ReadOutput(owner, OutputQuery{ID: lease.TerminalID, After: &zero})
		if err != nil || !page.Gap || !page.More || page.Latest != exit.Sequence {
			t.Fatalf("burst PTY %d: gap=%v more=%v latest=%d exit=%d, %v", i, page.Gap, page.More, page.Latest, exit.Sequence, err)
		}
		flag := fmt.Sprintf("BURST-FINAL-%03d", i)
		event, err := svc.WaitOutput(t.Context(), owner, OutputWait{
			IDs: []string{lease.TerminalID}, After: map[string]uint64{lease.TerminalID: page.Oldest - 1},
			Text: flag, Exit: true, TimeoutMS: 3000,
		})
		if err != nil || event.Kind != "match" || event.Match != flag {
			rows, _ := svc.Rows(lease.TerminalID, terminalvt.RowRequest{Start: -1, Count: 5})
			t.Fatalf("burst PTY %d: match=%+v visible=%q, %v", i, event, terminalText(rows), err)
		}
		// A match can span chunks. Its sequence and time identify the chunk
		// containing the last byte, even when timestamps tie.
		afterMatch := event.Sequence - 1
		page, err = svc.ReadOutput(owner, OutputQuery{ID: lease.TerminalID, After: &afterMatch, From: event.Time, Until: event.Time.Add(time.Nanosecond)})
		if err != nil || page.Gap || len(page.Chunks) == 0 || page.Chunks[0].Sequence != event.Sequence || !page.Chunks[0].Time.Equal(event.Time) {
			t.Fatalf("burst PTY %d lost exact output evidence for %q: %v", i, flag, err)
		}
		for _, chunk := range page.Chunks {
			responseBytes += len(chunk.Text)
		}
		svc.mu.Lock()
		size := svc.items[lease.TerminalID].output.size
		svc.mu.Unlock()
		if size > terminalHistoryBytes {
			t.Fatalf("burst PTY %d retained %d bytes", i, size)
		}
		retained += size
	}
	elapsed := time.Since(start)
	runtime.GC()
	runtime.ReadMemStats(&after)
	t.Logf("100 PTYs in %s: live Go heap delta at create=%d, after workload=%d; burst journals=%d bytes, raw range reads=%d bytes (not peak RSS or model tokens)",
		elapsed, int64(during.HeapAlloc)-int64(before.HeapAlloc), int64(after.HeapAlloc)-int64(before.HeapAlloc), retained, responseBytes)
}
