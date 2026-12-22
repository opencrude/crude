package turnloop

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/workspace/commandrun"
)

func TestContinuityReusesOnlyRetainedSettledEvidence(t *testing.T) {
	mgr := commandrun.New()
	t.Cleanup(mgr.CloseAndWait)
	settled := make(chan commandrun.Info, 1)
	mgr.SetSettleObserver(func(info commandrun.Info) { settled <- info })
	const label = "verify-project-files"
	for i := range 40 {
		name := fmt.Sprintf("%s-%02d", label, i)
		_, err := mgr.StartTask(t.Context(), name, name+" "+strings.Repeat("module/fixture ", 20), "/repo",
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
	full := snapshot(false)
	if strings.Count(full.ContentString(), label) != 40 {
		t.Fatal("first snapshot omitted commands")
	}
	a.FrozenPrefix = []provider.ChatMessage{full}
	next := snapshot(false)
	t.Logf("40 settled jobs: first=%d bytes, follow-up=%d bytes", len(full.Content), len(next.Content))
	if len(next.Content) >= len(full.Content)/5 || strings.Contains(next.ContentString(), label) {
		t.Fatal("repeated full command inventory on a follow-up")
	}
	for _, job := range mgr.ContextSnapshot() {
		if !strings.Contains(next.ContentString(), `"`+job.Handle+`"`) {
			t.Fatalf("lost retained handle %q", job.Handle)
		}
	}
	a.FrozenPrefix = append(a.FrozenPrefix, next)
	if strings.Count(snapshot(true).ContentString(), label) != 40 {
		t.Fatal("a checkpoint must stand alone")
	}
	if _, _, err := mgr.ReadOutput("auto-1", 0); err != nil {
		t.Fatal(err)
	}
	updated := snapshot(false).ContentString()
	if !strings.Contains(updated, `"read_cursor_byte":3`) || strings.Count(updated, label) != 1 {
		t.Fatal("a cursor change must refresh only the affected job")
	}
	mgr.Cleanup("auto-2")
	if strings.Contains(snapshot(false).ContentString(), `"auto-2"`) {
		t.Fatal("removed job resurfaced")
	}
	for _, invalid := range []provider.ChatMessage{next, provider.NewTextMessage("user", full.ContentString())} {
		a.FrozenPrefix = []provider.ChatMessage{invalid}
		if strings.Count(snapshot(false).ContentString(), label) != 39 {
			t.Fatal("used a missing or untrusted base")
		}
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
	for range 2 {
		msg, err := a.continuityMessage(t.Context(), false)
		if err != nil || !strings.Contains(msg.ContentString(), "running server") || !strings.Contains(msg.ContentString(), "unread test") {
			t.Fatalf("missing live or unread work: %s (%v)", msg.ContentString(), err)
		}
		a.FrozenPrefix = append(a.FrozenPrefix, msg)
	}
}
