package shellport

import (
	"context"

	"crude/workspace/projectstore"

	"crude/core/coreprotocol"
)

// SavedWorkspaceManagement is host-owned filesystem and lifetime work. Every
// call runs off Update; connected shells always delegate to their selected core.
type SavedWorkspaceManagement interface {
	PreviewWorkspaceDeletion(context.Context, string, string) (projectstore.Deletion, error)
	DeleteSavedWorkspace(context.Context, projectstore.Deletion) (projectstore.Deleted, error)
	RestoreDeletedWorkspace(context.Context, projectstore.Deleted) error
}

// SavedWorkspaceDeletionReceipts observes a lost acknowledgement without
// replaying deletion or Undo, including after the port reconnects.
type SavedWorkspaceDeletionReceipts interface {
	WorkspaceDeletionReceipt(context.Context, string) (coreprotocol.Receipt, error)
}

func (l *local) PreviewWorkspaceDeletion(ctx context.Context, id, projectDir string) (projectstore.Deletion, error) {
	return projectstore.PreviewDeletion(ctx, id, projectDir, l.ws.RootPath)
}

func (l *local) DeleteSavedWorkspace(ctx context.Context, plan projectstore.Deletion) (projectstore.Deleted, error) {
	return projectstore.Delete(ctx, plan)
}

func (l *local) RestoreDeletedWorkspace(ctx context.Context, deleted projectstore.Deleted) error {
	return projectstore.Restore(ctx, deleted)
}
