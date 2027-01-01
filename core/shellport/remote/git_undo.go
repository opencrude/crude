package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace/gitrepo"
)

var (
	_ shellport.GitUndo = gitService{}
)

func (g gitService) UndoActions(ctx context.Context, offset int, limit int) (gitrepo.UndoPage, error) {
	var out coreprotocol.GitUndoActionsResult
	err := g.w.callCancellable(ctx, coreprotocol.GitUndoActions, &coreprotocol.GitUndoActionsRequest{RepositoryRoot: g.root, Offset: offset, Limit: limit}, &out)
	return out.Page, err
}

func (g gitService) LostCommits(ctx context.Context, offset int, limit int, deep bool) (gitrepo.LogPage, error) {
	var out coreprotocol.GitLostCommitsResult
	err := g.w.callCancellable(ctx, coreprotocol.GitLostCommits, &coreprotocol.GitLostCommitsRequest{RepositoryRoot: g.root, Offset: offset, Limit: limit, Deep: deep}, &out)
	return out.Page, err
}

func (g gitService) PreviewUndo(ctx context.Context, action gitrepo.UndoAction, autoStash bool) (gitrepo.UndoPreview, error) {
	var out coreprotocol.GitPreviewUndoResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewUndo, &coreprotocol.GitPreviewUndoRequest{RepositoryRoot: g.root, Action: action, AutoStash: autoStash}, &out)
	return out.Plan, err
}

func (g gitService) ApplyUndo(ctx context.Context, action gitrepo.UndoAction, autoStash bool, token string) (gitrepo.UndoResult, error) {
	var out coreprotocol.GitApplyUndoResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitApplyUndo, &coreprotocol.GitApplyUndoRequest{RepositoryRoot: g.root, Action: action, AutoStash: autoStash, Token: token}, &out)
	return out.Outcome, err
}
