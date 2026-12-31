package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/agent/prompt"
	"crude/core/internal/resourcelane"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
)

// A problem reaches Errand once it has stayed the same for attentionRipe, at
// most attentionBatch at a time and never twice for the same cause. A new
// cause of the same issue is raised again; a resolved one is not.
func TestAttentionRaisesEachCauseOnceAfterItSettles(t *testing.T) {
	now := time.Now()
	failed := statuscenter.IssueSnapshot{ID: "lsp:c", Severity: statuscenter.SeverityError, Summary: "clangd failed",
		Detail: "clangd stopped unexpectedly 5 times in 3 minutes.", Investigate: true, UpdatedAt: now.Add(-attentionRipe)}
	fresh := statuscenter.IssueSnapshot{ID: "lsp-results:c", Summary: "clangd reports errors in 1 of 1 checked files",
		Detail: "Errors in many files.", Investigate: true, UpdatedAt: now.Add(-time.Second)}
	human := statuscenter.IssueSnapshot{ID: "git", Summary: "Source control failed", UpdatedAt: now.Add(-time.Hour)}
	resolved := failed
	resolved.ID, resolved.ResolvedAt = "lsp:old", now

	due, next := dueAttention(now, []statuscenter.IssueSnapshot{failed, fresh, human, resolved}, nil)
	if len(due) != 1 || due[0].ID != failed.ID {
		t.Fatalf("due = %+v", due)
	}
	if next <= 0 || next > attentionRipe {
		t.Fatalf("the fresh issue does not wake the check when it ripens: %v", next)
	}
	sent := map[string]bool{attentionKey(failed): true}
	if due, _ := dueAttention(now.Add(attentionRipe), []statuscenter.IssueSnapshot{failed}, sent); len(due) != 0 {
		t.Fatalf("the same cause was raised twice: %+v", due)
	}
	changed := failed
	changed.Detail = "clangd failed to start: permission denied"
	if due, _ := dueAttention(now, []statuscenter.IssueSnapshot{changed}, sent); len(due) != 1 {
		t.Fatalf("a new cause of the same issue was not raised: %+v", due)
	}
	many := make([]statuscenter.IssueSnapshot, 0, attentionBatch+2)
	for i := range attentionBatch + 2 {
		issue := failed
		issue.ID = "lsp:" + string(rune('a'+i))
		many = append(many, issue)
	}
	if due, _ := dueAttention(now, many, nil); len(due) != attentionBatch {
		t.Fatalf("one evaluation raised %d notices", len(due))
	}
}

// Errand takes a notice only while it waits for work: not during a turn, not
// while it waits for an answer, and not after the user stopped it.
func TestAttentionWaitsForAnIdleErrand(t *testing.T) {
	for phase, want := range map[statuscenter.AgentPhase]bool{
		statuscenter.AgentIdle: true, statuscenter.AgentCompleted: true, statuscenter.AgentBackground: true,
		statuscenter.AgentThinking: false, statuscenter.AgentCancelled: false, statuscenter.AgentFailed: false,
	} {
		if got := errandReady(statuscenter.AgentStatusSnapshot{Phase: phase}); got != want {
			t.Fatalf("phase %s ready=%v", phase, got)
		}
	}
	if errandReady(statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentIdle, NeedsAction: true}) {
		t.Fatal("Errand took a notice while it waited for the user")
	}
}

// The notice carries Crude's own summary only, never the server's text.
func TestAttentionNoticeIsCrudesSummary(t *testing.T) {
	body := prompt.AttentionNotice("clangd failed.")
	if body != "Crude found a problem in this workspace: clangd failed. Investigate it." || strings.Contains(body, "<") {
		t.Fatalf("notice = %q", body)
	}
}

func TestQuietHoldsFailureBeforeAndAfterQueue(t *testing.T) {
	ctx := t.Context()
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	helper, err := ws.Collaboration.RegisterAgent(ctx, collaboration.AgentRegistration{ID: "errand", Name: "Errand", SessionID: "session-errand", Category: "errand", OwnerInstance: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	sess := &workspace.Session{SessionID: helper.SessionID, AgentID: helper.ID, Settings: &workspace.SessionSettingsState{Effective: setting.Settings{SessionMainAgent: "errand"}}}
	ws.Sessions = []*workspace.Session{sess}
	ws.SessionsByAgent[helper.ID] = sess
	defer func() { ws.Sessions = nil; delete(ws.SessionsByAgent, helper.ID) }()
	current := statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentIdle}
	current.Ref.ID = helper.ID
	ws.Status.SetAgent(current)
	ws.Status.SetIssue(statuscenter.IssueSnapshot{ID: "lsp:missing", Summary: "Missing tool", Detail: "failure", Investigate: true})
	lane := resourcelane.New(ctx, 4)
	defer lane.Close()
	a := &actor{ws: ws, resourceLane: lane, subscribers: map[*Connection]actorSubscription{new(Connection): {}}}
	defer a.attention.stop()
	pause := func(quiet bool) {
		app := ws.AppDefaults()
		app.Agents.ErrandQuiet = new(quiet)
		ws.SetAppDefaults(app)
		a.evaluateAttention(time.Now().Add(time.Minute))
	}
	pause(true)
	if a.attention.finished != nil || a.attention.timer != nil {
		t.Fatal("queued unsolicited investigation")
	}
	release := make(chan struct{})
	if !lane.Submit(func(ctx context.Context) {
		select {
		case <-ctx.Done():
		case <-release:
		}
	}) {
		t.Fatal("lane rejected fixture")
	}
	pause(false)
	result := a.attention.finished
	if result == nil {
		t.Fatal("not queued")
	}
	pause(true)
	close(release)
	select {
	case keys := <-result:
		if len(keys) > 0 {
			t.Fatal(keys)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("lane did not complete")
	}
	request := collaboration.ReserveRequest{RecipientID: helper.ID, RuntimeEpoch: helper.RuntimeEpoch, Limit: 1}
	if rows, err := ws.Collaboration.ReservePending(ctx, request); err != nil || len(rows) > 0 {
		t.Fatal(rows, err)
	}
	pause(false)
	select {
	case keys := <-a.attention.finished:
		if len(keys) != 1 {
			t.Fatal(keys)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not resume")
	}
	if rows, err := ws.Collaboration.ReservePending(ctx, request); err != nil || len(rows) != 1 || !rows[0].DispatchAllowed() {
		t.Fatal(rows, err)
	}
}
