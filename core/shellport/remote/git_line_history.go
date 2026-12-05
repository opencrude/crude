package remote

import (
	"context"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.GitLineHistory = gitService{}

func (g gitService) LineHistory(ctx context.Context, query gitrepo.LineHistoryQuery) (gitrepo.LineHistoryPage, error) {
	var result coreprotocol.GitLineHistoryResult
	err := g.w.callCancellable(ctx, coreprotocol.GitLineHistory, &coreprotocol.GitLineHistoryRequest{
		RepositoryRoot: g.root, Query: query,
	}, &result)
	return result.History, err
}
