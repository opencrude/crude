package workspace

import (
	"context"
	"slices"
	"time"

	"crude/agent/collaboration"
	"crude/agent/sessiondb"
	"crude/types/conversation"
)

// orderRestoredTranscript merges the transcript and its separately owned
// Board deliveries. Use when the recipient admitted a delivery, not when the
// sender posted it. The original timestamp and attribution remain visible.
func orderRestoredTranscript(ctx context.Context, board *collaboration.Store, agentID string, rows []conversation.Message, log Logger) []conversation.Message {
	var deliveredAt map[string]time.Time
	if board != nil && agentID != "" {
		deliveries, err := board.AdmittedEvents(ctx, agentID)
		if err != nil {
			if log != nil {
				log.Warn("COLLAB", "transcript_delivery_read_failed", "agent_id", agentID, "error", err.Error())
			}
		} else if len(deliveries) != 0 {
			present := make(map[string]bool, len(rows))
			for _, row := range rows {
				present[row.InternalID] = true
			}
			deliveredAt = make(map[string]time.Time, len(deliveries))
			for _, entry := range deliveries {
				id := entry.Event.ID
				deliveredAt[id] = entry.At
				if !present[id] {
					rows = append(rows, collaboration.TranscriptMessage(entry.Event))
					present[id] = true
				}
			}
		}
	}
	position := func(row conversation.Message) time.Time {
		if admitted := deliveredAt[row.InternalID]; !admitted.IsZero() {
			return admitted
		}
		return row.Time
	}
	slices.SortStableFunc(rows, func(left, right conversation.Message) int {
		return position(left).Compare(position(right))
	})
	return rows
}

func messageFromView(view conversation.Message) conversation.Message {
	return conversation.CloneMessage(view)
}

// statusRowView is the transcript row of a session status change, identical
// whether it arrives live or is hydrated from the session.
func statusRowView(row sessiondb.StatusRow) conversation.Message {
	return conversation.Message{InternalID: row.ID, Role: conversation.RoleStatus, LifecyclePhase: row.Phase,
		LifecycleOperationID: row.ID, Content: row.Content, Time: row.CreatedAt}
}
