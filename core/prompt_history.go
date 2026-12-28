package core

import (
	"context"
	"crude/types/usertext"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"crude/workspace"
	"crude/workspace/promptrefs"

	"crude/agent/prompthistory"
	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/types/control"
)

func (c *Connection) dispatchApplicationHistory(ctx context.Context, request coreprotocol.Request) <-chan coreprotocol.Response {
	ready := make(chan coreprotocol.Response, 1)
	var input coreprotocol.HistoryCommand
	if err := rpccall.DecodeRequest(request, &input); err != nil {
		ready <- rpccall.FaultOf(request, "invalid_request", err)
		return ready
	}
	r := c.runtime
	r.mu.Lock()
	if r.closed || r.draining || r.stopping || r.history == nil {
		r.mu.Unlock()
		ready <- rpccall.FaultOf(request, "history_unavailable", usertext.InputError("Prompt history is not available."))
		return ready
	}
	r.factoryWG.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.factoryWG.Done()
		mutation := request.Method == coreprotocol.HistoryDelete
		if mutation {
			prior, fresh, err := r.receipts.Begin(ctx, request)
			if err != nil {
				ready <- rpccall.FaultOf(request, "receipt_failed", err)
				return
			}
			if !fresh {
				if prior.State == "completed" {
					ready <- prior.Response
				} else {
					ready <- rpccall.FaultOf(request, "outcome_"+prior.State, usertext.InputError("Check the original removal request before retrying."))
				}
				return
			}
		}
		value, err := runHistoryCommand(ctx, r.history, r.historyPath, "", nil, request.Method, input)
		var result coreprotocol.Response
		if err != nil {
			result = rpccall.FaultOf(request, "history_failed", err)
		} else {
			result = rpccall.RespondValue(request, value)
		}
		if mutation {
			if err := r.receipts.Complete(context.WithoutCancel(ctx), request, result); err != nil {
				result = rpccall.FaultOf(request, "outcome_uncertain", usertext.InputError("Check the original removal request before retrying."))
			}
		}
		ready <- result
	}()
	return ready
}

func historyView(e prompthistory.Entry) coreprotocol.HistoryEntry {
	out := coreprotocol.HistoryEntry{ID: e.ID, Text: e.Text, Project: e.Project, SessionID: e.SessionID, Count: e.Count, FirstSeen: e.FirstSeen, LastSeen: e.LastSeen}
	for _, item := range e.Attachments {
		out.Attachments = append(out.Attachments, coreprotocol.HistoryAttachment{Start: item.Start, End: item.End, Reference: referenceView(item.Reference), Unavailable: item.Unavailable})
	}
	return out
}

func (a *actor) prepareHistory(request coreprotocol.Request) func(context.Context) coreprotocol.Response {
	if a.runtime == nil || a.runtime.history == nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.Fault(request, "history_unavailable", "application-owned prompt history has not been injected into the core")
		}
	}
	var in coreprotocol.HistoryCommand
	if err := rpccall.DecodeRequest(request, &in); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}
	}
	var store promptrefs.SessionStore
	for _, owner := range a.ws.Sessions {
		if owner.SessionID == in.SessionID {
			if request.Method == coreprotocol.HistoryRecord && !owner.RetainPrompts() {
				return func(context.Context) coreprotocol.Response { return rpccall.Respond(request, coreprotocol.Empty{}) }
			}
			store = owner.RefStore
			break
		}
	}
	h, path := a.runtime.history, a.runtime.historyPath
	project := a.ws.RootPath
	return func(ctx context.Context) coreprotocol.Response {
		if err := ctx.Err(); err != nil {
			return rpccall.FaultOf(request, "cancelled", err)
		}
		value, err := runHistoryCommand(ctx, h, path, project, store, request.Method, in)
		if err != nil {
			return rpccall.FaultOf(request, "history_failed", err)
		}
		return rpccall.RespondValue(request, value)
	}
}

