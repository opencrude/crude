package viewmodel

import (
	"context"

	captypes "crude/types/capability"
)

// capabilitiesFeature is the shell state of Skills and MCP capabilities: the
// picker, running operations and the latest snapshot.
type capabilitiesFeature struct {
	operations       map[uint64]capabilityOperation
	picker           *capabilityPickerOwner
	snapshotCancel   context.CancelFunc
	snapshotSequence uint64
	snapshot         captypes.Snapshot
	activity         toolActivity
	revealSequence   uint64
}
