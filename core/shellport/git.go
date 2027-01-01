package shellport

import (
	"context"

	"crude/workspace"
	"crude/workspace/gitrepo"
)

// GitHelp explains selected changes without running an agent or editing files.
type GitHelp interface {
	ReviewGit(context.Context, string, workspace.GitHelpRequest) (workspace.GitHelpResult, error)
}

// GitRepositories exposes exact worktree selection without changing the
// workspace's default source-control service.
type GitRepositories interface {
	Repositories(context.Context) ([]string, error)
	ResolveGitRepository(root string) (GitService, error)
}

// GitRepositoryCatalog provides the worktree identities for the Git panel.
type GitRepositoryCatalog interface {
	RepositorySummaries(context.Context) ([]gitrepo.RepositorySummary, error)
}

// GitBranchCatalog reads branch names independently of detailed checkout reviews.
type GitBranchCatalog interface {
	CommonLocalBranches(context.Context, []string) ([]string, error)
}

// GitRepositoryCreator initializes or clones a worktree on the workspace host.
type GitRepositoryCreator interface {
	CreateGitRepository(context.Context, gitrepo.Setup) (string, error)
}

// GitFullHistory downloads missing ancestors of a shallow checkout.
type GitFullHistory interface {
	FetchFullHistory(context.Context) error
}

// GitReviewedSwitch switches exact branch tips and preserves reviewed local edits.
type GitReviewedSwitch interface {
	ReviewSwitchChanges(context.Context, []gitrepo.Change) (string, error)
	SwitchReviewed(context.Context, gitrepo.BranchSwitch) (string, error)
	RestoreSwitchChanges(context.Context, gitrepo.BranchSwitch, string) error
}

// GitReviewedCommit checks the staged content and HEAD before committing.
type GitReviewedCommit interface {
	CommitMessageSeed(context.Context) (string, error)
	ReviewCommit(context.Context) (gitrepo.CommitReview, error)
	CommitReviewed(ctx context.Context, expected []string, message, fingerprint string, options gitrepo.CommitOptions) error
}

// GitRepositorySafety applies the existing recovery and drafting contracts to
// an explicit worktree without changing the workspace default.
type GitRepositorySafety interface {
	PreviewGitDiscardAt(context.Context, string, gitrepo.Change) (gitrepo.DiscardPreview, error)
	DiscardGitReviewedAt(context.Context, string, gitrepo.DiscardPreview) (string, error)
	DiscardGitHunkAt(context.Context, string, gitrepo.Comparison, gitrepo.HunkRange) (string, error)
	ResolveGitConflictAt(context.Context, string, string, string, []gitrepo.ConflictChoice) (string, error)
	PrepareCommitMessageWriterAt(string) (CommitMessageWriter, error)
}

// SourceControl is the Git surface of a workspace.
type SourceControl interface {
	// Git is the source-control service for the workspace root; nil until EnsureGit.
	Git() GitService
	// EnsureGit creates the source-control service on first use.
	EnsureGit() GitService
	PreviewGitDiscard(ctx context.Context, change gitrepo.Change) (gitrepo.DiscardPreview, error)
	DiscardGitReviewed(ctx context.Context, preview gitrepo.DiscardPreview) (string, error)
	// DiscardGitHunk reverts one hunk of a tracked working-tree file on disk after
	// capturing a mandatory Local History snapshot. Any newer change aborts.
	DiscardGitHunk(ctx context.Context, comparison gitrepo.Comparison, hunk gitrepo.HunkRange) (string, error)
	// ResolveGitConflict writes one choice per conflict region of a conflicted
	// file after a mandatory Local History snapshot, then marks it resolved.
	// A file that changed since fingerprint was read is left alone.
	ResolveGitConflict(ctx context.Context, path, fingerprint string, choices []gitrepo.ConflictChoice) (string, error)
	// PrepareCommitMessageWriter captures a writer without performing I/O. A
	// connected writer resolves the core-owned Errand configuration in Write.
	PrepareCommitMessageWriter() (CommitMessageWriter, error)
}

