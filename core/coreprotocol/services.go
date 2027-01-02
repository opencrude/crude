// Typed, closed service contracts. No method names or executable callbacks are carried in payloads.

package coreprotocol

import (
	"crude/agent/memory"
	"crude/workspace"
	"crude/workspace/gitrepo"
)

// Workspace service methods bind each request to its owning core actor.
const (
	// GitRepositories lists the Git worktrees visible from the workspace.
	GitRepositories    = "git.repositories"
	GitSnapshot        = "git.snapshot"
	GitCompare         = "git.compare"
	GitCompareChanges  = "git.compare_changes"
	GitAnnotateFile    = "git.annotate_file"
	GitStageReviewed   = "git.stage_reviewed"
	GitUnstageReviewed = "git.unstage_reviewed"
	GitStageHunk       = "git.stage_hunk"
	GitUnstageHunk     = "git.unstage_hunk"
	GitCommitStaged    = "git.commit_staged"
	GitReviewCommit    = "git.review_commit"
	GitCommitReviewed  = "git.commit_reviewed"
	GitInspectCommit   = "git.inspect_commit"
	GitCheckout        = "git.checkout"
	// GitReviewSwitchChanges reads the preimage for a Smart Checkout.
	GitReviewSwitchChanges = "git.review_switch_changes"
	// GitRestoreSwitchChanges restores the saved edits after a branch switch.
	GitRestoreSwitchChanges = "git.restore_switch_changes"
	PreviewGitDiscard       = "git.discard_preview"
	DiscardGitReviewed      = "git.discard_reviewed"
	DiscardGitHunk          = "git.discard_hunk"
	GitFetch                = "git.fetch"
	GitLFS                  = "git.lfs"
	GitPull                 = "git.pull"
	GitPush                 = "git.push"
	GitMerge                = "git.merge"
	GitAbortOperation       = "git.abort_operation"
	GitContinueOperation    = "git.continue_operation"
	GitConflictFile         = "git.conflict_file"
	ResolveGitConflict      = "git.resolve_conflict"
	SearchMemories          = "memory.search"
	SearchMemoryEpisodes    = "memory.episodes"
	InspectMemory           = "memory.inspect"
	PinMemory               = "memory.pin"
	DeleteMemory            = "memory.delete"
	DeleteMemoryEpisode     = "memory.delete_episode"
	CorrectMemory           = "memory.correct"
	BoardSnapshot           = "board.snapshot"
	MarkBoardRead           = "board.mark_read"
)

// RemoteBound reports requests timed separately from local work because
// they wait for a model, a remote server or a remote access change, or because
// they read the files of other programs in the background, as long as it takes.
func RemoteBound(method string) bool {
	switch method {
	case RemoteAccessWatch:
		// The watch waits for a new revision or cancellation. Reads and
		// pairing actions are immediate requests and keep their thresholds.
		return true
	case HistoryRefresh, StartupHistoryRefresh, HistoryLatest, HistorySave:
		return true
	case AccountModels, AccountPlanUsage, AccountPlanReset, AccountRedeemSignIn, AccountAgentSessions:
		return true // the service of the account or the agent program answers
	case AgentCompact, GitExplain, GitCommitMessage, VoiceAnswer, VoiceModels, GitFetch, GitPull, GitPush, GitLFS, GitFetchRemote, GitPullRemote, GitPushReviewed, GitPushTagReviewed, GitPreviewRemoteTagDelete, GitDeleteRemoteTag:
		return true
	}
	return false
}

// GitChangeComparison serializes per-file failures explicitly, never as an error interface.
type GitChangeComparison struct {
	Change     gitrepo.Change     `json:"change"`
	Comparison gitrepo.Comparison `json:"comparison"`
	Error      *Fault             `json:"error,omitempty"`
}

// GitRepositoriesRequest asks the core to discover Git worktrees.
type GitRepositoriesRequest struct {
	IncludeSummary bool `json:"include_summary"`
}

// GitRepositoriesResult contains worktree roots on the core host.
type GitRepositoriesResult struct {
	Roots     []string                    `json:"roots"`
	Summaries []gitrepo.RepositorySummary `json:"summaries"`
}

// GitRepositoryForPath resolves the Git owner of a workspace file or directory.
const GitRepositoryForPath = "git.repository_for_path"

