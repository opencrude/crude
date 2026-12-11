package core

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/workspace/terminalruntime"

	"crude/core/coreprotocol"
	"crude/internal/terminalvt"
	"crude/internal/testterminal"
	"crude/types/control"
)

func TestControlCatalogNestedDTOProperties(t *testing.T) {
	for id, dto := range map[string]any{"terminal.create": terminalruntime.CreateOptions{}, "terminal.input": coreprotocol.TerminalInputRequest{}, "files.search": coreprotocol.FileSearchRequest{}, "git.review": coreprotocol.GitCompareRequest{}, "git.stage_reviewed": coreprotocol.GitStageReviewedRequest{}, "git.discard_reviewed": coreprotocol.DiscardGitReviewedRequest{}, "history.plan": coreprotocol.HistoryPlanRequest{}, "history.apply": coreprotocol.HistoryApplyRequest{}} {
		d, ok := control.Lookup(id)
		if !ok {
			t.Fatal(id)
		}
		var got map[string]any
		if err := json.Unmarshal(d.Input.Document, &got); err != nil {
			t.Fatal(err)
		}
		want := control.StructSchema(reflect.TypeOf(dto))
		switch id {
		case "git.review", "git.stage_reviewed", "git.discard_reviewed":
			// These commands bind the checkout through the control target. Only
			// the connected shell RPC accepts a repository in the request body.
			delete(want["properties"].(map[string]any), "repository")
		}
		var check func(map[string]any, map[string]any)
		check = func(g, w map[string]any) {
			t.Helper()
			gp, _ := g["properties"].(map[string]any)
			wp, _ := w["properties"].(map[string]any)
			if len(gp) != len(wp) {
				t.Fatalf("%s properties differ: %v / %v", id, gp, wp)
			}
			for name, raw := range wp {
				gg, exists := gp[name].(map[string]any)
				if !exists {
					t.Fatalf("%s missing %s", id, name)
				}
				ww := raw.(map[string]any)
				if ww["type"] == "object" {
					check(gg, ww)
				}
				if ww["type"] == "array" {
					check(gg["items"].(map[string]any), ww["items"].(map[string]any))
				}
			}
		}
		check(got, want)
	}
}

func TestControlPublicationFailurePreservesCommittedEvidence(t *testing.T) {
	in := control.Request{ID: "publication"}
	mutations, publications := 0, 0
	run, apply, _ := wrapControlOperation(in, func(context.Context) coreprotocol.Response {
		mutations++
		return coreprotocol.Response{ID: in.ID, Value: struct {
			ID string `json:"id"`
		}{"created-file"}}
	}, func(coreprotocol.Response) error { publications++; return errors.New("replica failed") })
	result := run(context.Background())
	result.ResourceIDs = []string{"created-file"}
	result = apply(result)
	if result.State != control.Partial || result.Fault == nil || result.Fault.Code != control.OperationFailed || len(result.Output) == 0 || len(result.ResourceIDs) != 1 {
		t.Fatalf("lost committed effect: %#v", result)
	}
	apply(result)
	run(context.Background())
	if mutations != 1 || publications != 1 {
		t.Fatal("publication failure replayed effects")
	}
}

func TestControlDomainFailsClosedBeforeOwnerEffects(t *testing.T) {
	a := &actor{}
	for _, in := range []control.Request{
		{ID: "missing-owner", CommandID: "document.edit", Input: json.RawMessage(`{"id":"one","revision":3,"edits":[]}`)},
		{ID: "wrong-resource", CommandID: "document.edit", Target: control.Target{ResourceID: "two"}, Input: json.RawMessage(`{"id":"one","revision":3,"edits":[]}`)},
	} {
		owner := coreprotocol.Owner{ClientID: "trusted", Epoch: 1}
		if in.ID == "missing-owner" {
			owner = coreprotocol.Owner{}
		}
		run, _, handled := a.prepareControlDomain(in, owner)
		if !handled {
			t.Fatal("missing route")
		}
		got := run(context.Background())
		if got.State != control.Failed || got.Fault.Code != control.Invalid || got.OperationID != in.ID {
			t.Fatalf("unsafe admission: %#v", got)
		}
	}
	if _, _, handled := a.prepareControlDomain(control.Request{CommandID: "core.call"}, coreprotocol.Owner{}); handled {
		t.Fatal("arbitrary RPC dispatched")
	}
}

