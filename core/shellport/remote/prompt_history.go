package remote

import (
	"context"
	"errors"

	"crude/agent/prompthistory"
	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.PromptHistory = (*Workspace)(nil)
var _ shellport.PromptHistoryAttachments = (*Workspace)(nil)

func (w *Workspace) ImportPromptHistoryAttachment(ctx context.Context, sessionID, entryID string, index int) (sessiondb.Reference, error) {
	var result coreprotocol.ReferenceView
	err := w.call(ctx, coreprotocol.HistoryImportAttachment, &coreprotocol.HistoryCommand{SessionID: sessionID, EntryID: entryID, AttachmentIndex: index}, &result)
	return result.Reference, err
}

func historyEntries(result coreprotocol.HistoryListResult) []prompthistory.Entry {
	entries := make([]prompthistory.Entry, len(result.Entries))
	for i, e := range result.Entries {
		entries[i] = prompthistory.Entry{ID: e.ID, Text: e.Text, Project: e.Project, SessionID: e.SessionID, Count: e.Count, FirstSeen: e.FirstSeen, LastSeen: e.LastSeen}
		for _, a := range e.Attachments {
			entries[i].Attachments = append(entries[i].Attachments, prompthistory.Attachment{Start: a.Start, End: a.End, Reference: a.Reference.Reference, Unavailable: a.Unavailable})
		}
	}
	return entries
}

// DeletePromptHistory removes one prompt by its exact history identity.
func (w *Workspace) DeletePromptHistory(ctx context.Context, id string) error {
	return w.callApplicationHistory(ctx, coreprotocol.HistoryDelete, &coreprotocol.HistoryCommand{EntryID: id}, &coreprotocol.Empty{})
}

// ListPromptHistory returns the application history, regardless of session.
func (w *Workspace) ListPromptHistory(ctx context.Context) ([]prompthistory.Entry, error) {
	var result coreprotocol.HistoryListResult
	err := w.callApplicationHistory(ctx, coreprotocol.HistoryList, &coreprotocol.HistoryCommand{}, &result)
	return historyEntries(result), err
}

func (w *Workspace) callApplicationHistory(ctx context.Context, method string, input *coreprotocol.HistoryCommand, result coreprotocol.Target) error {
	client, _ := w.conn()
	if client == nil {
		return errDisconnected
	}
	return client.Call(ctx, "", method, input, result)
}

// RecordPromptHistory stores a prompt with its exact attachments and returns the new history.
func (w *Workspace) RecordPromptHistory(ctx context.Context, sessionID, text string, attachments []prompthistory.Attachment) ([]prompthistory.Entry, error) {
	if sessionID == "" {
		return nil, errors.New("prompt history needs an exact open session")
	}
	in := coreprotocol.HistoryCommand{SessionID: sessionID, Text: text}
	if len(attachments) > 0 {
		// Resolve revisions through the typed core read, not a guessed hash or a
		// client-local file path. The sent reference snapshot must still match.
		var refs coreprotocol.ReferenceListResult
		if err := w.call(ctx, coreprotocol.ReferenceList, &coreprotocol.ReferenceCommand{SessionID: sessionID}, &refs); err != nil {
			return nil, err
		}
		for _, a := range attachments {
			var exact coreprotocol.ReferenceView
			for _, ref := range refs.References {
				if ref.Reference.ID == a.Reference.ID && ref.Reference == a.Reference && ref.Revision != "" {
					exact = ref
					break
				}
			}
			if exact.Revision == "" || a.Unavailable {
				return nil, errors.New("prompt history reference changed or is unavailable")
			}
			in.Attachments = append(in.Attachments, coreprotocol.HistoryAttachment{Start: a.Start, End: a.End, Reference: exact})
		}
	}
	if err := w.call(ctx, coreprotocol.HistoryRecord, &in, &coreprotocol.Empty{}); err != nil {
		return nil, err
	}
	return w.ListPromptHistory(ctx)
}
