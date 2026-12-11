//go:build cgo

package terminalruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/internal/terminalvt"
	"crude/internal/testterminal"
)

func TestTerminalOutputQueryOmitsUnsetTimes(t *testing.T) {
	query := OutputQuery{ID: "terminal", Until: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}
	data, err := json.Marshal(query)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), `{"id":"terminal","until":"2026-12-11T12:00:00Z"}`; got != want {
		t.Fatalf("query encoded as %s, want %s", got, want)
	}
}

func TestTerminalServiceRetainsOverwrittenOutputAndWakesEachWait(t *testing.T) {
	svc, _ := testTerminalService(t)
	cmd, args := testterminal.Command(t, "idle")
	terminal, err := svc.Create(CreateOptions{Command: cmd, Args: args, Cols: 40, Rows: 5})
	if err != nil {
		t.Fatal(err)
	}
	owner := Controller{"reader", 1}
	zero := uint64(0)
	result := make(chan OutputEvent, 4)
	faults := make(chan error, 4)
	for i := range 4 {
		go func() {
			event, err := svc.WaitOutput(t.Context(), Controller{fmt.Sprintf("reader-%d", i), 1}, OutputWait{IDs: []string{terminal.ID}, After: map[string]uint64{terminal.ID: 0}, Pattern: `FLAG-[A-Z]+`, TimeoutMS: 3000})
			result <- event
			faults <- err
		}()
	}
	for _, data := range []string{"\x1b[?1049hFLAG-ALPHA", "\x1b[2J\x1b[Hchanged\x1b[?1049l"} {
		svc.Send(OutputMsg{ID: terminal.ID, Data: []byte(data)})
	}
	for range 4 {
		event, err := <-result, <-faults
		if err != nil || event.Kind != "match" || event.Match != "FLAG-ALPHA" {
			t.Fatalf("latch: %+v %v", event, err)
		}
	}
	rows, err := svc.Rows(terminal.ID, terminalvt.RowRequest{Start: -1, Count: 5})
	if err != nil || strings.Contains(strings.Join(rows.Grid.Lines(), "\n"), "FLAG-ALPHA") {
		t.Fatal("fixture did not overwrite the visible flag")
	}
	out, err := svc.ReadOutput(owner, OutputQuery{ID: terminal.ID, After: &zero})
	if err != nil || len(out.Chunks) < 2 || out.Gap {
		t.Fatalf("output: %+v %v", out, err)
	}
	var flag OutputChunk
	for _, chunk := range out.Chunks {
		if strings.Contains(chunk.Text, "FLAG-ALPHA") {
			flag = chunk
		}
	}
	if flag.Sequence == 0 {
		t.Fatal("the raw transcript lost an overwritten flag")
	}
	limited, err := svc.ReadOutput(owner, OutputQuery{ID: terminal.ID, From: flag.Time, Until: flag.Time.Add(time.Nanosecond)})
	// Timestamps can tie at the host clock's resolution. Sequences still
	// distinguish chunks in that interval.
	want := 0
	for _, chunk := range out.Chunks {
		if chunk.Time.Equal(flag.Time) {
			want++
		}
	}
	if err != nil || len(limited.Chunks) != want || limited.Chunks[0].Sequence != flag.Sequence {
		t.Fatalf("exact time range: %+v %v", limited, err)
	}
}

