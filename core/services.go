package core

import (
	"context"
	"errors"
	"strings"
	"time"

	"crude/agent/collaboration"
	"crude/agent/memory"
	"crude/core/coreprotocol"
	"crude/types/conversation"
	"crude/types/insight"
	"crude/workspace"
)

var errGitCheckoutAuthority = errors.New("agent Git commands for an agent use its assigned checkout")

// serviceCall is a typed adapter, not a dynamic dispatcher. Preparation and decoding
// happen on the actor; the captured operation alone runs on its joined worker.
func serviceCall[I, O any, PI interface {
	*I
	coreprotocol.Target
}, PO interface {
	*O
	coreprotocol.Value
}](request coreprotocol.Request, run func(context.Context, I) (O, error)) (func(context.Context) coreprotocol.Response, bool) {
	var input I
	if err := decodeRequest(request, PI(&input)); err != nil {
		return func(context.Context) coreprotocol.Response { return fault(request, "invalid_request", err.Error()) }, true
	}
	return func(ctx context.Context) coreprotocol.Response {
		out, err := run(ctx, input)
		result := response[O, PO](request, out)
		if err != nil {
			code := "service_failed"
			if errors.Is(err, errGitCheckoutAuthority) {
				code = "ownership_blocked"
			} else {
				switch request.Method {
				case coreprotocol.GitFetch, coreprotocol.GitPull, coreprotocol.GitPush, coreprotocol.GitMerge,
					coreprotocol.GitFetchRemote, coreprotocol.GitPullRemote, coreprotocol.GitPushReviewed, coreprotocol.GitPushTagReviewed, coreprotocol.GitApplyCommitAction, coreprotocol.GitApplyRebasePlan:
					if errors.Is(err, context.Canceled) {
						code = "cancelled"
					}
				}
			}
			result.Error = &coreprotocol.Fault{Code: code, Message: err.Error()}
		}
		return result
	}, true
}

