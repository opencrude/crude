package shellport

import (
	"context"

	"crude/core/coreprotocol"
)

// Updates is the attached core's updater. A workspace without it has no
// updater, such as a core that was not installed by the Crude installer.
type Updates interface {
	// UpdateStatus reads the replicated status without I/O. ok is false
	// before the core published one.
	UpdateStatus() (status coreprotocol.UpdateStatus, ok bool)
	// UpdateAction runs one coreprotocol update method. It does I/O.
	UpdateAction(ctx context.Context, method string) (coreprotocol.UpdateStatus, error)
}
