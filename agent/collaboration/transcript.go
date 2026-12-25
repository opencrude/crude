package collaboration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"crude/agent/provider"
	"crude/types/command"
	"crude/types/conversation"
)

// AdmittedEvent binds the original message to this recipient's durable
// delivery time. A note can arrive well after its sender published it.
type AdmittedEvent struct {
	Event Event
	At    time.Time
}

// AdmittedEvents reads the addressed events that entered this agent's chat.
// Human steering is already retained as an ordinary transcript row, including
// its attachments. Pending and unrelated deliveries never enter the result. The
// events entered at from or later and before until; a zero time is no limit.
func (store *Store) AdmittedEvents(ctx context.Context, agentID string, from, until time.Time) ([]AdmittedEvent, error) {
	var out []AdmittedEvent
	first, end := int64(math.MinInt64), int64(math.MaxInt64)
	if !from.IsZero() {
		first = from.UnixNano()
	}
	if !until.IsZero() {
		end = until.UnixNano()
	}
	err := store.readTransaction(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT e.event_json,d.admitted_at
			FROM collaboration_deliveries d JOIN collaboration_events e ON e.id=d.event_id
			WHERE e.workspace_id=? AND d.recipient_id=? AND d.state=? AND e.kind<>? AND d.admitted_at>=? AND d.admitted_at<?
			ORDER BY d.admitted_at,e.sequence`, store.workspaceID, agentID, DeliveryAdmitted, EventHumanSteering, first, end)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var encoded []byte
			var nanos int64
			if err := rows.Scan(&encoded, &nanos); err != nil {
				return err
			}
			var event Event
			if err := json.Unmarshal(encoded, &event); err != nil {
				return fmt.Errorf("decode admitted collaboration event: %w", err)
			}
			out = append(out, AdmittedEvent{Event: event, At: timeFromUnixNano(nanos)})
		}
		return rows.Err()
	})
	return out, err
}

// Attribution returns detached recipient and source evidence for an event.
func (event Event) Attribution() *provider.CollaborationAttribution {
	attribution := &provider.CollaborationAttribution{
		EventID: event.ID, ThreadID: event.ThreadID, SenderID: event.SenderID,
		SenderName: event.SenderName, Kind: string(event.Kind), RequestID: event.RequestID,
		RequestRevision: event.RequestRevision, RunID: event.RunID, Broadcast: event.Broadcast,
		Command: command.Clone(event.Command),
	}
	for _, recipient := range event.Recipients {
		attribution.RecipientIDs = append(attribution.RecipientIDs, recipient.ID)
		attribution.RecipientNames = append(attribution.RecipientNames, recipient.Name)
	}
	for _, reference := range event.References {
		switch reference.Kind {
		case "report":
			attribution.ArtifactID, attribution.ArtifactRevision = reference.ID, reference.Revision
		case "history_message":
			attribution.HistoryMessageID = reference.ID
		}
	}
	return attribution
}

// TranscriptMessage projects the exact event to its live and restored chat
// row. Its send time remains visible; the recipient's admission orders it.
func TranscriptMessage(event Event) conversation.Message {
	return conversation.Message{InternalID: event.ID, Role: conversation.RoleUser, Origin: provider.OriginPeer,
		Content: event.Body, Collaboration: event.Attribution(), Time: event.CreatedAt}
}
