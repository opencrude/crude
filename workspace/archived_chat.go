package workspace

import (
	"database/sql"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/conversation"
)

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
