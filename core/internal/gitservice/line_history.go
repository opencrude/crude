package gitservice

import (
	"context"
	"errors"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
)

func prepareLineHistory(request coreprotocol.Request, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	return Bind(request, func(ctx context.Context, in coreprotocol.GitLineHistoryRequest) (coreprotocol.GitLineHistoryResult, error) {
		if !canSelect {
			return coreprotocol.GitLineHistoryResult{}, ErrCheckoutAuthority
		}
		owner, err := git.RepositoryForPath(ctx, in.Query.Path)
		if err != nil {
			return coreprotocol.GitLineHistoryResult{}, err
		}
		if owner == "" || in.RepositoryRoot != owner {
			return coreprotocol.GitLineHistoryResult{}, errors.New("the file belongs to a different Git repository")
		}
		service, err := ResolveRepository(ctx, git, owner, canSelect)
		if err != nil {
			return coreprotocol.GitLineHistoryResult{}, err
		}
		history, err := service.LineHistory(ctx, in.Query)
		return coreprotocol.GitLineHistoryResult{History: history}, err
	})
}
