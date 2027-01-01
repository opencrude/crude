package core

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/internal/gitservice"
	"crude/core/internal/rpccall"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/gitrepo"
)

// gitRewriteServiceReply runs the Git actions that change files which a
// document can have open.
func gitRewriteServiceReply(request coreprotocol.Request, ws *workspace.Workspace, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	if !canSelect {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "ownership_blocked", usertext.InputError("Use the Git repositories menu to select a repository first."))
		}, true
	}
	store, documents := ws.LocalHistory, ws.LiveDocuments
	resolve := func(ctx context.Context, root string) (*gitrepo.Service, error) {
		if root == "" {
			return nil, errors.New("select a Git repository first")
		}
		if store == nil || documents == nil {
			return nil, errors.New("this needs Local History. Check Workspace settings")
		}
		return gitservice.ResolveRepository(ctx, git, root, true)
	}
	switch request.Method {
	case coreprotocol.GitApplyUndo:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitApplyUndoRequest) (coreprotocol.GitApplyUndoResult, error) {
			var result coreprotocol.GitApplyUndoResult
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return result, err
			}
			err = documents.WithHistoryMutation(ctx, []string{in.RepositoryRoot}, func() error {
				var e error
				result.Outcome, e = service.ApplyUndo(ctx, in.Action, in.AutoStash, in.Token)
				return e
			})
			return result, err
		})
	case coreprotocol.GitApplyCommitExtract:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitApplyCommitExtractRequest) (coreprotocol.GitApplyCommitExtractResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitApplyCommitExtractResult{}, err
			}
			value, err := service.ApplyCommitExtract(ctx, store, documents.HistoryMutationGuard(), in.Extract, in.Token)
			return coreprotocol.GitApplyCommitExtractResult{Extracted: value}, err
		})
	case coreprotocol.GitApplySubmoduleUpdate:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitApplySubmoduleUpdateRequest) (coreprotocol.GitApplySubmoduleUpdateResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitApplySubmoduleUpdateResult{}, err
			}
			value, err := service.ApplySubmoduleUpdate(ctx, documents.HistoryMutationGuard(), in.Plan)
			return coreprotocol.GitApplySubmoduleUpdateResult{Plan: value}, err
		})
	default:
		return nil, false
	}
}
