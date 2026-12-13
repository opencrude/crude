package control

import (
	"encoding/json"
	"strings"
	"testing"

	"crude/types/inspect"
)

func TestOutputPagesPreserveIdentityAndExactBytes(t *testing.T) {
	for _, reader := range []string{ShellOutput, DomainOutput} {
		var store inspect.Store
		in := Request{ID: "original", CommandID: "files.read", Caller: Caller{Kind: AgentCaller, AgentID: "agent", RunID: "run-1"}, Target: Target{WorkspaceID: "one", SessionID: "session"}}
		shell := ShellOwner{ClientID: "client", Epoch: 2}
		owner := OutputOwner(in, shell)
		text, _ := json.Marshal(strings.Repeat("α🧭\n\"", 12000))
		result := PageOutput(t.Context(), &store, owner, reader, in, Result{RequestID: in.ID, OperationID: "receipt", State: Applied, ResourceIDs: []string{"stable"}, Output: text})
		if result.State != Applied || result.OperationID != "receipt" || result.ResourceIDs[0] != "stable" {
			t.Fatal("identity or outcome lost")
		}
		in.CommandID = reader
		in.ID = "read"
		var got strings.Builder
		for range 150 {
			var page inspect.Page
			if result.Validate() != nil || json.Unmarshal(result.Output, &page) != nil || page.View != reader || page.Returned == 0 || len(result.Output) > 8192 {
				t.Fatalf("invalid output page: %d bytes, fault %v", len(result.Output), result.Fault)
			}
			for _, row := range page.Records {
				var piece string
				if err := json.Unmarshal(row.Value, &piece); err != nil {
					t.Fatal(err)
				}
				got.WriteString(piece)
			}
			if page.Complete {
				break
			}
			if page.Next == nil {
				t.Fatal("missing next")
			}
			other := in
			other.Caller.RunID = "run-2"
			if leak := ContinueOutput(t.Context(), &store, OutputOwner(other, shell), other, *page.Next); leak.Fault == nil || len(leak.Output) != 0 {
				t.Fatal("another run read the output")
			}
			result = ContinueOutput(t.Context(), &store, owner, in, *page.Next)
		}
		if got.String() != string(text) {
			t.Fatal("output changed across page boundaries")
		}
	}
}