// resolveGitRepository leaves empty selections on the captured default service.
// Repository resolution touches the filesystem and only runs on a joined worker.
func resolveGitRepository(ctx context.Context, git *workspace.GitService, selected string, canSelect bool) (*workspace.GitService, error) {
	if selected != "" && !canSelect {
		return nil, errGitCheckoutAuthority
	}
	if git == nil {
		return nil, errors.New("git service is unavailable")
	}
	if selected == "" {
		return git, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	service, err := git.Repository(selected)
	if err != nil {
		return nil, err
	}
	return service, ctx.Err()
}

// Workspace/service lifetimes remain fixed until the actor joins all workers.
func (a *actor) prepareService(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	return a.prepareServiceWithGitSelection(request, a.ws.RootPath, true)
}

// prepareServiceAtRoot is used by semantic control after checking execution and
// claim ownership. A payload cannot retarget that checked execution root.
func (a *actor) prepareServiceAtRoot(request coreprotocol.Request, root string) (func(context.Context) coreprotocol.Response, bool) {
	return a.prepareServiceWithGitSelection(request, root, false)
}

func (a *actor) prepareServiceWithGitSelection(request coreprotocol.Request, root string, canSelectGit bool) (func(context.Context) coreprotocol.Response, bool) {
	if run, known := a.prepareCodeTools(request); known {
		return run, true
	}
	ws, git := a.ws, a.ws.Git
	if root != ws.RootPath {
		git = workspace.NewGitService(root)
		// Discard's recovery owner is currently logical-root scoped. Do not
		// substitute raw Git discard and lose its mandatory safety receipt.
		if request.Method == coreprotocol.PreviewGitDiscard || request.Method == coreprotocol.DiscardGitReviewed || request.Method == coreprotocol.DiscardGitHunk || request.Method == coreprotocol.ResolveGitConflict {
			return func(context.Context) coreprotocol.Response {
				return fault(request, "unavailable", "isolated Git discard requires an execution-root Local History adapter")
			}, true
		}
	}
	var store *memory.Store
	if ws.WorkspaceDB != nil {
		store = ws.WorkspaceDB.Memory
	}
	board := ws.Collaboration
	switch request.Method {
	case coreprotocol.GitPreviewCommitAction, coreprotocol.GitApplyCommitAction:
		return gitCommitActionsServiceReply(request, git, canSelectGit)
	case coreprotocol.GitPreviewPushURL, coreprotocol.GitSetPushURLReviewed, coreprotocol.GitPreviewTagPush, coreprotocol.GitPushTagReviewed:
		return gitPushConfigServiceReply(request, git, canSelectGit)
	case coreprotocol.GitListWorktrees, coreprotocol.GitCreateWorktree, coreprotocol.GitExportPatch, coreprotocol.GitCheckPatch, coreprotocol.GitApplyPatch:
		return gitWorktreeActionsServiceReply(request, ws, git, canSelectGit)
	case coreprotocol.GitReviewWorktreeAction, coreprotocol.GitApplyWorktreeAction:
		return gitWorktreeManageServiceReply(request, ws, git, canSelectGit)
	case coreprotocol.GitPreviewRebasePlan, coreprotocol.GitApplyRebasePlan:
		return gitRebasePlanServiceReply(request, git, canSelectGit)
	case coreprotocol.GitLineHistory:
		return gitLineHistoryServiceReply(request, git, canSelectGit)
	case coreprotocol.GitPreviewShelf, coreprotocol.GitCreateShelf, coreprotocol.GitListShelves, coreprotocol.GitPreviewUnshelf, coreprotocol.GitRestoreShelf:
		return gitShelfServiceReply(request, ws, git, canSelectGit)
	case coreprotocol.GitCreateBranch, coreprotocol.GitRenameBranch, coreprotocol.GitDeleteBranch,
		coreprotocol.GitTags, coreprotocol.GitCreateTag, coreprotocol.GitDeleteTag,
		coreprotocol.GitStashes, coreprotocol.GitCreateStash, coreprotocol.GitApplyStash, coreprotocol.GitDropStash:
		return gitRefActionsServiceReply(request, git, canSelectGit)
	case coreprotocol.GitRemotes, coreprotocol.GitAddRemote, coreprotocol.GitEditRemote, coreprotocol.GitRemoveRemote,
		coreprotocol.GitFetchRemote, coreprotocol.GitPullRemote, coreprotocol.GitPreviewPush, coreprotocol.GitPushReviewed,
		coreprotocol.GitLog, coreprotocol.GitCompareBranches, coreprotocol.GitCompareRevisionFile:
		return gitExtendedServiceReply(request, git, canSelectGit)
	case coreprotocol.ReadCodeToolInventory:
		// The workspace manager belongs to the logical root. An isolated
		// execution must not expose that root's unmanaged executables as its own.
		manager := ws.LSPMgr
		return serviceCall(request, func(ctx context.Context, in coreprotocol.ReadCodeToolInventoryRequest) (coreprotocol.ReadCodeToolInventoryResult, error) {
			var plan insight.AssemblyPlan
			if root == ws.RootPath && manager != nil {
				plan = manager.Assembly()
			}
			store, err := a.runtime.toolStore()
			if err != nil {
				return coreprotocol.ReadCodeToolInventoryResult{}, err
			}
			inventory, err := readCodeToolInventory(ctx, store, plan, in.Offset, in.Limit)
			return coreprotocol.ReadCodeToolInventoryResult{Inventory: inventory}, err
		})
	case coreprotocol.GitPreviewIgnore:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitNamedRefRequest) (coreprotocol.GitIgnoreRequest, error) {
			service, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitIgnoreRequest{}, err
			}
			v, err := service.PreviewIgnore(ctx, in.Name)
			return coreprotocol.GitIgnoreRequest{Preview: v}, err
		})
	case coreprotocol.GitApplyIgnore:
		docs := ws.LiveDocuments
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitIgnoreRequest) (coreprotocol.Empty, error) {
			service, err := resolveGitRepository(ctx, git, in.Preview.Root, canSelectGit)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, workspace.ApplyGitIgnore(ctx, service, docs, in.Preview)
		})
	case coreprotocol.GitCommonLocalBranches:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCommonBranchesRequest) (coreprotocol.GitCommonBranchesResult, error) {
			if !canSelectGit {
				return coreprotocol.GitCommonBranchesResult{}, errGitCheckoutAuthority
			}
			names, err := git.CommonLocalBranches(ctx, in.Roots)
			return coreprotocol.GitCommonBranchesResult{Names: names}, err
		})
	case coreprotocol.GitCreateRepository:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCreateRepositoryRequest) (coreprotocol.GitCreateRepositoryResult, error) {
			if !canSelectGit {
				return coreprotocol.GitCreateRepositoryResult{}, errGitCheckoutAuthority
			}
			created, err := ws.CreateGitRepository(ctx, in.Setup)
			return coreprotocol.GitCreateRepositoryResult{Root: created}, err
		})
	case coreprotocol.GitRepositories:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRepositoriesRequest) (coreprotocol.GitRepositoriesResult, error) {
			if in.IncludeSummary {
				rows, err := workspace.ListGitRepositories(ctx, root)
				return coreprotocol.GitRepositoriesResult{Summaries: rows}, err
			}
			roots, err := workspace.FindGitRepositories(ctx, root)
			return coreprotocol.GitRepositoriesResult{Roots: roots}, err
		})
	case coreprotocol.GitRepositoryForPath:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRepositoryForPathRequest) (coreprotocol.GitRepositoryForPathResult, error) {
			if in.CheckLFS {
				owner, tracked, err := git.FileLFS(ctx, in.Path)
				return coreprotocol.GitRepositoryForPathResult{Root: owner, Tracked: tracked}, err
			}
			owner, err := git.RepositoryForPath(ctx, in.Path)
			return coreprotocol.GitRepositoryForPathResult{Root: owner}, err
		})
	case coreprotocol.GitSnapshot:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitSnapshotRequest) (coreprotocol.GitSnapshotResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitSnapshotResult{}, err
			}
			value, err := git.Snapshot(ctx)
			return coreprotocol.GitSnapshotResult{Snapshot: value}, err
		})
	case coreprotocol.GitCompare:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCompareRequest) (coreprotocol.GitCompareResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitCompareResult{}, err
			}
			value, err := git.Compare(ctx, in.Change)
			return coreprotocol.GitCompareResult{Comparison: value}, err
		})
	case coreprotocol.GitCompareChanges:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCompareChangesRequest) (coreprotocol.GitCompareChangesResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitCompareChangesResult{}, err
			}
			value, err := git.CompareChanges(ctx, in.Changes)
			items := make([]coreprotocol.GitChangeComparison, len(value))
			for i, item := range value {
				items[i] = coreprotocol.GitChangeComparison{Change: item.Change, Comparison: item.Comparison}
				if item.Err != nil {
					items[i].Error = &coreprotocol.Fault{Code: "git_compare_failed", Message: item.Err.Error()}
				}
			}
			return coreprotocol.GitCompareChangesResult{Comparisons: items}, err
		})
	case coreprotocol.GitAnnotateFile:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitAnnotateFileRequest) (coreprotocol.GitAnnotateFileResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitAnnotateFileResult{}, err
			}
			if canSelectGit && in.RepositoryRoot == "" {
				git, err = git.RepositoryForFile(in.Path)
				if err != nil {
					return coreprotocol.GitAnnotateFileResult{}, err
				}
			}
			value, err := git.AnnotateFile(ctx, in.Path, in.Content)
			return coreprotocol.GitAnnotateFileResult{Annotation: value}, err
		})
	case coreprotocol.GitStageReviewed:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitStageReviewedRequest) (coreprotocol.GitStageReviewedResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitStageReviewedResult{}, err
			}
			return coreprotocol.GitStageReviewedResult{}, git.StageReviewed(ctx, in.Comparison)
		})
	case coreprotocol.GitUnstageReviewed:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitUnstageReviewedRequest) (coreprotocol.GitUnstageReviewedResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitUnstageReviewedResult{}, err
			}
			return coreprotocol.GitUnstageReviewedResult{}, git.UnstageReviewed(ctx, in.Comparison)
		})
	case coreprotocol.GitStageHunk:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitStageHunkRequest) (coreprotocol.GitStageHunkResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitStageHunkResult{}, err
			}
			return coreprotocol.GitStageHunkResult{}, git.StageHunk(ctx, in.Comparison, in.Hunk)
		})
	case coreprotocol.GitUnstageHunk:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitUnstageHunkRequest) (coreprotocol.GitUnstageHunkResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitUnstageHunkResult{}, err
			}
			return coreprotocol.GitUnstageHunkResult{}, git.UnstageHunk(ctx, in.Comparison, in.Hunk)
		})
	case coreprotocol.GitCommitStaged:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCommitStagedRequest) (coreprotocol.GitCommitStagedResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitCommitStagedResult{}, err
			}
			return coreprotocol.GitCommitStagedResult{}, git.CommitStaged(ctx, in.Expected, in.Message)
		})
	case coreprotocol.GitReviewCommit:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitReviewCommitRequest) (coreprotocol.GitReviewCommitResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitReviewCommitResult{}, err
			}
			review, err := git.ReviewCommit(ctx)
			return coreprotocol.GitReviewCommitResult{Review: review}, err
		})
	case coreprotocol.GitCommitReviewed:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCommitReviewedRequest) (coreprotocol.Empty, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, git.CommitReviewed(ctx, in.Expected, in.Message, in.Fingerprint, in.Options)
		})
	case coreprotocol.GitInspectCommit:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitInspectCommitRequest) (coreprotocol.GitInspectCommitResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitInspectCommitResult{}, err
			}
			value, err := git.InspectCommit(ctx, in.Hash)
			return coreprotocol.GitInspectCommitResult{Evidence: value}, err
		})
	case coreprotocol.GitCommitMessageSeed:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRefListRequest) (coreprotocol.GitMessageSeedResult, error) {
			service, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitMessageSeedResult{}, err
			}
			text, err := service.CommitMessageSeed(ctx)
			return coreprotocol.GitMessageSeedResult{Message: text}, err
		})
	case coreprotocol.GitReviewSwitchChanges:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCompareChangesRequest) (coreprotocol.GitSwitchChangesResult, error) {
			service, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitSwitchChangesResult{}, err
			}
			token, err := service.ReviewSwitchChanges(ctx, in.Changes)
			return coreprotocol.GitSwitchChangesResult{Token: token}, err
		})
	case coreprotocol.GitRestoreSwitchChanges:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRestoreSwitchRequest) (coreprotocol.Empty, error) {
			service, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.RestoreSwitchChanges(ctx, in.Plan, in.Stash)
		})
	case coreprotocol.GitCheckout:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCheckoutRequest) (coreprotocol.GitCheckoutResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitCheckoutResult{}, err
			}
			if in.Reviewed != nil {
				stash, err := git.SwitchReviewed(ctx, *in.Reviewed)
				return coreprotocol.GitCheckoutResult{Stash: stash}, err
			}
			return coreprotocol.GitCheckoutResult{}, git.Checkout(ctx, in.Branch)
		})
	case coreprotocol.PreviewGitDiscard:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.PreviewGitDiscardRequest) (coreprotocol.PreviewGitDiscardResult, error) {
			if in.RepositoryRoot == "" {
				value, err := ws.PreviewGitDiscard(ctx, in.Change)
				return coreprotocol.PreviewGitDiscardResult{Preview: value}, err
			}
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.PreviewGitDiscardResult{}, err
			}
			value, err := ws.PreviewGitDiscardFor(ctx, git, in.Change)
			return coreprotocol.PreviewGitDiscardResult{Preview: value}, err
		})
	case coreprotocol.DiscardGitReviewed:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.DiscardGitReviewedRequest) (coreprotocol.DiscardGitReviewedResult, error) {
			if in.RepositoryRoot == "" {
				value, err := ws.DiscardGitReviewed(ctx, in.Preview)
				return coreprotocol.DiscardGitReviewedResult{SafetyID: value}, err
			}
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.DiscardGitReviewedResult{}, err
			}
			value, err := ws.DiscardGitReviewedFor(ctx, git, in.Preview)
			return coreprotocol.DiscardGitReviewedResult{SafetyID: value}, err
		})
	case coreprotocol.DiscardGitHunk:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.DiscardGitHunkRequest) (coreprotocol.DiscardGitHunkResult, error) {
			if in.RepositoryRoot == "" {
				value, err := ws.DiscardGitHunk(ctx, in.Comparison, in.Hunk)
				return coreprotocol.DiscardGitHunkResult{SafetyID: value}, err
			}
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.DiscardGitHunkResult{}, err
			}
			value, err := ws.DiscardGitHunkFor(ctx, git, in.Comparison, in.Hunk)
			return coreprotocol.DiscardGitHunkResult{SafetyID: value}, err
		})
	case coreprotocol.GitLFS:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitLFSRequest) (coreprotocol.Empty, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, git.LFS(ctx, in.Operation, in.Paths...)
		})
	case coreprotocol.GitFetch, coreprotocol.GitPull, coreprotocol.GitPush, coreprotocol.GitAbortOperation, coreprotocol.GitContinueOperation:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRemoteRequest) (coreprotocol.GitRemoteResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitRemoteResult{}, err
			}
			var out coreprotocol.GitRemoteResult
			switch request.Method {
			case coreprotocol.GitFetch:
				if in.FullHistory {
					err = git.FetchFullHistory(ctx)
				} else {
					err = git.Fetch(ctx)
				}
			case coreprotocol.GitPull:
				out.Sync, err = git.Pull(ctx)
			case coreprotocol.GitPush:
				err = git.Push(ctx)
			case coreprotocol.GitAbortOperation:
				err = git.AbortOperation(ctx)
			default:
				err = git.ContinueOperation(ctx)
			}
			return out, err
		})
	case coreprotocol.GitMerge:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitMergeRequest) (coreprotocol.GitRemoteResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitRemoteResult{}, err
			}
			sync, err := git.MergeWithStrategy(ctx, in.Ref, in.Strategy)
			return coreprotocol.GitRemoteResult{Sync: sync}, err
		})
	case coreprotocol.GitConflictFile:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitConflictFileRequest) (coreprotocol.GitConflictFileResult, error) {
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitConflictFileResult{}, err
			}
			file, err := git.ConflictFile(ctx, in.Path)
			return coreprotocol.GitConflictFileResult{File: file}, err
		})
	case coreprotocol.ResolveGitConflict:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.ResolveGitConflictRequest) (coreprotocol.ResolveGitConflictResult, error) {
			if in.RepositoryRoot == "" {
				value, err := ws.ResolveGitConflict(ctx, in.Path, in.Fingerprint, in.Choices)
				return coreprotocol.ResolveGitConflictResult{SafetyID: value}, err
			}
			git, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.ResolveGitConflictResult{}, err
			}
			value, err := ws.ResolveGitConflictFor(ctx, git, in.Path, in.Fingerprint, in.Choices)
			return coreprotocol.ResolveGitConflictResult{SafetyID: value}, err
		})
	case coreprotocol.SearchMemories:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.SearchMemoriesRequest) (coreprotocol.SearchMemoriesResult, error) {
			var out coreprotocol.SearchMemoriesResult
			if store == nil {
				return out, workspace.ErrMemoryUnavailable
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			records, err := store.List(ctx, in.Query)
			out.Records = records
			return out, err
		})
	case coreprotocol.SearchMemoryEpisodes:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.SearchMemoryEpisodesRequest) (coreprotocol.SearchMemoryEpisodesResult, error) {
			var out coreprotocol.SearchMemoryEpisodesResult
			if store == nil {
				return out, workspace.ErrMemoryUnavailable
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			episodes, err := store.Episodes(ctx, "", in.Limit)
			if err != nil {
				return out, err
			}
			query := strings.ToLower(strings.TrimSpace(in.Query))
			for _, episode := range episodes {
				text := strings.Join([]string{episode.ID, episode.SessionID, episode.Situation, episode.Method, episode.Outcome, episode.Conditions}, " ")
				for _, evidence := range episode.Evidence {
					text += " " + evidence.Summary + " " + evidence.MessageID + " " + evidence.ToolCallID
				}
				if query == "" || strings.Contains(strings.ToLower(text), query) {
					out.Episodes = append(out.Episodes, episode)
				}
			}
			return out, nil
		})
	case coreprotocol.InspectMemory:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.InspectMemoryRequest) (coreprotocol.InspectMemoryResult, error) {
			var out coreprotocol.InspectMemoryResult
			if store == nil {
				return out, workspace.ErrMemoryUnavailable
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			var err error
			if out.Detail.Record, err = store.Get(ctx, in.ID); err != nil {
				return out, err
			}
			if out.Detail.Revisions, err = store.Revisions(ctx, in.ID); err != nil {
				return out, err
			}
			if out.Detail.Feedback, err = store.FeedbackForMemory(ctx, in.ID, 100); err != nil {
				return out, err
			}
			out.Detail.Exposures, err = store.ExposuresForMemory(ctx, in.ID, 100)
			return out, err
		})
	case coreprotocol.PinMemory:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.PinMemoryRequest) (coreprotocol.PinMemoryResult, error) {
			var out coreprotocol.PinMemoryResult
			if store == nil {
				return out, workspace.ErrMemoryUnavailable
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			return out, store.SetPinned(ctx, in.ID, in.ExpectedRevision, in.Pinned, memory.ActorUser)
		})
	case coreprotocol.DeleteMemory:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.DeleteMemoryRequest) (coreprotocol.DeleteMemoryResult, error) {
			var out coreprotocol.DeleteMemoryResult
			if store == nil {
				return out, workspace.ErrMemoryUnavailable
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			return out, store.Delete(ctx, in.ID, in.ExpectedRevision)
		})
	case coreprotocol.DeleteMemoryEpisode:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.DeleteMemoryEpisodeRequest) (coreprotocol.DeleteMemoryEpisodeResult, error) {
			var out coreprotocol.DeleteMemoryEpisodeResult
			if store == nil {
				return out, workspace.ErrMemoryUnavailable
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			return out, store.DeleteEpisode(ctx, in.ID)
		})
	case coreprotocol.CorrectMemory:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.CorrectMemoryRequest) (coreprotocol.CorrectMemoryResult, error) {
			var out coreprotocol.CorrectMemoryResult
			if store == nil {
				return out, workspace.ErrMemoryUnavailable
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			in.Replacement.Source = memory.SourceUser
			record, err := store.Update(ctx, in.Replacement.ID, in.Replacement, memory.ActorUser, "")
			out.Record = record
			return out, err
		})
	case coreprotocol.BoardSnapshot:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.BoardSnapshotRequest) (coreprotocol.BoardSnapshotResult, error) {
			var out coreprotocol.BoardSnapshotResult
			if board == nil {
				return out, errors.New("workspace collaboration runtime is unavailable")
			}
			page, err := board.Page(ctx, collaboration.PageQuery{Since: in.Since, Snapshot: in.Snapshot, ThreadID: in.Thread, Search: in.Query, Limit: collaboration.DefaultPageLimit})
			if err != nil {
				return out, err
			}
			agents, err := board.ListAgents(ctx, collaboration.AgentQuery{IncludeClosed: true, Limit: collaboration.MaxAgentLimit})
			if err != nil {
				return out, err
			}
			unread, err := board.HumanUnread(ctx)
			if err != nil {
				return out, err
			}
			out.Snapshot = workspace.BoardSnapshot{WorkspaceID: board.WorkspaceID(), Page: page, Unread: unread}
			for _, agent := range agents {
				out.Snapshot.Participants = append(out.Snapshot.Participants, workspace.BoardParticipant{Agent: agent})
			}
			return out, nil
		})
	case coreprotocol.MarkBoardRead:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.MarkBoardReadRequest) (coreprotocol.MarkBoardReadResult, error) {
			var out coreprotocol.MarkBoardReadResult
			if board == nil {
				return out, errors.New("workspace collaboration runtime is unavailable")
			}
			if in.Through <= 0 {
				return out, errors.New("only a stable inspected snapshot can be marked read")
			}
			return out, board.MarkHumanRead(ctx, in.Through)
		})
	}
	return nil, false
}

