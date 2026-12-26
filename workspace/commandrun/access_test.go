package commandrun

import (
	"context"
	"testing"
	"time"
)

func TestAccessDecisionBoundToOwnerAndRevocation(t *testing.T) {
	m := New()
	defer m.CloseAndWait()
	v := m.Rights()
	v.Purpose = "use"
	v.Account = "another"
	asked := make(chan struct{}, 2)
	done := make(chan error, 1)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	go func() { done <- m.AwaitAccess(ctx, v, func() { asked <- struct{}{} }) }()
	select {
	case <-asked:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	d := AccessDecision{Action: "approve", Owner: "wrong", Pending: m.Rights().Pending}
	if m.DecideAccess(d) == nil || m.PermitsTerminal(v.Account) {
		t.Fatal("wrong owner approved")
	}
	d.Owner = v.Owner
	if err := m.DecideAccess(d); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if m.DecideAccess(d) == nil {
		t.Fatal("same decision used twice")
	}
	if err := m.AllowTerminal(v.Generation, v.Account); err != nil {
		t.Fatal(err)
	}
	if !m.PermitsTerminal(v.Account) || m.PermitsTerminal("") || m.Rights().Shell {
		t.Fatal("account permission leaked")
	}
	if err := m.ChangeAccess(m.Rights().Generation, nil); err != nil {
		t.Fatal(err)
	}
	if m.PermitsTerminal(v.Account) || m.AllowTerminal(v.Generation, v.Account) == nil {
		t.Fatal("stale decision restored rights")
	}
}

func TestTerminationFencesLateShellApproval(t *testing.T) {
	m := New()
	defer m.CloseAndWait()
	old := m.Rights()
	if err := m.AllowTerminal(old.Generation, "reviewer"); err != nil {
		t.Fatal(err)
	}
	current := m.Rights()
	if g := m.EndAccess(); g != nil {
		t.Fatal("terminal approval became a command grant")
	}
	fresh := m.Rights()
	if fresh.Owner == old.Owner || fresh.Terminals || m.PermitsTerminal("reviewer") {
		t.Fatal("replacement inherited access")
	}
	if m.AllowTerminal(current.Generation, "reviewer") == nil {
		t.Fatal("late approval after termination")
	}
}
