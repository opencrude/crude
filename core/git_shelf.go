package core

import (
	"context"
	"crude/types/usertext"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/internal/gitservice"
	"crude/core/internal/rpccall"
	"crude/workspace"
	"crude/workspace/gitrepo"
)

func gitShelfServiceReply(request coreprotocol.Request, ws *workspace.Workspace, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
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
			return nil, errors.New("shelves need Local History. Check Workspace settings")
		}
		return gitservice.ResolveRepository(ctx, git, root, true)
	}
	switch request.Method {
	case coreprotocol.GitPreviewShelf:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewShelfRequest) (coreprotocol.GitPreviewShelfResult, error) {
			git, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewShelfResult{}, err
			}
			result, err := gitrepo.PreviewShelf(ctx, git, store, in.Paths)
			return coreprotocol.GitPreviewShelfResult{Preview: result}, err
		})
	case coreprotocol.GitCreateShelf:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitCreateShelfRequest) (coreprotocol.GitCreateShelfResult, error) {
			git, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCreateShelfResult{}, err
			}
			id, err := gitrepo.CreateShelf(ctx, git, store, documents.HistoryMutationGuard(), in.Name, in.Preview)
			return coreprotocol.GitCreateShelfResult{ID: id}, err
		})
	case coreprotocol.GitListShelves:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitListShelvesRequest) (coreprotocol.GitListShelvesResult, error) {
			git, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitListShelvesResult{}, err
			}
			shelves, err := gitrepo.ListShelves(ctx, git, store)
			return coreprotocol.GitListShelvesResult{Shelves: shelves}, err
		})
	case coreprotocol.GitPreviewUnshelf:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewUnshelfRequest) (coreprotocol.GitPreviewShelfResult, error) {
			git, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewShelfResult{}, err
			}
			view, err := gitrepo.PreviewUnshelf(ctx, git, store, in.ID)
			return coreprotocol.GitPreviewShelfResult{Preview: view}, err
		})
	case coreprotocol.GitRestoreShelf:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitRestoreShelfRequest) (coreprotocol.GitRestoreShelfResult, error) {
			git, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitRestoreShelfResult{}, err
			}
			id, err := gitrepo.RestoreShelf(ctx, git, store, documents.HistoryMutationGuard(), in.Preview)
			return coreprotocol.GitRestoreShelfResult{SafetyID: id}, err
		})
	default:
		return nil, false
	}
}