// GitRepositoryForPathRequest identifies the path on the core host.
type GitRepositoryForPathRequest struct {
	CheckLFS bool   `json:"check_lfs,omitempty"`
	Path     string `json:"path"`
}

// GitRepositoryForPathResult holds the exact owning worktree root.
type GitRepositoryForPathResult struct {
	Tracked bool   `json:"tracked,omitempty"`
	Root    string `json:"root"`
}

type GitSnapshotRequest struct {
	RepositoryRoot string `json:"repository,omitempty"`
}
type GitSnapshotResult struct {
	Snapshot gitrepo.Snapshot `json:"snapshot"`
}

type GitCompareRequest struct {
	RepositoryRoot string         `json:"repository,omitempty"`
	Change         gitrepo.Change `json:"change"`
}
type GitCompareResult struct {
	Comparison gitrepo.Comparison `json:"comparison"`
}

type GitCompareChangesRequest struct {
	RepositoryRoot string           `json:"repository,omitempty"`
	Changes        []gitrepo.Change `json:"changes"`
}
type GitCompareChangesResult struct {
	Comparisons []GitChangeComparison `json:"comparisons"`
}

type GitAnnotateFileRequest struct {
	// Options change whose line it is, not the text.
	Options        gitrepo.BlameOptions `json:"options,omitzero"`
	RepositoryRoot string               `json:"repository,omitempty"`
	Path           string               `json:"path"`
	Content        string               `json:"content"`
}
type GitAnnotateFileResult struct {
	Annotation gitrepo.FileAnnotation `json:"annotation"`
}

type GitStageReviewedRequest struct {
	RepositoryRoot string             `json:"repository,omitempty"`
	Comparison     gitrepo.Comparison `json:"comparison"`
}
type GitStageReviewedResult struct {
}

type GitUnstageReviewedRequest struct {
	RepositoryRoot string             `json:"repository,omitempty"`
	Comparison     gitrepo.Comparison `json:"comparison"`
}
type GitUnstageReviewedResult struct {
}

type GitStageHunkRequest struct {
	RepositoryRoot string             `json:"repository,omitempty"`
	Comparison     gitrepo.Comparison `json:"comparison"`
	Hunk           gitrepo.HunkRange  `json:"hunk"`
}
type GitStageHunkResult struct {
}

type GitUnstageHunkRequest struct {
	RepositoryRoot string             `json:"repository,omitempty"`
	Comparison     gitrepo.Comparison `json:"comparison"`
	Hunk           gitrepo.HunkRange  `json:"hunk"`
}
type GitUnstageHunkResult struct {
}

type GitCommitStagedRequest struct {
	RepositoryRoot string   `json:"repository,omitempty"`
	Expected       []string `json:"expected"`
	Message        string   `json:"message"`
}
type GitCommitStagedResult struct {
}

// GitReviewCommitRequest reads the exact staged content and HEAD.
type GitReviewCommitRequest struct {
	RepositoryRoot string `json:"repository,omitempty"`
}

// GitReviewCommitResult carries the commit preimage and staged changes.
type GitReviewCommitResult struct {
	Review gitrepo.CommitReview `json:"review"`
}

// GitCommitReviewedRequest requires the reviewed staged preimage.
type GitCommitReviewedRequest struct {
	RepositoryRoot string                `json:"repository,omitempty"`
	Expected       []string              `json:"expected"`
	Message        string                `json:"message"`
	Fingerprint    string                `json:"fingerprint"`
	Options        gitrepo.CommitOptions `json:"options"`
}

type GitInspectCommitRequest struct {
	RepositoryRoot string `json:"repository,omitempty"`
	Hash           string `json:"hash"`
}
type GitInspectCommitResult struct {
	Evidence gitrepo.CommitEvidence `json:"evidence"`
}

