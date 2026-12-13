package control

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"unicode/utf8"

	"crude/types/inspect"
)

// Output pages are reads of an already authorized result. They cannot invoke
// its producer. Keep the two scopes separate: no shell data changes owners.
const (
	DomainOutput = "operation.output"
	ShellOutput  = "shell.output"
)

// OutputOwner binds the retained observation to the caller, run, workspace and
// attachment. A command-specific resource ID is not a continuation credential.
func OutputOwner(in Request, attachment ShellOwner) string {
	raw, _ := json.Marshal([]any{in.Target.WorkspaceID, in.Caller, in.Target.SessionID, in.Target.ExecutionID, in.Target.Shell, attachment})
	return fmt.Sprintf("output:%x", sha256.Sum256(raw))
}

// PageOutput is a last resort for an otherwise valid overflow, not a substitute
// for a command's own structured projection. Call on the owner's worker.
func PageOutput(ctx context.Context, store *inspect.Store, owner, reader string, in Request, r Result) Result {
	if len(r.Output) <= MaxValueBytes || len(r.Output) > 4<<20 || r.RequestID != in.ID || !utf8.Valid(r.Output) || !json.Valid(r.Output) {
		return r
	}
	original := r.Output
	r.Output = nil
	if r.Validate() != nil {
		r.Output = original
		return r
	}
	page, err := store.Read(ctx, owner, inspect.Request{View: reader, Limit: 3, MaxBytes: 8192}, func(context.Context) (inspect.Observation, error) {
		source, _ := json.Marshal(map[string]any{"command": in.CommandID, "bytes": len(original)})
		obs := inspect.Observation{Source: source}
		for start := 0; start < len(original); {
			end := min(start+1024, len(original))
			for end < len(original) && !utf8.RuneStart(original[end]) {
				end--
			}
			value, _ := json.Marshal(string(original[start:end]))
			obs.Records = append(obs.Records, inspect.Record{ID: strconv.Itoa(start), Kind: "json", Value: value})
			start = end
		}
		return obs, nil
	})
	if err != nil {
		r.Output = original
		return r
	}
	r.Output = outputPage(page)
	return r
}

func outputPage(page inspect.Page) json.RawMessage {
	page.Guidance = "Join record values in order for the original JSON. Pass next as arguments.page to " + page.View + ". Never repeat an action for output."
	raw, _ := json.Marshal(page)
	return raw
}

// ContinueOutput reads only an immutable page previously issued to this owner.
func ContinueOutput(ctx context.Context, store *inspect.Store, owner string, in Request, page inspect.Request) Result {
	r := Result{RequestID: in.ID, OperationID: in.ID, State: Committed}
	page.View = in.CommandID
	if page.SnapshotID != "" {
		value, err := store.Read(ctx, owner, page, nil)
		if err == nil {
			r.Output = outputPage(value)
			return r
		}
	}
	r.State = Failed
	r.Fault = &Fault{Code: Invalid, Message: "Output is unavailable. Use the exact next page in the same run and window. For an expired read, narrow the original query. For an action, check operation.receipt without repeating it."}
	return r
}