func TestTerminalServiceSharedWaitsAndInputHandoffs(t *testing.T) {
	svc, _ := testTerminalService(t)
	const readers = 3
	owners := []Controller{{ClientID: "agent-a", Epoch: 1}, {ClientID: "agent-b", Epoch: 1}}
	ids := make([]string, len(owners))
	leases := make([]Lease, len(owners))
	after := make(map[string]uint64, len(ids))
	for i, owner := range owners {
		marker := fmt.Sprintf("READY-%d", i)
		command, args := testterminal.Command(t, "echo", marker)
		info, err := svc.Create(CreateOptions{Command: command, Args: args, Cols: 40, Rows: 5})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = info.ID
		leases[i], err = svc.Acquire(info.ID, owner)
		if err != nil {
			t.Fatal(err)
		}
		event, err := svc.WaitOutput(t.Context(), owner, OutputWait{
			IDs: []string{info.ID}, After: map[string]uint64{info.ID: 0}, Text: marker, TimeoutMS: 5000,
		})
		if err != nil || event.Kind != "match" {
			t.Fatalf("terminal %s not ready: %+v %v", info.ID, event, err)
		}
		after[info.ID] = event.Sequence
	}

	round := func(filter OutputWait, id, kind string, act func()) OutputEvent {
		t.Helper()
		filter.TimeoutMS = 5000
		type result struct {
			event OutputEvent
			err   error
		}
		results := make(chan result, readers)
		for i := range readers {
			go func() {
				owner := Controller{ClientID: fmt.Sprintf("reader-%d", i), Epoch: 1}
				event, err := svc.WaitOutput(t.Context(), owner, filter)
				results <- result{event: event, err: err}
			}()
		}
		// Synchronize with installed subscriptions, rather than relying on
		// a delay or letting the test replay already-retained output.
		deadline := time.Now().Add(3 * time.Second)
		for {
			ready := true
			svc.mu.Lock()
			for _, watched := range filter.IDs {
				ready = ready && len(svc.items[watched].watchers) == readers
			}
			svc.mu.Unlock()
			if ready {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("readers did not attach to every terminal in the wait")
			}
			time.Sleep(time.Millisecond)
		}
		act()
		var first OutputEvent
		for i := range readers {
			got := <-results
			if got.err != nil || got.event.ID != id || got.event.Kind != kind || got.event.Time.IsZero() {
				t.Fatalf("subscriber result: %+v %v", got.event, got.err)
			}
			if i == 0 {
				first = got.event
			} else if got.event != first {
				t.Fatalf("subscribers disagree: %+v and %+v", first, got.event)
			}
		}
		return first
	}

	for _, i := range []int{1, 0} {
		id := ids[i]
		previous := after[id]
		marker := fmt.Sprintf("ORDERED-%d", i)
		// Each round watches both terminals, even though only one
		// child produces this match. The pipe echoes the ordered input.
		event := round(OutputWait{IDs: ids, After: after, Pattern: `ORDERED-[01]`}, id, "match", func() {
			old := leases[i]
			next, err := svc.TakeOverFrom(id, old.Owner, owners[1-i])
			if err != nil {
				t.Fatal(err)
			}
			if next.Owner != owners[1-i] || next.Generation <= old.Generation {
				t.Fatalf("wrong successor: %+v -> %+v", old, next)
			}
			if err := svc.InputSequence(old, []Input{{Kind: "text", Data: []byte("STALE")}}); !errors.Is(err, ErrControl) {
				t.Fatalf("old lease accepted input: %v", err)
			}
			leases[i] = next
			if err := svc.InputSequence(next, []Input{
				{Kind: "text", Data: []byte("ORDERED-")},
				{Kind: "raw", Data: []byte(marker[len("ORDERED-"):])},
			}); err != nil {
				t.Fatal(err)
			}
		})
		if event.Match != marker || event.Sequence <= previous {
			t.Fatalf("wrong ordered input match: %+v, want %q after %d", event, marker, previous)
		}
		page, err := svc.ReadOutput(leases[i].Owner, OutputQuery{ID: id, After: &previous})
		if err != nil || page.Gap || page.More {
			t.Fatalf("read match evidence: gap=%v more=%v %v", page.Gap, page.More, err)
		}
		var text strings.Builder
		exact := false
		for _, chunk := range page.Chunks {
			text.WriteString(chunk.Text)
			exact = exact || chunk.Sequence == event.Sequence && chunk.Time.Equal(event.Time)
		}
		if !exact || !strings.Contains(text.String(), marker) || strings.Contains(text.String(), "STALE") {
			t.Fatalf("wrong retained evidence for %+v: %q", event, text.String())
		}
		after[id] = event.Sequence
	}

	// Exit is retained separately from output sequences. Once an exit is
	// observed, the next subscription needs only the remaining terminal.
	for i, id := range ids {
		event := round(OutputWait{IDs: ids[i:], Exit: true}, id, "exit", func() {
			if err := svc.ControlProcess(leases[i], "kill"); err != nil {
				t.Fatal(err)
			}
		})
		status, err := svc.ProcessStatus(id, leases[i].Owner)
		if err != nil || event.ProcessState != ProcessKilled || status.State != ProcessKilled ||
			event.Sequence != status.Sequence || event.Time.Before(status.LastOutputAt) {
			t.Fatalf("exit does not match final terminal state: %+v, %+v, %v", event, status, err)
		}
	}
}

func TestTerminalServiceOutputBoundsAndExitAfterFinalBytes(t *testing.T) {
	svc, _ := testTerminalService(t)
	cmd, args := testterminal.Command(t, "emit", "FINAL-BYTES\r\n")
	terminal, err := svc.Create(CreateOptions{Command: cmd, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	owner := Controller{"reader", 1}
	exit, err := svc.WaitOutput(t.Context(), owner, OutputWait{IDs: []string{terminal.ID}, Exit: true, TimeoutMS: 3000})
	if err != nil || exit.Kind != "exit" || exit.ExitCode != 0 {
		t.Fatalf("exit: %+v %v", exit, err)
	}
	out, err := svc.ReadOutput(owner, OutputQuery{ID: terminal.ID})
	found := false
	for _, c := range out.Chunks {
		found = found || strings.Contains(c.Text, "FINAL-BYTES")
	}
	if err != nil || out.Latest != exit.Sequence || !found {
		t.Fatalf("exit preceded final bytes: %+v %+v %v", exit, out, err)
	}
	for range terminalHistoryBytes/(8<<10) + 2 {
		svc.Send(OutputMsg{ID: terminal.ID, Data: bytes.Repeat([]byte("x"), 8<<10)})
	}
	zero := uint64(0)
	page, err := svc.ReadOutput(owner, OutputQuery{ID: terminal.ID, After: &zero})
	if err != nil || !page.Gap || !page.More || len(page.Chunks) != 1 {
		t.Fatalf("bounded page: oldest=%d latest=%d next=%d gap=%v more=%v err=%v", page.Oldest, page.Latest, page.Next, page.Gap, page.More, err)
	}
	next, err := svc.ReadOutput(owner, OutputQuery{ID: terminal.ID, After: &page.Next})
	if err != nil || len(next.Chunks) != 1 || next.Chunks[0].Sequence != page.Next+1 || next.Gap {
		t.Fatal("continuation skipped or repeated a chunk", err)
	}
}
