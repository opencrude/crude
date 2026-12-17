package harness

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestPeerStreamsEveryChunkInOrder(t *testing.T) {
	run := newFakeRun(t, "")
	result := run.turn(turnContext(t), nil, "please stream", "")
	var want strings.Builder
	for i := range 50 {
		fmt.Fprintf(&want, "%d ", i)
	}
	if result.text() != want.String() {
		t.Fatalf("streamed %q", result.text())
	}
}

func TestPeerRecoversAfterTheAgentProgramDies(t *testing.T) {
	run := newFakeRun(t, "")
	ctx := turnContext(t)
	one := run.turn(ctx, nil, "hello", "")
	if one.doneReason() != "completed" {
		t.Fatalf("first turn: %+v", one.events)
	}
	marker := filepath.Join(run.workDir, "crashed")
	crashed := run.turn(ctx, one.messages, "please crash "+marker, "")
	if crashed.doneReason() == "completed" {
		t.Fatalf("a turn whose agent died completed: %+v", crashed.events)
	}
	// The next turn starts a new program, resumes the agent session and
	// gives it again what the failed turn did not finish.
	again := run.turn(ctx, crashed.messages, "again", "")
	if again.doneReason() != "completed" || !strings.Contains(again.text(), "Reply to again.") {
		t.Fatalf("turn after the crash: %q %q", again.doneReason(), again.text())
	}
	initializes, resumed := 0, false
	var last fakeLogEntry
	for _, entry := range readFakeLog(t, run.logPath) {
		switch entry.Method {
		case "initialize":
			initializes++
		case "resume", "load":
			resumed = true
		case "prompt":
			last = entry
		}
	}
	if initializes < 2 || !resumed {
		t.Fatalf("initializes=%d resumed=%v", initializes, resumed)
	}
	if strings.Contains(last.Text, "hello") || !strings.Contains(last.Text, "please crash") {
		t.Fatalf("the prompt after the crash: %q", last.Text)
	}
}

func TestPeerRunsTwoSessionsAtOnce(t *testing.T) {
	run := newFakeRun(t, "")
	other := run.sibling("session-2")
	ctx := turnContext(t)
	var wg sync.WaitGroup
	results := make([]runResult, 2)
	for i, r := range []*fakeRun{run, other} {
		wg.Go(func() { results[i] = r.turn(ctx, nil, fmt.Sprintf("question %d", i), "") })
	}
	wg.Wait()
	for i, result := range results {
		if want := fmt.Sprintf("Reply to question %d.", i); result.text() != want {
			t.Fatalf("session %d got %q, want %q", i, result.text(), want)
		}
	}
	news, initializes := 0, 0
	for _, entry := range readFakeLog(t, run.logPath) {
		switch entry.Method {
		case "new":
			news++
		case "initialize":
			initializes++
		}
	}
	if news != 2 || initializes != 1 {
		t.Fatalf("want two agent sessions in one program: new=%d initialize=%d", news, initializes)
	}
	one, _ := run.harness.Bindings.Get("session-1", "root", mustAddress(t, run.agent.Provider))
	two, _ := run.harness.Bindings.Get("session-2", "root", mustAddress(t, run.agent.Provider))
	if one.Session == "" || one.Session == two.Session {
		t.Fatalf("bindings %+v %+v", one, two)
	}
}
