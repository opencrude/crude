package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace"
)

var _ shellport.GitLineHistory = gitService{}

func (g gitService) LineHistory(ctx context.Context, query workspace.GitLineHistoryQuery) (workspace.GitLineHistoryPage, error) {
	var result coreprotocol.GitLineHistoryResult
	err := g.w.callCancellable(ctx, coreprotocol.GitLineHistory, &coreprotocol.GitLineHistoryRequest{
		RepositoryRoot: g.root, Query: query,
	}, &result)
	return result.History, err
}