func serviceMutation(method string) bool {
	switch method {
	case coreprotocol.GitApplyIgnore, coreprotocol.GitCreateShelf, coreprotocol.GitRestoreShelf, coreprotocol.GitRestoreSwitchChanges, coreprotocol.GitCreateRepository:
		return true
	case coreprotocol.GitCommitReviewed, coreprotocol.GitApplyCommitAction, coreprotocol.GitSetPushURLReviewed, coreprotocol.GitPushTagReviewed:
		return true
	case coreprotocol.GitCreateWorktree, coreprotocol.GitApplyWorktreeAction, coreprotocol.GitApplyRebasePlan, coreprotocol.GitExportPatch, coreprotocol.GitApplyPatch:
		return true
	case coreprotocol.GitCreateBranch, coreprotocol.GitRenameBranch, coreprotocol.GitDeleteBranch,
		coreprotocol.GitCreateTag, coreprotocol.GitDeleteTag, coreprotocol.GitCreateStash, coreprotocol.GitApplyStash, coreprotocol.GitDropStash:
		return true
	case coreprotocol.GitAddRemote, coreprotocol.GitEditRemote, coreprotocol.GitRemoveRemote,
		coreprotocol.GitFetchRemote, coreprotocol.GitPullRemote, coreprotocol.GitPushReviewed:
		return true
	case coreprotocol.RemoveCodeTools, coreprotocol.GitStagePaths, coreprotocol.GitUnstagePaths, coreprotocol.GitStageReviewed, coreprotocol.GitUnstageReviewed, coreprotocol.GitStageHunk, coreprotocol.GitUnstageHunk, coreprotocol.GitCommitStaged, coreprotocol.GitCheckout, coreprotocol.DiscardGitReviewed, coreprotocol.DiscardGitHunk,
		coreprotocol.GitLFS, coreprotocol.GitFetch, coreprotocol.GitPull, coreprotocol.GitPush, coreprotocol.GitMerge, coreprotocol.GitAbortOperation, coreprotocol.GitContinueOperation, coreprotocol.ResolveGitConflict,
		coreprotocol.PinMemory, coreprotocol.DeleteMemory, coreprotocol.DeleteMemoryEpisode, coreprotocol.CorrectMemory, coreprotocol.MarkBoardRead:
		return true
	}
	return false
}

