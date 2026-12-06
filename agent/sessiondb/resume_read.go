package sessiondb

import (
	"context"
	"database/sql"
	"errors"
	"runtime"
	"slices"
	"sync"
)

// ResumeHistory is the durable evidence used to rebuild a cold session.
// If an interrupted root owns its archive, Transcript contains the stored
// columns to verify and Identities contains the root's immutable registry.
// Otherwise Transcript carries the combined display rows and identities.
type ResumeHistory struct {
	Transcript []TranscriptRow
	Recoveries []RecoveryCheckpoint
	Identities MessageIdentities
	Verify     bool
	Archive    *ArchiveHead
}

// ReadIndexedResumeHistory reads the mutable suffix of a sealed root. An old
// incident without an exact cut must still use the full restore path.
func ReadIndexedResumeHistory(db *sql.DB, sessionID string, head ArchiveHead) (ResumeHistory, bool, error) {
	recoveries, err := LoadOpenRecoveryCheckpoints(db, sessionID)
	if err != nil {
		return ResumeHistory{}, false, err
	}
	history := ResumeHistory{Recoveries: recoveries, Archive: &head}
	var first *RecoveryCheckpoint
	for i := range recoveries {
		checkpoint := &recoveries[i]
		if checkpoint.ContextOwnerID != sessionID {
			continue
		}
		if checkpoint.ArchivePrefix == nil {
			return ResumeHistory{}, false, nil
		}
		if first == nil {
			first = checkpoint
		}
	}
	if first == nil {
		history.Transcript, err = LoadUnsealedTranscript(db, sessionID, head, TranscriptMessages)
		return history, err == nil, err
	}
	history.Verify = true
	history.Transcript, history.Identities, err = ReadIndexedRecoverySuffix(db, sessionID, first)
	return history, err == nil, err
}

// ReadIndexedRecoverySuffix reads the exact evidence after this incident's cut.
func ReadIndexedRecoverySuffix(db *sql.DB, sessionID string, checkpoint *RecoveryCheckpoint) ([]TranscriptRow, MessageIdentities, error) {
	rows, err := LoadUnsealedTranscript(db, sessionID, *checkpoint.ArchivePrefix, TranscriptColumns)
	if err != nil {
		return nil, MessageIdentities{}, err
	}
	identities := make([]string, 0, len(checkpoint.Archive)+len(rows))
	for _, message := range checkpoint.Archive {
		if message.InternalID != "" {
			identities = append(identities, message.InternalID)
		}
	}
	for _, row := range rows {
		if row.InternalID.String != "" {
			identities = append(identities, row.InternalID.String)
		}
	}
	stored, err := loadSelectedMessageIdentities(db, sessionID, identities)
	return rows, stored, err
}

// ReadResumeHistory reads one coherent pre-activation database state.
// Large files can read their independent immutable tables concurrently.
// A reserved SQLite write lock prevents a same-length change (not just an
// append) from putting the readers into different WAL snapshots.
func ReadResumeHistory(ctx context.Context, db *sql.DB, path, sessionID string, messageCount int) (ResumeHistory, error) {
	if messageCount < 512 || runtime.GOMAXPROCS(0) < 4 {
		recoveries, err := LoadOpenRecoveryCheckpoints(db, sessionID)
		if err != nil {
			return ResumeHistory{}, err
		}
		verify := slices.ContainsFunc(recoveries, func(checkpoint RecoveryCheckpoint) bool { return checkpoint.ContextOwnerID == sessionID })
		read := TranscriptMessages
		var identities MessageIdentities
		if verify {
			read = TranscriptColumns
			identities, err = LoadMessageIdentities(db, sessionID, sessionID)
			if err != nil {
				return ResumeHistory{}, err
			}
		}
		rows, err := LoadTranscript(db, sessionID, read)
		return ResumeHistory{Transcript: rows, Recoveries: recoveries, Identities: identities, Verify: verify}, err
	}
	return readResumeHistoryParallel(ctx, db, path, sessionID)
}

func readResumeHistoryParallel(ctx context.Context, db *sql.DB, path, sessionID string) (ResumeHistory, error) {
	fence, err := db.Conn(ctx)
	if err != nil {
		return ResumeHistory{}, err
	}
	defer fence.Close()
	if _, err := fence.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return ResumeHistory{}, err
	}
	defer func() { _, _ = fence.ExecContext(context.Background(), `ROLLBACK`) }()
	var history ResumeHistory
	err = fence.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_recoveries
		WHERE session_id=? AND context_owner_id=? AND state NOT IN (?,?,?,?))`,
		sessionID, sessionID, settledRecoveryStates[0], settledRecoveryStates[1], settledRecoveryStates[2], settledRecoveryStates[3]).Scan(&history.Verify)
	if err != nil {
		return ResumeHistory{}, err
	}
	read := TranscriptMessages
	connections := 2
	if history.Verify {
		read = TranscriptColumns
		connections++
	}
	reader, err := OpenReader(path, connections)
	if err != nil {
		return ResumeHistory{}, err
	}
	defer reader.Close()
	var transcriptErr, recoveryErr, identityErr error
	var wg sync.WaitGroup
	wg.Go(func() { history.Transcript, transcriptErr = LoadTranscript(reader, sessionID, read) })
	wg.Go(func() { history.Recoveries, recoveryErr = loadOpenRecoveryCheckpoints(reader, db, sessionID) })
	if history.Verify {
		wg.Go(func() { history.Identities, identityErr = LoadMessageIdentities(reader, sessionID, sessionID) })
	}
	wg.Wait()
	return history, errors.Join(transcriptErr, recoveryErr, identityErr)
}
