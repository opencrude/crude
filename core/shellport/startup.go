package shellport

import (
	"context"

	"crude/core/coreprotocol"
	"crude/types/setting"
	"crude/workspace/pathbrowse"
)

// Startup is the pre-workspace navigation port. It owns no project resources.
type Startup interface {
	WorkspaceFolderCreator
	Inspect(context.Context, string) (coreprotocol.StartupSnapshot, error)
	Browse(context.Context, coreprotocol.StartupBrowseRequest) (coreprotocol.StartupBrowseResult, error)
	Catalog(context.Context, string, bool) (pathbrowse.Catalog, error)
	Save(context.Context, []setting.Edit) (setting.Onboarding, error)
}

// WorkspaceFolderCreator creates one new folder on the selected core host,
// independently of an attached project's file-operation boundary.
type WorkspaceFolderCreator interface {
	CreateWorkspaceFolder(context.Context, string, string) (string, error)
}
