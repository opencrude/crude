package coreclient

import (
	"context"
	"errors"

	"crude/agent/memory"
	"crude/core/coreprotocol"
	"crude/workspace"
)

// GitService is a remote facade; it owns no repository or runtime state.
type GitService struct {
	client         *Client
	workspaceID    string
	repositoryRoot string
}

// NewGitService returns a facade for the workspace default repository.
func NewGitService(client *Client, id string) *GitService {
	return &GitService{client: client, workspaceID: id}
}

// Repository returns a facade pinned to one worktree on the core host.
// The core validates the root when it executes each request.
func (s *GitService) Repository(root string) *GitService {
	scoped := *s
	scoped.repositoryRoot = root
	return &scoped
}

func (s *GitService) Snapshot(ctx context.Context) (workspace.GitSnapshot, error) {
	return s.RepositorySnapshot(ctx, s.repositoryRoot)
}

// Repositories lists worktrees on the connected core's filesystem.
func (s *GitService) Repositories(ctx context.Context) ([]string, error) {
	var out coreprotocol.GitRepositoriesResult
	err := s.client.CallCancellable(ctx, s.workspaceID, coreprotocol.GitRepositories, coreprotocol.GitRepositoriesRequest{}, &out)
	return out.Roots, err
}

// RepositorySnapshot reads the selected worktree without changing the default.
func (s *GitService) RepositorySnapshot(ctx context.Context, root string) (workspace.GitSnapshot, error) {
	var out coreprotocol.GitSnapshotResult
	err := s.client.CallCancellable(ctx, s.workspaceID, coreprotocol.GitSnapshot, coreprotocol.GitSnapshotRequest{RepositoryRoot: root}, &out)
	return out.Snapshot, err
}

func (s *GitService) Compare(ctx context.Context, change workspace.GitChange) (workspace.GitComparison, error) {
	var out coreprotocol.GitCompareResult
	err := s.client.CallCancellable(ctx, s.workspaceID, coreprotocol.GitCompare, &coreprotocol.GitCompareRequest{RepositoryRoot: s.repositoryRoot, Change: change}, &out)
	return out.Comparison, err
}

func (s *GitService) CompareChanges(ctx context.Context, changes []workspace.GitChange) ([]workspace.GitChangeComparison, error) {
	var out coreprotocol.GitCompareChangesResult
	err := s.client.CallCancellable(ctx, s.workspaceID, coreprotocol.GitCompareChanges, &coreprotocol.GitCompareChangesRequest{RepositoryRoot: s.repositoryRoot, Changes: changes}, &out)
	items := make([]workspace.GitChangeComparison, len(out.Comparisons))
	for i, item := range out.Comparisons {
		items[i] = workspace.GitChangeComparison{Change: item.Change, Comparison: item.Comparison}
		if item.Error != nil {
			items[i].Err = item.Error
		}
	}
	return items, err
}

func (s *GitService) AnnotateFile(ctx context.Context, path string, content string) (workspace.GitFileAnnotation, error) {
	var out coreprotocol.GitAnnotateFileResult
	err := s.client.CallCancellable(ctx, s.workspaceID, coreprotocol.GitAnnotateFile, coreprotocol.GitAnnotateFileRequest{RepositoryRoot: s.repositoryRoot, Path: path, Content: content}, &out)
	return out.Annotation, err
}

func (s *GitService) StageReviewed(ctx context.Context, comparison workspace.GitComparison) error {
	var out coreprotocol.GitStageReviewedResult
	err := s.client.Call(ctx, s.workspaceID, coreprotocol.GitStageReviewed, &coreprotocol.GitStageReviewedRequest{RepositoryRoot: s.repositoryRoot, Comparison: comparison}, &out)
	return err
}

func (s *GitService) UnstageReviewed(ctx context.Context, comparison workspace.GitComparison) error {
	var out coreprotocol.GitUnstageReviewedResult
	err := s.client.Call(ctx, s.workspaceID, coreprotocol.GitUnstageReviewed, &coreprotocol.GitUnstageReviewedRequest{RepositoryRoot: s.repositoryRoot, Comparison: comparison}, &out)
	return err
}

