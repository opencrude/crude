package coreprotocol

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"crude/workspace/docsave"
)

// DocumentSnapshotSave commits a client's immutable buffer snapshot with exact
// disk preconditions. DocumentSave instead saves a core-owned live document.
const DocumentSnapshotSave = "document.snapshot_save"

type DocumentSnapshotSaveRequest struct {
	Request docsave.Request `json:"request"`
}

// DocumentSnapshotSaveResult preserves domain failures in the result rather
// than a transport fault, including successful replacement with durability errors.
type DocumentSnapshotSaveResult struct {
	Request   docsave.Request   `json:"request"`
	DiskHash  [sha256.Size]byte `json:"disk_hash"`
	Unchanged bool              `json:"unchanged"`
	Committed bool              `json:"committed"`
	Conflict  bool              `json:"conflict"`
	Error     string            `json:"error,omitempty"`
}

// NewDocumentSnapshotSaveResult encodes a disk commit outcome for the shell.
func NewDocumentSnapshotSaveResult(result docsave.Result) DocumentSnapshotSaveResult {
	out := DocumentSnapshotSaveResult{Request: result.Request, DiskHash: result.DiskHash,
		Unchanged: result.Unchanged, Committed: result.Committed, Conflict: errors.Is(result.Err, docsave.ErrConflict)}
	if result.Err != nil {
		out.Error = result.Err.Error()
	}
	return out
}

// DocumentResult restores the disk outcome and the typed conflict signal.
func (result DocumentSnapshotSaveResult) DocumentResult() docsave.Result {
	out := docsave.Result{Request: result.Request, DiskHash: result.DiskHash,
		Unchanged: result.Unchanged, Committed: result.Committed}
	if result.Conflict {
		out.Err = fmt.Errorf("%s: %w", result.Error, docsave.ErrConflict)
	} else if result.Error != "" {
		out.Err = errors.New(result.Error)
	}
	return out
}