// GitRemoteRequest selects the worktree for a Git remote operation.
type GitRemoteRequest struct {
	RepositoryRoot string `json:"repository,omitempty"`
	FullHistory    bool   `json:"full_history,omitempty"`
}
type GitLFSRequest struct {
	RepositoryRoot string   `json:"repository,omitempty"`
	Operation      string   `json:"operation"`
	Paths          []string `json:"paths"`
}
type GitRemoteResult struct {
	Sync gitrepo.SyncResult `json:"sync"`
}
type GitMergeRequest struct {
	RepositoryRoot string               `json:"repository,omitempty"`
	Ref            string               `json:"ref"`
	Strategy       gitrepo.PullStrategy `json:"strategy,omitempty"`
}
type GitConflictFileRequest struct {
	RepositoryRoot string `json:"repository,omitempty"`
	Path           string `json:"path"`
}
type GitConflictFileResult struct {
	File gitrepo.ConflictFile `json:"file"`
}
type ResolveGitConflictRequest struct {
	RepositoryRoot string                   `json:"repository,omitempty"`
	Path           string                   `json:"path"`
	Fingerprint    string                   `json:"fingerprint"`
	Choices        []gitrepo.ConflictChoice `json:"choices"`
}
type ResolveGitConflictResult struct {
	SafetyID string `json:"safety_id"`
}

type GitCheckoutRequest struct {
	RepositoryRoot string                `json:"repository,omitempty"`
	Branch         string                `json:"branch"`
	Reviewed       *gitrepo.BranchSwitch `json:"reviewed,omitempty"`
}
type GitCheckoutResult struct {
	Stash string `json:"stash,omitempty"`
}

// GitSwitchChangesResult binds Smart Checkout to the reviewed local changes.
type GitSwitchChangesResult struct {
	Token string `json:"token"`
}

// GitRestoreSwitchRequest applies one exact stash at the reviewed destination.
type GitRestoreSwitchRequest struct {
	RepositoryRoot string               `json:"repository"`
	Plan           gitrepo.BranchSwitch `json:"plan"`
	Stash          string               `json:"stash"`
}

type PreviewGitDiscardRequest struct {
	RepositoryRoot string         `json:"repository,omitempty"`
	Change         gitrepo.Change `json:"change"`
}
type PreviewGitDiscardResult struct {
	Preview gitrepo.DiscardPreview `json:"preview"`
}

type DiscardGitReviewedRequest struct {
	RepositoryRoot string                 `json:"repository,omitempty"`
	Preview        gitrepo.DiscardPreview `json:"preview"`
}
type DiscardGitReviewedResult struct {
	SafetyID string `json:"safety_id"`
}

type DiscardGitHunkRequest struct {
	RepositoryRoot string             `json:"repository,omitempty"`
	Comparison     gitrepo.Comparison `json:"comparison"`
	Hunk           gitrepo.HunkRange  `json:"hunk"`
}
type DiscardGitHunkResult struct {
	SafetyID string `json:"safety_id"`
}

type SearchMemoriesRequest struct {
	Query memory.ListQuery `json:"query"`
}
type SearchMemoriesResult struct {
	Records []memory.ScoredRecord `json:"records"`
}

type SearchMemoryEpisodesRequest struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}
type SearchMemoryEpisodesResult struct {
	Episodes []memory.Episode `json:"episodes"`
}

type InspectMemoryRequest struct {
	ID string `json:"id"`
}
type InspectMemoryResult struct {
	Detail workspace.MemoryDetail `json:"detail"`
}

type PinMemoryRequest struct {
	ID               string `json:"id"`
	ExpectedRevision int64  `json:"expected_revision"`
	Pinned           bool   `json:"pinned"`
}
type PinMemoryResult struct {
}

type DeleteMemoryRequest struct {
	Targets []memory.RevisionRef `json:"targets"`
}
type DeleteMemoryResult struct {
}

type DeleteMemoryEpisodeRequest struct {
	IDs []string `json:"ids"`
}
type DeleteMemoryEpisodeResult struct {
}

type CorrectMemoryRequest struct {
	Replacement memory.Record `json:"replacement"`
}
type CorrectMemoryResult struct {
	Record memory.Record `json:"record"`
}

type BoardSnapshotRequest struct {
	Query    string `json:"query"`
	Thread   string `json:"thread"`
	Since    int64  `json:"since"`
	Snapshot int64  `json:"snapshot"`
}
type BoardSnapshotResult struct {
	Snapshot workspace.BoardSnapshot `json:"snapshot"`
}

type MarkBoardReadRequest struct {
	Through int64 `json:"through"`
}
type MarkBoardReadResult struct {
}
