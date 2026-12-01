package core

import (
	"context"
	"crude/core/coreprotocol"
	"crude/workspace"
	"errors"
)

func gitShelfServiceReply(request coreprotocol.Request, ws *workspace.Workspace, git *workspace.GitService, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	if !canSelect {
		return func(context.Context) coreprotocol.Response {
			return fault(request, "ownership_blocked", "Use the Git repositories menu to select a repository first.")
		}, true
	}
	store, documents := ws.LocalHistory, ws.LiveDocuments
	resolve := func(ctx context.Context, root string) (*workspace.GitService, error) {
		if root == "" {
			return nil, errors.New("Select a Git repository first.")
		}
		if store == nil || documents == nil {
			return nil, errors.New("Shelves need Local History. Check Workspace settings.")
		}
		return resolveGitRepository(ctx, git, root, true)
	}
	switch request.Method {
	case coreprotocol.GitPreviewShelf:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitPreviewShelfRequest) (coreprotocol.GitPreviewShelfResult, error) {
			git, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewShelfResult{}, err
			}
			result, err := workspace.PreviewGitShelfAt(ctx, git, store, in.Paths)
			return coreprotocol.GitPreviewShelfResult{Preview: result}, err
		})
	case coreprotocol.GitCreateShelf:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCreateShelfRequest) (coreprotocol.GitCreateShelfResult, error) {
			git, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCreateShelfResult{}, err
			}
			id, err := workspace.CreateGitShelfAt(ctx, git, store, documents, in.Name, in.Preview)
			return coreprotocol.GitCreateShelfResult{ID: id}, err
		})
	case coreprotocol.GitListShelves:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitListShelvesRequest) (coreprotocol.GitListShelvesResult, error) {
			git, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitListShelvesResult{}, err
			}
			shelves, err := workspace.ListGitShelvesAt(ctx, git, store)
			return coreprotocol.GitListShelvesResult{Shelves: shelves}, err
		})
	case coreprotocol.GitPreviewUnshelf:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitPreviewUnshelfRequest) (coreprotocol.GitPreviewShelfResult, error) {
			git, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewShelfResult{}, err
			}
			view, err := workspace.PreviewGitUnshelfAt(ctx, git, store, in.ID)
			return coreprotocol.GitPreviewShelfResult{Preview: view}, err
		})
	case coreprotocol.GitRestoreShelf:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRestoreShelfRequest) (coreprotocol.GitRestoreShelfResult, error) {
			git, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitRestoreShelfResult{}, err
			}
			id, err := workspace.RestoreGitShelfAt(ctx, git, store, documents, in.Preview)
			return coreprotocol.GitRestoreShelfResult{SafetyID: id}, err
		})
	default:
		return nil, false
	}
}
