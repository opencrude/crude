package workstatus

import (
	"fmt"
	"testing"
	"time"

	"crude/types/statuscenter"
	"crude/workspace/commandrun"
)

func TestAgentCommandNoticePruningCannotReplayRetainedJobs(t *testing.T) {
	center := New(nil, nil)
	defer center.Close()
	owner := statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: "agent", SessionID: "session"}
	commands := []commandrun.Info{{Handle: "reused", Command: "test command", PID: 123, Status: commandrun.AsyncFailed, Error: "exit status 1"}}
	commands[0].StartedAt = time.Now().Add(-2 * time.Hour)
	commands[0].EndedAt = time.Now().Add(-time.Hour)
	center.ObserveCommands(owner, commands)
	id := center.Notifications(true)[0].ID
	opID := center.Operations()[0].ID
	for i := range statusNotificationLimit {
		center.Notify(statuscenter.NotificationRecord{Summary: fmt.Sprintf("different failure %d", i), Severity: statuscenter.SeverityError})
	}
	for i := range statusOperationLimit {
		center.SetOperation(statuscenter.OperationSnapshot{ID: fmt.Sprintf("other-operation-%d", i), State: statuscenter.OperationSucceeded})
	}
	for _, n := range center.Notifications(true) {
		if n.ID == id {
			t.Fatal("fixture did not prune the command notification")
		}
	}
	for _, op := range center.Operations() {
		if op.ID == opID {
			t.Fatal("fixture did not prune the command operation")
		}
	}
	version := center.Version()
	for range 200 {
		center.ObserveCommands(owner, commands)
	}
	if center.Version() != version {
		t.Fatal("a repeated retained job republished pruned display history")
	}
	if got := len(center.backgroundCommands["agent"]); got != 1 {
		t.Fatalf("source observations are not bounded to current jobs: %d", got)
	}
	center.ObserveCommands(owner, nil)
	if len(center.backgroundCommands) != 0 {
		t.Fatal("complete empty snapshot retained command tombstones")
	}
	commands[0].StartedAt = time.Now()
	center.ObserveCommands(owner, commands)
	center.RemoveAgent("agent")
	if len(center.backgroundCommands) != 0 {
		t.Fatal("removed agent retained command observations")
	}
}