func (s *GitService) StageHunk(ctx context.Context, comparison workspace.GitComparison, hunk workspace.GitHunkRange) error {
	var out coreprotocol.GitStageHunkResult
	err := s.client.Call(ctx, s.workspaceID, coreprotocol.GitStageHunk, &coreprotocol.GitStageHunkRequest{RepositoryRoot: s.repositoryRoot, Comparison: comparison, Hunk: hunk}, &out)
	return err
}

func (s *GitService) UnstageHunk(ctx context.Context, comparison workspace.GitComparison, hunk workspace.GitHunkRange) error {
	var out coreprotocol.GitUnstageHunkResult
	err := s.client.Call(ctx, s.workspaceID, coreprotocol.GitUnstageHunk, &coreprotocol.GitUnstageHunkRequest{RepositoryRoot: s.repositoryRoot, Comparison: comparison, Hunk: hunk}, &out)
	return err
}

func (s *GitService) CommitStaged(ctx context.Context, expected []string, message string) error {
	var out coreprotocol.GitCommitStagedResult
	err := s.client.Call(ctx, s.workspaceID, coreprotocol.GitCommitStaged, &coreprotocol.GitCommitStagedRequest{RepositoryRoot: s.repositoryRoot, Expected: expected, Message: message}, &out)
	return err
}

func (s *GitService) InspectCommit(ctx context.Context, hash string) (workspace.GitCommitEvidence, error) {
	var out coreprotocol.GitInspectCommitResult
	err := s.client.CallCancellable(ctx, s.workspaceID, coreprotocol.GitInspectCommit, coreprotocol.GitInspectCommitRequest{RepositoryRoot: s.repositoryRoot, Hash: hash}, &out)
	return out.Evidence, err
}

// runSync is for operations with an explicit Stop. Stopping the client wait
// alone would leave Git (and its hooks) running in the core. A late Stop must
// not turn a known successful push or a hook refusal into a cancellation.
func (s *GitService) runSync(ctx context.Context, method string, input coreprotocol.Value) (workspace.GitSyncResult, error) {
	var out coreprotocol.GitRemoteResult
	err := s.client.callJoinedJob(ctx, s.workspaceID, method, input, &out, cancelledCallCleanupTimeout, nil)
	var fault *coreprotocol.Fault
	var uncertain *UncertainError
	if errors.As(err, &fault) && fault.Code == "cancelled" && !errors.As(err, &uncertain) {
		return out.Sync, context.Canceled
	}
	return out.Sync, err
}

func (s *GitService) Fetch(ctx context.Context) error {
	_, err := s.runSync(ctx, coreprotocol.GitFetch, coreprotocol.GitRemoteRequest{RepositoryRoot: s.repositoryRoot})
	return err
}

// FetchFullHistory fetches missing ancestors of this shallow worktree.
func (s *GitService) FetchFullHistory(ctx context.Context) error {
	_, err := s.runSync(ctx, coreprotocol.GitFetch, coreprotocol.GitRemoteRequest{RepositoryRoot: s.repositoryRoot, FullHistory: true})
	return err
}

func (s *GitService) Pull(ctx context.Context) (workspace.GitSyncResult, error) {
	return s.runSync(ctx, coreprotocol.GitPull, coreprotocol.GitRemoteRequest{RepositoryRoot: s.repositoryRoot})
}

func (s *GitService) Push(ctx context.Context) error {
	_, err := s.runSync(ctx, coreprotocol.GitPush, coreprotocol.GitRemoteRequest{RepositoryRoot: s.repositoryRoot})
	return err
}

func (s *GitService) AbortOperation(ctx context.Context) error {
	return s.client.Call(ctx, s.workspaceID, coreprotocol.GitAbortOperation, coreprotocol.GitRemoteRequest{RepositoryRoot: s.repositoryRoot}, &coreprotocol.GitRemoteResult{})
}

