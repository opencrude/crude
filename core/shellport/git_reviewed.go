package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitBranchRebase moves the checked-out branch onto another commit, with merges or only a part of it.
type GitBranchRebase interface {
	PreviewBranchRebase(ctx context.Context, rebase gitrepo.BranchRebase) (gitrepo.BranchRebasePreview, error)
	ApplyBranchRebase(ctx context.Context, rebase gitrepo.BranchRebase, token string) (gitrepo.SyncResult, error)
}

// GitBlameOptions reads the blame of an open file with the choices of its
// column.
type GitBlameOptions interface {
	AnnotateFileWithOptions(ctx context.Context, absPath, content string, options gitrepo.BlameOptions) (gitrepo.FileAnnotation, error)
}

// GitWorktreeCreation reviews a new worktree with the ignored files that come
// along, and makes it.
type GitWorktreeCreation interface {
	PreviewWorktree(ctx context.Context, branch, path string, setup []string) (gitrepo.WorktreeIncludePreview, error)
	CreateWorktreeReviewed(ctx context.Context, branch, path, token string, setup []string) (gitrepo.Worktree, error)
}

// GitCommitExtract takes changes out of a commit of the checked-out branch.
type GitCommitExtract interface {
	PreviewCommitExtract(ctx context.Context, extract gitrepo.CommitExtract) (gitrepo.ExtractPreview, error)
	ApplyCommitExtract(ctx context.Context, extract gitrepo.CommitExtract, token string) (gitrepo.ExtractResult, error)
}

// GitTagRecovery lists the tags of a server, and deletes tags so that they can come back.
type GitTagRecovery interface {
	RemoteTags(ctx context.Context, remote string) ([]gitrepo.Tag, error)
	DeleteLocalTagReviewed(ctx context.Context, tag gitrepo.Tag) (gitrepo.DeletedTag, error)
	DeleteRemoteTagRecoverable(ctx context.Context, review gitrepo.RemoteTagDeletion) (gitrepo.DeletedTag, error)
	RestoreDeletedTag(ctx context.Context, deleted gitrepo.DeletedTag) error
}

// GitRevisionTree lists the files of the project at a commit.
type GitRevisionTree interface {
	ListRevisionDirectory(ctx context.Context, directory gitrepo.RevisionDirectory) (gitrepo.RevisionPage, error)
}

// GitSigning reads and changes how the repository signs its commits and tags.
type GitSigning interface {
	ReadSigningSettings(ctx context.Context) (gitrepo.SigningSettings, error)
	ApplySigningSettings(ctx context.Context, token string, edits []gitrepo.SigningEdit) error
}

// GitSubmodules keeps submodules at the commit that their parent names.
type GitSubmodules interface {
	PreviewSubmoduleUpdate(ctx context.Context) (gitrepo.SubmodulePlan, error)
	ApplySubmoduleUpdate(ctx context.Context, plan gitrepo.SubmodulePlan) (gitrepo.SubmodulePlan, error)
}