// An agent takes input control from the window that mounted a terminal, types
// a line and reads the screen back as text in one bounded result.
func TestControlTerminalTakesControlTypesTextAndReadsLines(t *testing.T) {
	a := controlExecutionFixture(t)
	agent := coreprotocol.Owner{ClientID: "agent:test", Epoch: 1}
	call := func(command string, input any) control.Result {
		t.Helper()
		raw, _ := json.Marshal(input)
		run, _, ok := a.prepareControlDomain(control.Request{ID: command, CommandID: command, Input: raw}, agent)
		if !ok {
			t.Fatalf("%s is not a domain command", command)
		}
		return run(t.Context())
	}
	decode := func(r control.Result, v any) {
		t.Helper()
		if r.State != control.Committed {
			t.Fatalf("control failed: %+v", r.Fault)
		}
		if err := json.Unmarshal(r.Output, v); err != nil {
			t.Fatal(err)
		}
	}
	var info terminalruntime.Info
	opts := terminalruntime.CreateOptions{Command: "/bin/sh", Args: []string{"-c", "stty -echo; printf 'READY\\n'; exec cat"}, Cols: 40, Rows: 6}
	text := "TYPED_LINE"
	if runtime.GOOS == "windows" {
		opts.Command = "cmd.exe"
		opts.Args = []string{"/d", "/q", "/k", "prompt $G&echo READY"}
		text = "echo " + text
	}
	decode(call("terminal.create", opts), &info)
	if _, err := a.ws.Terminals.Acquire(info.ID, terminalruntime.Controller{ClientID: "window", Epoch: 1}); err != nil {
		t.Fatal(err)
	}
	if r := call("terminal.control", map[string]any{"id": info.ID}); r.State != control.Failed {
		t.Fatal("a plain claim took control from the window")
	}
	var lease terminalruntime.Lease
	decode(call("terminal.control", map[string]any{"id": info.ID, "take_over": true}), &lease)
	if r := call("terminal.input", map[string]any{"lease": lease, "kind": "data", "data": []byte("x")}); r.State != control.Failed ||
		!strings.Contains(r.Fault.Message, "use text, key, paste") {
		t.Fatalf("an unknown kind did not name the valid kinds: %+v", r.Fault)
	}
	waitLine := func(want string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			r := call("terminal.rows", map[string]any{"id": info.ID, "start": -1, "count": 6})
			var screen struct {
				Lines []string
				Rows  int
			}
			decode(r, &screen)
			if strings.Contains(string(r.Output), `"Cells"`) || len(r.Output) > 2048 || screen.Rows != 6 {
				t.Fatalf("terminal.rows is not a compact text screen (%d bytes): %s", len(r.Output), r.Output)
			}
			if slices.Contains(screen.Lines, want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("child did not produce %q: %q", want, screen.Lines)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	wait := func(want string, after uint64) terminalruntime.OutputEvent {
		t.Helper()
		var hit terminalruntime.OutputEvent
		decode(call("terminal.wait", terminalruntime.OutputWait{IDs: []string{info.ID}, After: map[string]uint64{info.ID: after}, Text: want, TimeoutMS: 10000}), &hit)
		if hit.Kind != "match" || hit.Match != want || hit.ID != info.ID || hit.Sequence <= after {
			t.Fatalf("wait returned %+v", hit)
		}
		return hit
	}
	ready := wait("READY", 0)
	waitLine("READY")
	decode(call("terminal.input", coreprotocol.TerminalInputRequest{Lease: lease, Kind: "sequence", Parts: []coreprotocol.TerminalInputPart{{Kind: "text", Text: text}, {Kind: "key", Key: terminalvt.Key{Code: terminalvt.KeyEnter}}}}), &struct{}{})
	hit := wait("TYPED_LINE", ready.Sequence)
	waitLine("TYPED_LINE")
	var output terminalruntime.OutputPage
	decode(call("terminal.output", terminalruntime.OutputQuery{ID: info.ID, After: &ready.Sequence}), &output)
	if output.Gap || output.Next < hit.Sequence || len(output.Chunks) == 0 {
		t.Fatalf("output did not retain the match: %+v", output)
	}
	second := "SECOND_LINE"
	if runtime.GOOS == "windows" {
		second = "echo " + second
	}
	decode(call("terminal.input", coreprotocol.TerminalInputRequest{Lease: lease, Kind: "text", Text: second + "\r"}), &struct{}{})
	wait("SECOND_LINE", output.Next)
	waitLine("SECOND_LINE")
	decode(call("terminal.release", lease), &struct{}{})
	if _, err := a.ws.Terminals.Acquire(info.ID, terminalruntime.Controller{ClientID: "window", Epoch: 1}); err != nil {
		t.Fatalf("released lease did not return control: %v", err)
	}
	if r := call("terminal.input", coreprotocol.TerminalInputRequest{Lease: lease, Kind: "text", Text: "stale"}); r.State != control.Failed {
		t.Fatal("released agent still had input control")
	}
}

func TestControlTerminalRecoversAlternateScreenOutputByTime(t *testing.T) {
	a := controlExecutionFixture(t)
	owner := coreprotocol.Owner{ClientID: "agent:reader", Epoch: 1}
	call := func(command string, input, out any) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		run, _, ok := a.prepareControlDomain(control.Request{ID: command, CommandID: command, Input: raw}, owner)
		if !ok {
			t.Fatalf("no route for %s", command)
		}
		result := run(t.Context())
		if result.State != control.Committed {
			t.Fatalf("%s: %+v", command, result.Fault)
		}
		if len(result.Output) > control.MaxValueBytes {
			t.Fatalf("%s returned %d bytes above the control receipt limit", command, len(result.Output))
		}
		if out != nil {
			if err := json.Unmarshal(result.Output, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	const flag = "FLAG-9D8F"
	command, args := testterminal.Command(t, "timed-redraw", flag)
	var info terminalruntime.Info
	call("terminal.create", terminalruntime.CreateOptions{Command: command, Args: args, Cols: 40, Rows: 6}, &info)
	var lease terminalruntime.Lease
	call("terminal.control", coreprotocol.TerminalIDRequest{ID: info.ID}, &lease)
	wait := func(text string, after uint64) terminalruntime.OutputEvent {
		t.Helper()
		var event terminalruntime.OutputEvent
		call("terminal.wait", terminalruntime.OutputWait{IDs: []string{info.ID}, After: map[string]uint64{info.ID: after}, Text: text, TimeoutMS: 10000}, &event)
		if event.Kind != "match" || event.ID != info.ID || event.Match != text || event.Sequence <= after {
			t.Fatalf("wait for %q: %+v", text, event)
		}
		return event
	}
	// Older inbox ConPTY, such as the one in Windows Server 2022, keeps DECSET
	// 1049 inside conhost and repaints the alternate buffer as plain screen
	// text, so the mode never reaches the core there. Text and timed recovery
	// are required on every platform; the mode wherever the PTY forwards it.
	modeForwarded := runtime.GOOS != "windows"
	rows := func(want string) terminalText {
		t.Helper()
		var row terminalText
		call("terminal.rows", coreprotocol.TerminalRowsRequest{ID: info.ID, Start: -1, Count: 6}, &row)
		if (modeForwarded && !row.AltScreen) || !slices.Contains(row.Lines, want) {
			t.Fatalf("alternate screen does not show %q: mode=%v, lines=%q", want, row.AltScreen, row.Lines)
		}
		return row
	}
	ready := wait("Move right", 0)
	rows(ready.Match)
	call("terminal.input", coreprotocol.TerminalInputRequest{Lease: lease, Kind: "key", Key: terminalvt.Key{Code: terminalvt.KeyRight}}, nil)
	shown := wait(flag, ready.Sequence)
	rows(flag)
	marker := wait("Redraw complete", shown.Sequence)
	if row := rows(marker.Match); strings.Contains(strings.Join(row.Lines, "\n"), flag) {
		t.Fatalf("redraw did not overwrite the flag: %q", row.Lines)
	}
	// Compute the requested range from the marker alone. The flag observation
	// above is independent evidence; it does not supply the range or cursor.
	from, until := marker.Time.Add(-3500*time.Millisecond), marker.Time.Add(-2500*time.Millisecond)
	var text strings.Builder
	var after *uint64
	found := false
	for {
		var page terminalruntime.OutputPage
		call("terminal.output", terminalruntime.OutputQuery{ID: info.ID, From: from, Until: until, After: after}, &page)
		if page.Gap || after != nil && page.Next <= *after {
			t.Fatalf("missing range evidence: gap=%v next=%d", page.Gap, page.Next)
		}
		for _, chunk := range page.Chunks {
			if chunk.Time.Before(from) || !chunk.Time.Before(until) {
				t.Fatalf("chunk %d is outside the requested range", chunk.Sequence)
			}
			found = found || chunk.Sequence == shown.Sequence && chunk.Time.Equal(shown.Time)
			text.WriteString(chunk.Text)
		}
		if !page.More {
			break
		}
		after = &page.Next
	}
	if !found || strings.Count(text.String(), flag) != 1 || strings.Contains(text.String(), marker.Match) {
		t.Fatalf("timed read did not return the exact hidden flag: observed=%v bytes=%d", found, text.Len())
	}
	call("terminal.input", coreprotocol.TerminalInputRequest{Lease: lease, Kind: "text", Text: "q"}, nil)
	var exit terminalruntime.OutputEvent
	call("terminal.wait", terminalruntime.OutputWait{IDs: []string{info.ID}, Exit: true, TimeoutMS: 10000}, &exit)
	if exit.Kind != "exit" || exit.ProcessState != terminalruntime.ProcessExited || exit.ExitCode != 0 {
		t.Fatalf("native fixture exited incorrectly: %+v", exit)
	}
}

func TestControlTerminalRowsPagesOversizedUnicodeWithoutLosingBytes(t *testing.T) {
	long := strings.Repeat("界<", 20_000)
	rows := terminalruntime.Projection{Grid: terminalvt.Projection{Start: 5, Total: 7, Cells: [][]terminalvt.Cell{{{Text: long, Width: 1}}, {{Text: "last", Width: 1}}}}}
	var got []string
	offset := 0
	for step := 0; step < 40; step++ {
		page, err := projectTerminalText(rows, offset, false)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(page)
		if err != nil || len(raw) > control.MaxValueBytes || len(page.Lines) == 0 {
			t.Fatalf("invalid page: %d bytes, %d lines, %v", len(raw), len(page.Lines), err)
		}
		if page.Start == 5 && offset != 0 {
			got[0] += page.Lines[0]
			got = append(got, page.Lines[1:]...)
		} else {
			got = append(got, page.Lines...)
		}
		if !page.More {
			if !slices.Equal(got, []string{long, "last"}) {
				t.Fatalf("row bytes changed: %d rows, first %d bytes", len(got), len(got[0]))
			}
			return
		}
		if page.NextStart == rows.Grid.Start && page.NextTextOffset <= offset {
			t.Fatal("continuation made no progress")
		}
		rows.Grid.Cells = rows.Grid.Cells[page.NextStart-rows.Grid.Start:]
		rows.Grid.Start, offset = page.NextStart, page.NextTextOffset
	}
	t.Fatal("screen did not finish paging")
}

func TestControlTerminalRowsStylesAreOptionalAndCoalesce(t *testing.T) {
	fg := terminalvt.Color{Explicit: true, R: 1, G: 2, B: 3}
	styled := []terminalvt.Cell{{Text: "界", Width: 2, FG: fg}, {Width: 0}, {Text: "a", Width: 1, FG: fg}, {Text: "b", Width: 1, Style: terminalvt.Style{Bold: true}}}
	projection := terminalruntime.Projection{Grid: terminalvt.Projection{Cells: [][]terminalvt.Cell{styled}}}
	plain, err := projectTerminalText(projection, 0, false)
	if err != nil || len(plain.StyleRuns) != 0 {
		t.Fatalf("ordinary read included styles: %+v %v", plain, err)
	}
	page, err := projectTerminalText(projection, len("界"), true)
	if err != nil || len(page.StyleRuns) != 1 || !slices.Equal(page.StyleRuns[0], []terminalStyleRun{{0, 1, 0x010203, -1, 0}, {1, 2, -1, -1, 1}}) {
		t.Fatalf("bad styled continuation: %+v %v", page, err)
	}
	whole, err := projectTerminalText(projection, 0, true)
	if err != nil || len(whole.StyleRuns[0]) != 2 || whole.StyleRuns[0][0][1] != len("界a") {
		t.Fatal("adjacent matching styles did not coalesce")
	}
}
