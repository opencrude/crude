package shellport

import (
	"context"
	"errors"

	"crude/workspace"
)

// ErrBoardPending means the attachment is waiting for its first Board publication.
var ErrBoardPending = errors.New("waiting for the Board")

// Collaboration is the agent board surface.
type Collaboration interface {
	BoardSnapshot(ctx context.Context, query, thread string, since, snapshot int64) (workspace.BoardSnapshot, error)
	MarkBoardRead(ctx context.Context, through int64) error
}
