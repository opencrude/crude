package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitUndo reviews and restores a branch or checkout from its local history.
type GitUndo interface {
	UndoActions(ctx context.Context, offset int, limit int) (gitrepo.UndoPage, error)
	LostCommits(ctx context.Context, offset int, limit int, deep bool) (gitrepo.LogPage, error)
	PreviewUndo(ctx context.Context, action gitrepo.UndoAction, autoStash bool) (gitrepo.UndoPreview, error)
	ApplyUndo(ctx context.Context, action gitrepo.UndoAction, autoStash bool, token string) (gitrepo.UndoResult, error)
}
