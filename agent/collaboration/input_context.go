package collaboration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// ReadInputContext returns the private preparation of one exact delivery.
// The Board event never carries this context.
func (store *Store) ReadInputContext(ctx context.Context, deliveryID, eventID, recipientID string) ([]string, error) {
	var parts []string
	err := store.readTransaction(ctx, func(tx *sql.Tx) error {
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT c.context_json FROM collaboration_input_context c
			JOIN collaboration_deliveries d ON c.delivery_id=d.id
			WHERE d.id=? AND d.event_id=? AND d.recipient_id=?`, deliveryID, eventID, recipientID).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(raw), &parts)
	})
	return parts, err
}
