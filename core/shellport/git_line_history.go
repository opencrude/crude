package shellport

import (
	"context"

	"crude/workspace"
)

// GitLineHistory reads exact editor line ranges from an owning Git service.
type GitLineHistory interface {
	LineHistory(context.Context, workspace.GitLineHistoryQuery) (workspace.GitLineHistoryPage, error)
}