func runHistoryCommand(ctx context.Context, h *prompthistory.Store, path, project string, store promptrefs.SessionStore, method string, in coreprotocol.HistoryCommand) (coreprotocol.Value, error) {
	referenceCommandMu.Lock()
	defer referenceCommandMu.Unlock()
	list := func() coreprotocol.HistoryListResult {
		out := coreprotocol.HistoryListResult{Entries: []coreprotocol.HistoryEntry{}}
		for _, entry := range h.Entries() {
			out.Entries = append(out.Entries, historyView(entry))
		}
		return out
	}
	if method == coreprotocol.HistoryDelete {
		return wire(coreprotocol.Empty{}), workspace.DeletePrompts(ctx, h, path, in.EntryIDs)
	}
	if method == coreprotocol.HistoryList {
		return wire(list()), nil
	}
	if method == coreprotocol.HistoryRecord {
		if store == nil || in.SessionID == "" {
			return nil, errors.New("exact reference session is not open")
		}
		if !utf8.ValidString(in.Text) || strings.TrimSpace(in.Text) == "" || len(strings.TrimSpace(in.Text)) > 32<<10 {
			return nil, errors.New("invalid history prompt")
		}
		runes, end := []rune(in.Text), 0
		var attachments []prompthistory.Attachment
		for _, item := range in.Attachments {
			ref, ok := store.Reference(item.Reference.Reference.ID)
			if !ok || !ref.Active() || ref.SessionID != in.SessionID || item.Reference.Revision == "" || item.Reference.Revision != entityRevision(ref) || item.Unavailable {
				return nil, errors.New("history attachment is stale or belongs to another session")
			}
			if item.Start < end || item.End <= item.Start || item.End > len(runes) || string(runes[item.Start:item.End]) != ref.DisplayName() {
				return nil, errors.New("invalid attachment rune span")
			}
			end = item.End
			if ref.FilePath != "" {
				if _, err := prompthistory.ReadAttachment(ref.FilePath); err != nil {
					return nil, err
				}
			}
			attachments = append(attachments, prompthistory.Attachment{Start: item.Start, End: item.End, Reference: ref})
		}
		h.RecordForSession(project, in.SessionID, in.Text, time.Now(), attachments...)
		if err := h.Save(path); err != nil {
			return nil, err
		}
		return wire(coreprotocol.Empty{}), nil
	}
	var entry prompthistory.Entry
	for _, e := range h.Entries() {
		if e.ID == in.EntryID {
			entry = e
			break
		}
	}
	if entry.ID == "" {
		return nil, errors.New("exact history entry is missing")
	}
	if method == coreprotocol.HistoryImportAttachment {
		if store == nil || in.SessionID == "" || in.AttachmentIndex < 0 || in.AttachmentIndex >= len(entry.Attachments) {
			return nil, errors.New("exact destination session or history attachment is unavailable")
		}
		selected := entry.Attachments[in.AttachmentIndex]
		if selected.Unavailable || !selected.Reference.Active() {
			return nil, errors.New("history attachment is unavailable")
		}
		ref, err := store.ImportReference(selected.Reference)
		if err != nil {
			return nil, err
		}
		return wire(referenceView(ref)), nil
	}
	if method == coreprotocol.HistoryRestore {
		if store == nil {
			return nil, errors.New("exact destination session is not open")
		}
		text, spans, err := store.RestorePrompt(entry)
		if err != nil {
			return nil, err
		}
		out := coreprotocol.HistoryRestoreResult{Text: text, Attachments: spans}
		seen := make(map[string]bool)
		for _, target := range spans {
			if seen[target.ReferenceID] {
				continue
			}
			seen[target.ReferenceID] = true
			ref, _ := store.Reference(target.ReferenceID)
			out.References = append(out.References, referenceView(ref))
		}
		return wire(out), nil
	}
	if method == coreprotocol.HistoryReadMedia {
		if in.AttachmentIndex < 0 || in.AttachmentIndex >= len(entry.Attachments) {
			return nil, errors.New("invalid attachment index")
		}
		attachment := entry.Attachments[in.AttachmentIndex]
		if attachment.Unavailable || attachment.Reference.FilePath == "" {
			return nil, errors.New("history media is unavailable")
		}
		data, err := prompthistory.ReadAttachment(attachment.Reference.FilePath)
		if err != nil {
			return nil, err
		}
		return wired(referenceChunk(referenceView(attachment.Reference), data, true, in.Offset, in.Digest))
	}
	return nil, errors.New("unknown history operation")
}

func (a *actor) prepareSavedPromptControl(in control.Request) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var input struct {
		ID     string `json:"id"`
		Query  string `json:"query"`
		Offset int    `json:"offset"`
	}
	if err := controlDecode(in.Input, &input); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	if input.Offset < 0 || (in.Target.ResourceID != "" && in.Target.ResourceID != input.ID) {
		return controlFailure(in, control.Invalid, "Use an exact saved prompt ID or a nonnegative offset.")
	}
	h, path := a.runtime.history, a.runtime.historyPath
	if h == nil {
		return controlFailure(in, control.Unavailable, "Prompt history is not available.")
	}
	return func(ctx context.Context) control.Result {
		if err := ctx.Err(); err != nil {
			return failedControl(in, control.OperationFailed, err.Error())
		}
		out := control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Committed}
		if in.CommandID == "history.remove_saved_prompt" {
			if _, err := runHistoryCommand(ctx, h, path, "", nil, coreprotocol.HistoryDelete, coreprotocol.HistoryCommand{EntryIDs: []string{input.ID}}); err != nil {
				return failedControl(in, control.OperationFailed, err.Error())
			}
			return out
		}
		entries := h.Entries()
		page := make([]coreprotocol.HistoryEntry, 0, 20)
		query := strings.ToLower(strings.TrimSpace(input.Query))
		seen, next := 0, 0
		for _, e := range slices.Backward(entries) {

			if query != "" && !strings.Contains(strings.ToLower(e.Text), query) && !strings.Contains(strings.ToLower(e.Project), query) {
				continue
			}
			seen++
			if seen <= input.Offset {
				continue
			}
			if len(page) == cap(page) {
				next = seen - 1
				break
			}
			page = append(page, coreprotocol.HistoryEntry{ID: e.ID, Text: e.Text, Project: e.Project, SessionID: e.SessionID, Count: e.Count, FirstSeen: e.FirstSeen, LastSeen: e.LastSeen})
		}
		out.Output = controlJSON(map[string]any{"entries": page, "next_offset": next})
		return out
	}, nil, true
}
