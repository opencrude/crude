package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitLineHistory reads exact editor line ranges from an owning Git service.
type GitLineHistory interface {
	LineHistory(context.Context, gitrepo.LineHistoryQuery) (gitrepo.LineHistoryPage, error)
}
