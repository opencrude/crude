package shellport

import (
	"context"
	"time"

	"crude/workspace/docsave"
)

// DocumentService is the editor autosave scheduler and disk-commit authority.
type DocumentService interface {
	AcceptDue(msg docsave.Due) bool
	Cancel(bufferID string)
	Save(ctx context.Context, request docsave.Request) docsave.Result
	Schedule(bufferID, path string, revision uint64, delay time.Duration)
}
