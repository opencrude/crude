package localhistory

import (
	"errors"

	"crude/types/usertext"
	"crude/workspace/fileio"
)

// ErrDisabled means optional history capture is off for this workspace.
var ErrDisabled = errors.New("local history disabled")

// ErrBackupUnavailable reports a change refused because its backup is unavailable.
const ErrBackupUnavailable = usertext.InputError("Local History could not save a backup.")

// AgentMutation is a successful, direct filesystem mutation reported by an
// agent. Local History verifies these targets against immutable snapshots before
// allowing restore; the report alone is never restore authority.
type AgentMutation struct {
	SessionID string
	MessageID string
	AgentID   string
	RunID     string
	Receipt   fileio.MutationReceipt
	Committed *bool
}

// ErrRecorded means Continue reuses an existing immutable message scope
// instead of capturing a second before-image under the same human input ID.
var ErrRecorded = errors.New("local history message already recorded")
