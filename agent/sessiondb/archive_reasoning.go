package sessiondb

import (
	"database/sql"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"crude/agent/provider"
	"crude/types/reasoning"
)

const archiveReasoningV5 = `
CREATE TABLE IF NOT EXISTS root_archive_reasoning (
    session_id TEXT NOT NULL REFERENCES root_archive_heads(session_id) ON UPDATE CASCADE ON DELETE CASCADE,
    provider_id TEXT NOT NULL,
    account_id TEXT NOT NULL,
    model_id TEXT NOT NULL,
    generation INTEGER NOT NULL,
    raw INTEGER NOT NULL,
    runes INTEGER NOT NULL,
    PRIMARY KEY (session_id, provider_id, account_id, model_id, generation)
);
`

func recordArchiveReasoning(execute func(string, ...any) error, sessionID string, message provider.ChatMessage, meta DisplayMeta) error {
	if meta.ProviderID == "" || meta.AccountID == "" || meta.ModelID == "" || meta.TurnGeneration == 0 {
		return nil
	}
	raw := false
	switch message.ReasoningDisplay.Kind {
	case reasoning.Raw:
		raw = true
	case reasoning.Unknown, reasoning.Provisional, reasoning.InferredSummary, reasoning.InferredRaw:
	default:
		return nil
	}
	return execute(`INSERT INTO root_archive_reasoning(session_id,provider_id,account_id,model_id,generation,raw,runes)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(session_id,provider_id,account_id,model_id,generation) DO UPDATE SET
		raw=MAX(raw,excluded.raw),runes=runes+excluded.runes`,
		sessionID, meta.ProviderID, meta.AccountID, meta.ModelID, meta.TurnGeneration, raw, utf8.RuneCountInString(message.ReasoningContent))
}

func recordArchiveReasoningTx(tx *sql.Tx, sessionID string, message provider.ChatMessage) error {
	var raw sql.NullString
	err := tx.QueryRow(`SELECT display_meta FROM messages WHERE internal_id=?`, message.InternalID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!raw.Valid || raw.String == "") {
		return nil
	}
	if err != nil {
		return err
	}
	var meta DisplayMeta
	if err := json.Unmarshal([]byte(raw.String), &meta); err != nil {
		return err
	}
	return recordArchiveReasoning(func(query string, args ...any) error {
		_, err := tx.Exec(query, args...)
		return err
	}, sessionID, message, meta)
}

// ArchivedReasoning returns route-specific accepted evidence without decoding
// old reasoning bodies. Raw explicitly observed text overrides ratios.
func ArchivedReasoning(db *sql.DB, sessionID, providerID, accountID, modelID string) (map[uint64]int, bool, error) {
	rows, err := db.Query(`SELECT generation,raw,runes FROM root_archive_reasoning WHERE session_id=? AND provider_id=? AND account_id=? AND model_id=?`,
		sessionID, providerID, accountID, modelID)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	evidence := make(map[uint64]int)
	for rows.Next() {
		var generation uint64
		var raw bool
		var runes int
		if err := rows.Scan(&generation, &raw, &runes); err != nil {
			return nil, false, err
		}
		if raw {
			return nil, true, nil
		}
		evidence[generation] = runes
	}
	return evidence, false, rows.Err()
}