// Called only on the actor after worker completion, never from the worker.
func (a *actor) applyService(request coreprotocol.Request, result coreprotocol.Response) {
	if result.Error == nil && serviceMutation(request.Method) {
		a.changed(nil)
		if strings.HasPrefix(request.Method, "git.") {
			a.queueState(coreprotocol.TopicGit)
		}
	}
	// Session controls are state every shell paints.
	if result.Error == nil {
		switch request.Method {
		case coreprotocol.AgentPlanMode:
			var in coreprotocol.AgentPlanModeRequest
			if decodeRequest(request, &in) == nil {
				a.changed([]string{in.AgentID})
				var settled coreprotocol.BoolResult
				if !in.Enabled && decode(result.Payload, &settled) == nil && settled.OK {
					a.enqueuePlanInvestigationCleanup(in.AgentID)
				}
			}
		case coreprotocol.AgentPlanComment:
			var in coreprotocol.AgentPlanCommentRequest
			if decodeRequest(request, &in) == nil {
				a.changed([]string{in.AgentID})
			}
		case coreprotocol.AgentPlanSettle:
			var in coreprotocol.AgentPlanSettleRequest
			if decodeRequest(request, &in) == nil {
				a.changed([]string{in.AgentID})
				var settled coreprotocol.AgentPlanSettleResult
				if in.Settle.Action != conversation.PlanReviewFeedback && decode(result.Payload, &settled) == nil && settled.Error == "" {
					a.enqueuePlanInvestigationCleanup(in.AgentID)
				}
			}
		case coreprotocol.AgentGoal:
			var in coreprotocol.AgentGoalRequest
			if decodeRequest(request, &in) == nil {
				a.changed([]string{in.AgentID})
			}
		case coreprotocol.AgentLoop:
			var in coreprotocol.AgentLoopRequest
			if decodeRequest(request, &in) == nil {
				a.changed([]string{in.AgentID})
			}
		}
	}
}
