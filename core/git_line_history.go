package core

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/workspace"
)

func gitLineHistoryServiceReply(request coreprotocol.Request, git *workspace.GitService, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	return serviceCall(request, func(ctx context.Context, in coreprotocol.GitLineHistoryRequest) (coreprotocol.GitLineHistoryResult, error) {
		if !canSelect {
			return coreprotocol.GitLineHistoryResult{}, errGitCheckoutAuthority
		}
		owner, err := git.RepositoryForPath(ctx, in.Query.Path)
		if err != nil {
			return coreprotocol.GitLineHistoryResult{}, err
		}
		if owner == "" || in.RepositoryRoot != owner {
			return coreprotocol.GitLineHistoryResult{}, errors.New("The file belongs to a different Git repository.")
		}
		service, err := resolveGitRepository(ctx, git, owner, canSelect)
		if err != nil {
			return coreprotocol.GitLineHistoryResult{}, err
		}
		history, err := service.LineHistory(ctx, in.Query)
		return coreprotocol.GitLineHistoryResult{History: history}, err
	})
}
