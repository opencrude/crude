package workspace

import (
	"context"
	"slices"
	"time"

	"crude/agent/collaboration"
	"crude/types/conversation"
)

// orderRestoredTranscript merges the transcript and its separately owned
// Board deliveries. Use when the recipient admitted a delivery, not when the
// sender posted it. The original timestamp and attribution remain visible.
func orderRestoredTranscript(ctx context.Context, board *collaboration.Store, agentID string, rows []conversation.Message, log Logger) []conversation.Message {
	return orderRestoredTranscriptWithArchive(ctx, board, agentID, rows, log, chatSpan{}, nil)
}

// chatSpan is the time of one page of a chat: from its first row until the
// first row of the next page. A zero time is no limit.
type chatSpan struct{ from, until time.Time }

func (s chatSpan) holds(at time.Time) bool {
	return (s.from.IsZero() || !at.Before(s.from)) && (s.until.IsZero() || at.Before(s.until))
}

func orderRestoredTranscriptWithArchive(ctx context.Context, board *collaboration.Store, agentID string, rows []conversation.Message, log Logger, span chatSpan, archived func(string) (bool, error)) []conversation.Message {
	var deliveredAt map[string]time.Time
	if board != nil && agentID != "" {
		deliveries, err := board.AdmittedEvents(ctx, agentID, span.from, span.until)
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
					if archived != nil {
						retained, err := archived(id)
						if err != nil {
							if log != nil {
								log.Warn("COLLAB", "transcript_membership_read_failed", "agent_id", agentID, "error", err.Error())
							}
						} else if retained {
							continue
						}
					}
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