// CommitMessageWriter performs repository reads and model generation off the
// shell's owner thread. Its implementation never transfers a runtime handle.
type CommitMessageWriter interface {
	Write(ctx context.Context, stage []string, emit func(string)) (string, error)
}

// GitService owns source-control reads and mutations.
type GitService interface {
	// LFS delegates setup, literal filename tracking and current-file downloads
	// to Git LFS installed beside Git. Setup is repository-local.
	LFS(ctx context.Context, operation string, paths ...string) error
	// AnnotateFile reads blame and HEAD-vs-content line edits for absPath.
	// content is the editor buffer (unsaved text included). Results are
	// presentation-neutral; the TUI owns gutter paint and hover.
	AnnotateFile(ctx context.Context, absPath, content string) (gitrepo.FileAnnotation, error)
	// Checkout switches to an existing local branch, or creates and switches to
	// a local tracking branch when given a remote-tracking name (origin/foo).
	// This is the go-git equivalent of `git switch <branch>`: passing "origin/x"
	// creates local "x" tracking "origin/x", while passing plain "x" switches to
	Checkout(ctx context.Context, branch string) error
	// CommitStaged commits the index with Git itself, so hooks, signing and
	// commit templates behave exactly as they do in a terminal. It fails closed
	// with ErrGitReviewStale when the staged path set differs from expected,
	// the set the user was shown; nothing is committed in that case.
	CommitStaged(ctx context.Context, expected []string, message string) error
	// CompareChanges reads repository state once and compares every requested
	// change against it, so a multi-file review is one consistent snapshot rather
	// than N independently timed reads.
	CompareChanges(ctx context.Context, changes []gitrepo.Change) ([]gitrepo.ChangeComparison, error)
	InspectCommit(ctx context.Context, hash string) (gitrepo.CommitEvidence, error)
	// Snapshot reads status, branch, and recent history without mutating the repo.
	Snapshot(ctx context.Context) (gitrepo.Snapshot, error)
	// Stage adds the provided repository-relative paths to the index.
	Stage(ctx context.Context, paths ...string) error
	// StageHunk records one hunk of a working-tree comparison in the index; the
	// rest of the file keeps its index bytes. Fails closed on any newer change.
	StageHunk(ctx context.Context, comparison gitrepo.Comparison, hunk gitrepo.HunkRange) error
	StageReviewed(ctx context.Context, comparison gitrepo.Comparison) error
	// Unstage restores the provided paths in the index while preserving working
	// tree edits. The reset fallback supports repositories without restore.
	Unstage(ctx context.Context, paths ...string) error
	// UnstageHunk restores one hunk of a staged comparison to its HEAD bytes in
	// the index; the working tree is untouched.
	UnstageHunk(ctx context.Context, comparison gitrepo.Comparison, hunk gitrepo.HunkRange) error
	UnstageReviewed(ctx context.Context, comparison gitrepo.Comparison) error
	// Fetch updates remote-tracking branches; Pull merges the upstream (never
	// rebases) and Merge merges a ref, both reporting conflicts as a result.
	// Push never forces and publishes a new branch to its only remote.
	Fetch(ctx context.Context) error
	Pull(ctx context.Context) (gitrepo.SyncResult, error)
	Merge(ctx context.Context, ref string) (gitrepo.SyncResult, error)
	Push(ctx context.Context) error
	// AbortOperation and ContinueOperation end the merge, rebase, cherry-pick
	// or revert waiting for conflict resolution.
	AbortOperation(ctx context.Context) error
	ContinueOperation(ctx context.Context) error
	// ConflictFile parses one conflicted working file for resolution.
	ConflictFile(ctx context.Context, path string) (gitrepo.ConflictFile, error)
}