func (s *GitService) ContinueOperation(ctx context.Context) error {
	return s.client.Call(ctx, s.workspaceID, coreprotocol.GitContinueOperation, coreprotocol.GitRemoteRequest{RepositoryRoot: s.repositoryRoot}, &coreprotocol.GitRemoteResult{})
}

func (s *GitService) Merge(ctx context.Context, ref string) (workspace.GitSyncResult, error) {
	return s.MergeWithStrategy(ctx, ref, "")
}

// MergeWithStrategy carries an explicit strategy through the joined Git job.
func (s *GitService) MergeWithStrategy(ctx context.Context, ref string, strategy workspace.GitPullStrategy) (workspace.GitSyncResult, error) {
	return s.runSync(ctx, coreprotocol.GitMerge, &coreprotocol.GitMergeRequest{RepositoryRoot: s.repositoryRoot, Ref: ref, Strategy: strategy})
}

func (s *GitService) ConflictFile(ctx context.Context, path string) (workspace.GitConflictFile, error) {
	var out coreprotocol.GitConflictFileResult
	err := s.client.CallCancellable(ctx, s.workspaceID, coreprotocol.GitConflictFile, coreprotocol.GitConflictFileRequest{RepositoryRoot: s.repositoryRoot, Path: path}, &out)
	return out.File, err
}

func (s *GitService) Checkout(ctx context.Context, branch string) error {
	var out coreprotocol.GitCheckoutResult
	err := s.client.Call(ctx, s.workspaceID, coreprotocol.GitCheckout, &coreprotocol.GitCheckoutRequest{RepositoryRoot: s.repositoryRoot, Branch: branch}, &out)
	return err
}

func (v *WorkspaceView) PreviewGitDiscard(ctx context.Context, change workspace.GitChange) (workspace.GitDiscardPreview, error) {
	return NewGitService(v.Client, v.ID).PreviewGitDiscard(ctx, change)
}

// PreviewGitDiscard uses the facade's worktree and the core's Local History owner.
func (s *GitService) PreviewGitDiscard(ctx context.Context, change workspace.GitChange) (workspace.GitDiscardPreview, error) {
	var out coreprotocol.PreviewGitDiscardResult
	err := s.client.CallCancellable(ctx, s.workspaceID, coreprotocol.PreviewGitDiscard, &coreprotocol.PreviewGitDiscardRequest{RepositoryRoot: s.repositoryRoot, Change: change}, &out)
	return out.Preview, err
}

func (v *WorkspaceView) DiscardGitReviewed(ctx context.Context, preview workspace.GitDiscardPreview) (string, error) {
	return NewGitService(v.Client, v.ID).DiscardGitReviewed(ctx, preview)
}

// DiscardGitReviewed uses the facade's worktree and the core's Local History owner.
func (s *GitService) DiscardGitReviewed(ctx context.Context, preview workspace.GitDiscardPreview) (string, error) {
	var out coreprotocol.DiscardGitReviewedResult
	err := s.client.Call(ctx, s.workspaceID, coreprotocol.DiscardGitReviewed, &coreprotocol.DiscardGitReviewedRequest{RepositoryRoot: s.repositoryRoot, Preview: preview}, &out)
	return out.SafetyID, err
}

func (v *WorkspaceView) DiscardGitHunk(ctx context.Context, comparison workspace.GitComparison, hunk workspace.GitHunkRange) (string, error) {
	return NewGitService(v.Client, v.ID).DiscardGitHunk(ctx, comparison, hunk)
}

// DiscardGitHunk uses the facade's worktree and the core's Local History owner.
func (s *GitService) DiscardGitHunk(ctx context.Context, comparison workspace.GitComparison, hunk workspace.GitHunkRange) (string, error) {
	var out coreprotocol.DiscardGitHunkResult
	err := s.client.Call(ctx, s.workspaceID, coreprotocol.DiscardGitHunk, &coreprotocol.DiscardGitHunkRequest{RepositoryRoot: s.repositoryRoot, Comparison: comparison, Hunk: hunk}, &out)
	return out.SafetyID, err
}

