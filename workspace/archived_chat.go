package workspace

import (
	"context"
	"database/sql"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/conversation"
	"crude/workspace/agentstate"
	"crude/workspace/transcript"
)

// appendChatRecords adds the compactions and status rows of a page's time.
func appendChatRecords(views []conversation.Message, span chatSpan, compactions []sessiondb.CompactionRecord, status []sessiondb.StatusRow) []conversation.Message {
	for _, record := range compactions {
		if view := compactionRecordView(record); span.holds(view.Time) {
			views = append(views, view)
		}
	}
	for _, row := range status {
		if view := agentstate.StatusRow(row); span.holds(view.Time) {
			views = append(views, view)
		}
	}
	return views
}

// ReadChatPage returns an older page of a chat as it was shown: the stored
// messages with the deliveries, compactions and status rows between them.
func ReadChatPage(ctx context.Context, db *sql.DB, board *collaboration.Store, sessionID, agentID string, before *sessiondb.TranscriptCursor, limit int, log Logger) ([]conversation.Message, *sessiondb.TranscriptCursor, error) {
	views, next, err := ReadArchivedChat(db, sessionID, before, limit)
	if err != nil {
		return nil, nil, err
	}
	var span chatSpan
	if before != nil {
		if span.until, err = sessiondb.TranscriptTime(db, *before); err != nil {
			return nil, nil, err
		}
	}
	if next != nil {
		if span.from, err = sessiondb.TranscriptTime(db, *next); err != nil {
			return nil, nil, err
		}
	}
	compactions, err := sessiondb.ListCompactionRecords(db, sessionID, "")
	if err != nil {
		return nil, nil, err
	}
	status, err := sessiondb.ListStatusRows(db)
	if err != nil {
		return nil, nil, err
	}
	recoveries, err := sessiondb.LoadRecoveryRecordsForOwner(db, sessionID, sessionID)
	if err != nil {
		return nil, nil, err
	}
	views = transcript.MergeRecoveryRows(views, recoveriesOf(views, recoveries, span))
	views = appendChatRecords(views, span, compactions, status)
	archived := func(id string) (bool, error) { return sessiondb.TranscriptHasMessage(db, id) }
	return orderRestoredTranscriptWithArchive(ctx, board, agentID, views, log, span, archived), next, ctx.Err()
}

// ReadArchivedChat returns a page of the real transcript, including the
// immutable preparation evidence that a display row can reference across
// page boundaries.
func ReadArchivedChat(db *sql.DB, sessionID string, before *sessiondb.TranscriptCursor, limit int) ([]conversation.Message, *sessiondb.TranscriptCursor, error) {
	page, err := sessiondb.LoadTranscriptPage(db, sessionID, before, limit)
	if err != nil {
		return nil, nil, err
	}
	messages := page.Messages
	for _, row := range page.Messages {
		for _, snapshot := range row.Meta.Snapshots {
			switch {
			case snapshot.Role == conversation.RoleUser && len(snapshot.ReferenceLabels) != 0 && len(snapshot.Attachments) == 0:
				prepared, found, err := sessiondb.LoadRootMessageIdentity(db, sessionID, snapshot.InternalID+provider.InputReferencesSuffix)
				if err != nil {
					return nil, nil, err
				}
				if found {
					messages = append(messages, sessiondb.MessageWithMeta{Msg: prepared})
				}
			case snapshot.ToolName == "multi_tool_use.parallel" && snapshot.ToolInput == "" && snapshot.ToolID != "":
				producer, found, err := sessiondb.LoadTranscriptCallProducer(db, row.Turn, snapshot.ToolID)
				if err != nil {
					return nil, nil, err
				}
				if found {
					messages = append(messages, sessiondb.MessageWithMeta{Msg: producer})
				}
			}
		}
	}
	return ConvertMessagesForDisplay(messages), page.Before, nil
}
