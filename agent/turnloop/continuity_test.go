package turnloop

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/types/accounting"
	"crude/workspace/commandrun"
)

func TestContinuityRefersToSettledCommandsWithoutReplayingThem(t *testing.T) {
	mgr := commandrun.New()
	t.Cleanup(mgr.CloseAndWait)
	settled := make(chan commandrun.Info, 1)
	mgr.SetSettleObserver(func(info commandrun.Info) { settled <- info })
	const label = "verify-project-files"
	for i := range 398 {
		name := fmt.Sprintf("%s-%02d", label, i)
		_, err := mgr.StartTask(t.Context(), name, name+" "+strings.Repeat("module/fixture ", 60), "/repo",
			func(_ context.Context, out commandrun.TaskOutput) error {
				_, err := out.Write([]byte("ok\n"))
				return err
			})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case info := <-settled:
			mgr.NoteSettleNoticeOutput(info.Handle, info.PID, info.StartedAt, 3)
		case <-time.After(5 * time.Second):
			t.Fatal("job did not settle")
		}
	}
	a := &Agent{AgentID: "root", AsyncMgr: mgr}
	snapshot := func(compacted bool) provider.ChatMessage {
		t.Helper()
		msg, err := a.continuityMessage(t.Context(), compacted)
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	// There is no retained prefix after compaction. A later turn must not
	// bring the scripts back either, even when the only baseline is the hint.
	for _, compacted := range []bool{false, true, true, false} {
		msg := snapshot(compacted)
		text := msg.ContentString()
		t.Logf("398 finished commands: %d bytes (compacted=%t)", len(text), compacted)
		if strings.Contains(text, label) || strings.Contains(text, "module/fixture") || len(text) > 2000 {
			t.Fatalf("%d bytes for 398 finished jobs (compacted=%t)", len(text), compacted)
		}
		for _, want := range []string{`"async_commands":[]`, `"settled_commands":398`, "history.transcript", "read_async_output"} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %q: %s", want, text)
			}
		}
		a.FrozenPrefix = []provider.ChatMessage{msg}
	}
	if jobs := mgr.ContextSnapshot(); len(jobs) != 398 || *jobs[0].ReadCursor != 0 {
		t.Fatal("compaction changed retained output or its cursor")
	}
	if got, _, err := mgr.ReadOutput("auto-1", 0); err != nil || got != "ok\n" {
		t.Fatalf("retained output: %q, %v", got, err)
	}
	mgr.Cleanup("auto-2")
	if !strings.Contains(snapshot(true).ContentString(), `"settled_commands":397`) {
		t.Fatal("removed job resurfaced")
	}
}

func TestContinuityKeepsRunningAndUnreadJobsInFull(t *testing.T) {
	mgr := commandrun.New()
	t.Cleanup(mgr.CloseAndWait)
	settled := make(chan commandrun.Info, 2)
	mgr.SetSettleObserver(func(info commandrun.Info) { settled <- info })
	if _, err := mgr.StartTask(t.Context(), "test", "unread test", "/repo",
		func(_ context.Context, out commandrun.TaskOutput) error {
			_, err := out.Write([]byte("unread"))
			return err
		}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-settled:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not settle")
	}
	if _, err := mgr.StartTask(t.Context(), "serve", "running server", "/repo",
		func(ctx context.Context, _ commandrun.TaskOutput) error {
			<-ctx.Done()
			return ctx.Err()
		}); err != nil {
		t.Fatal(err)
	}
	a := &Agent{AgentID: "root", AsyncMgr: mgr}
	if _, _, _, err := mgr.ReadOutputLimit("auto-1", 0, 2); err != nil {
		t.Fatal(err)
	}
	for _, compacted := range []bool{false, true} {
		msg, err := a.continuityMessage(t.Context(), compacted)
		if err != nil || !strings.Contains(msg.ContentString(), "running server") || !strings.Contains(msg.ContentString(), "unread test") || !strings.Contains(msg.ContentString(), `"read_cursor_byte":2`) {
			t.Fatalf("missing live or unread work: %s (%v)", msg.ContentString(), err)
		}
		system := provider.NewTextMessage("system", "instructions")
		messages := []provider.ChatMessage{provider.NewTextMessage("user", "checkpoint"), msg}
		audit := checkpointAudit(accounting.CompactionAudit{}, system, messages, nil, "model")
		if audit.Total() != estimateCanonicalRequest(append([]provider.ChatMessage{system}, messages...), nil, "model") ||
			audit.CommandTokens == 0 || audit.CommandTokens >= audit.RuntimeTokens || strings.Contains(auditJSON(audit), "running server") {
			t.Fatalf("bad command breakdown: %+v", audit)
		}
		a.FrozenPrefix = append(a.FrozenPrefix, msg)
	}
	if _, _, err := mgr.ReadOutput("auto-1", 0); err != nil {
		t.Fatal(err)
	}
	msg, err := a.continuityMessage(t.Context(), true)
	if err != nil || strings.Contains(msg.ContentString(), "unread test") || !strings.Contains(msg.ContentString(), "running server") || !strings.Contains(msg.ContentString(), `"settled_commands":1`) {
		t.Fatalf("after reading: %s (%v)", msg.ContentString(), err)
	}
}
