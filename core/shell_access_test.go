package core

import (
	"encoding/json"
	"testing"
	"time"

	"crude/types/control"
	"crude/workspace/commandrun"
)

func TestTerminalMutationTargetCannotSubstituteLease(t *testing.T) {
	for _, tc := range []struct{ id, payload, want string }{
		{"terminal.control", `{"id":"t1"}`, "t1"},
		{"terminal.input", `{"lease":{"TerminalID":"t2"},"kind":"text","text":"x"}`, "t2"},
		{"terminal.process", `{"lease":{"TerminalID":"t3"},"action":"stop"}`, "t3"},
		{"terminal.close", `{"id":"t4"}`, "t4"},
		{"terminal.input", `{"id":"t1","lease":{"TerminalID":"t2"}}`, ""},
		{"terminal.create", `{"id":"t1"}`, ""},
	} {
		r := control.Request{CommandID: tc.id, Input: json.RawMessage(tc.payload)}
		if got := terminalMutationTarget(r); got != tc.want {
			t.Fatalf("%s: %q, want %q", tc.id, got, tc.want)
		}
		r.Target.ResourceID = "other"
		if terminalMutationTarget(r) != "" {
			t.Fatal("wrong resource permitted")
		}
		if requestsShellAccess(tc.id) {
			t.Fatal("ordinary terminal operation classified as an access request")
		}
	}
}

// A named terminal must still go through the asynchronous review even on
// an administrator core. A nil terminal service prevents any OS prompts.
func TestElevatedCoreRequestsAccountApproval(t *testing.T) {
	for _, purpose := range []string{"use", "terminal"} {
		t.Run(purpose, func(t *testing.T) {
			m := commandrun.New()
			defer m.CloseAndWait()
			v := m.Rights()
			v.Core = true
			v.Account = "reviewer"
			v.Purpose = purpose
			a := &actor{commands: make(chan actorCommand), stop: make(chan struct{})}
			defer close(a.stop)
			if _, err := a.startAccessTask(t.Context(), "agent", t.TempDir(), m, nil, v); err != nil {
				t.Fatal(err)
			}
			// The first actor publication must be the pending human decision. The
			// worker cannot advance past the publication until this test releases it.
			select {
			case <-a.commands:
			case <-time.After(5 * time.Second):
				t.Fatal("no approval publication")
			}
			got := m.Rights()
			if got.Pending == "" || got.Account != v.Account || got.Purpose != purpose || m.PermitsTerminal(v.Account) {
				t.Fatalf("missing separate account approval: %+v", got)
			}
			if err := m.DecideAccess(commandrun.AccessDecision{Owner: got.Owner, Generation: got.Generation, Pending: got.Pending, Action: "deny"}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestElevatedCoreAllowsOnlyApprovedTerminalAccounts(t *testing.T) {
	m := commandrun.New()
	defer m.CloseAndWait()
	if !permitsTerminal(m, true, "") || permitsTerminal(m, true, "reviewer") {
		t.Fatal("wrong core access scope")
	}
	if err := m.AllowTerminal(0, "reviewer"); err != nil {
		t.Fatal(err)
	}
	if !permitsTerminal(m, true, "reviewer") || permitsTerminal(m, true, "builder") {
		t.Fatal("approval escaped its login")
	}
	if err := m.ChangeAccess(1, nil); err != nil {
		t.Fatal(err)
	}
	if permitsTerminal(m, true, "reviewer") || !permitsTerminal(m, true, "") {
		t.Fatal("revocation must not change core rights")
	}
}