func (v *WorkspaceView) ResolveGitConflict(ctx context.Context, path, fingerprint string, choices []workspace.GitConflictChoice) (string, error) {
	return NewGitService(v.Client, v.ID).ResolveGitConflict(ctx, path, fingerprint, choices)
}

// ResolveGitConflict uses the facade's worktree and the core's Local History owner.
func (s *GitService) ResolveGitConflict(ctx context.Context, path, fingerprint string, choices []workspace.GitConflictChoice) (string, error) {
	var out coreprotocol.ResolveGitConflictResult
	err := s.client.Call(ctx, s.workspaceID, coreprotocol.ResolveGitConflict, &coreprotocol.ResolveGitConflictRequest{RepositoryRoot: s.repositoryRoot, Path: path, Fingerprint: fingerprint, Choices: choices}, &out)
	return out.SafetyID, err
}

func (v *WorkspaceView) SearchMemories(ctx context.Context, query memory.ListQuery) ([]memory.ScoredRecord, error) {
	var out coreprotocol.SearchMemoriesResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.SearchMemories, &coreprotocol.SearchMemoriesRequest{Query: query}, &out)
	return out.Records, err
}

func (v *WorkspaceView) SearchMemoryEpisodes(ctx context.Context, query string, limit int) ([]memory.Episode, error) {
	var out coreprotocol.SearchMemoryEpisodesResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.SearchMemoryEpisodes, coreprotocol.SearchMemoryEpisodesRequest{Query: query, Limit: limit}, &out)
	return out.Episodes, err
}

func (v *WorkspaceView) InspectMemory(ctx context.Context, iD string) (workspace.MemoryDetail, error) {
	var out coreprotocol.InspectMemoryResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.InspectMemory, coreprotocol.InspectMemoryRequest{ID: iD}, &out)
	return out.Detail, err
}

func (v *WorkspaceView) PinMemory(ctx context.Context, iD string, expectedRevision int64, pinned bool) error {
	var out coreprotocol.PinMemoryResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.PinMemory, coreprotocol.PinMemoryRequest{ID: iD, ExpectedRevision: expectedRevision, Pinned: pinned}, &out)
	return err
}

func (v *WorkspaceView) DeleteMemory(ctx context.Context, iD string, expectedRevision int64) error {
	var out coreprotocol.DeleteMemoryResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.DeleteMemory, coreprotocol.DeleteMemoryRequest{ID: iD, ExpectedRevision: expectedRevision}, &out)
	return err
}

func (v *WorkspaceView) DeleteMemoryEpisode(ctx context.Context, iD string) error {
	var out coreprotocol.DeleteMemoryEpisodeResult
	return v.Client.Call(ctx, v.ID, coreprotocol.DeleteMemoryEpisode, coreprotocol.DeleteMemoryEpisodeRequest{ID: iD}, &out)
}

func (v *WorkspaceView) CorrectMemory(ctx context.Context, replacement memory.Record) (memory.Record, error) {
	var out coreprotocol.CorrectMemoryResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.CorrectMemory, &coreprotocol.CorrectMemoryRequest{Replacement: replacement}, &out)
	return out.Record, err
}

func (v *WorkspaceView) BoardSnapshot(ctx context.Context, query string, thread string, since int64, snapshot int64) (workspace.BoardSnapshot, error) {
	var out coreprotocol.BoardSnapshotResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.BoardSnapshot, &coreprotocol.BoardSnapshotRequest{Query: query, Thread: thread, Since: since, Snapshot: snapshot}, &out)
	return out.Snapshot, err
}

func (v *WorkspaceView) MarkBoardRead(ctx context.Context, through int64) error {
	var out coreprotocol.MarkBoardReadResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.MarkBoardRead, coreprotocol.MarkBoardReadRequest{Through: through}, &out)
	return err
}
