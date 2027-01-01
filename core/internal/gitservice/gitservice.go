// Package gitservice prepares typed Git requests against a captured repository
// service. Core retains request admission, workspace guards, and workers.
package gitservice

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace/gitrepo"
)

// Prepare recognizes repository-only requests without doing I/O on the actor.
func Prepare(request coreprotocol.Request, git *gitrepo.Service, root string, canSelectGit bool) (func(context.Context) coreprotocol.Response, bool) {
	switch request.Method {
	case coreprotocol.GitPreviewCommitAction, coreprotocol.GitApplyCommitAction:
		return prepareCommitActions(request, git, canSelectGit)
	case coreprotocol.GitPreviewPushURL, coreprotocol.GitSetPushURLReviewed, coreprotocol.GitPreviewTagPush, coreprotocol.GitPushTagReviewed, coreprotocol.GitPreviewRemoteTagDelete, coreprotocol.GitDeleteRemoteTag:
		return preparePushConfig(request, git, canSelectGit)
	case coreprotocol.GitPreviewRebasePlan, coreprotocol.GitApplyRebasePlan:
		return prepareRebasePlan(request, git, canSelectGit)
	case coreprotocol.GitPreviewBranchRebase, coreprotocol.GitApplyBranchRebase, coreprotocol.GitPreviewCommitExtract, coreprotocol.GitRemoteTags, coreprotocol.GitDeleteLocalTagReviewed, coreprotocol.GitDeleteRemoteTagRecoverable, coreprotocol.GitRestoreDeletedTag, coreprotocol.GitListRevisionDirectory, coreprotocol.GitReadSigningSettings, coreprotocol.GitApplySigningSettings, coreprotocol.GitPreviewSubmoduleUpdate:
		return prepareReviewed(request, git, canSelectGit)
	case coreprotocol.GitUndoActions, coreprotocol.GitLostCommits, coreprotocol.GitPreviewUndo:
		return prepareUndo(request, git, canSelectGit)
	case coreprotocol.GitLineHistory:
		return prepareLineHistory(request, git, canSelectGit)
	case coreprotocol.GitCreateBranch, coreprotocol.GitRenameBranch, coreprotocol.GitPreviewBranchDelete, coreprotocol.GitDeleteBranch, coreprotocol.GitRestoreBranch,
		coreprotocol.GitTags, coreprotocol.GitCreateTag, coreprotocol.GitDeleteTag,
		coreprotocol.GitStashes, coreprotocol.GitCreateStash, coreprotocol.GitApplyStash, coreprotocol.GitDropStash:
		return prepareRefActions(request, git, canSelectGit)
	case coreprotocol.GitRemotes, coreprotocol.GitAddRemote, coreprotocol.GitEditRemote, coreprotocol.GitRemoveRemote,
		coreprotocol.GitFetchRemote, coreprotocol.GitPullRemote, coreprotocol.GitPreviewPush, coreprotocol.GitPushReviewed,
		coreprotocol.GitLog, coreprotocol.GitCompareBranches, coreprotocol.GitCompareRevisionFile,
		coreprotocol.GitLogAuthors, coreprotocol.GitCommitRefs, coreprotocol.GitCommitOverview, coreprotocol.GitRangeOverview, coreprotocol.GitPulls, coreprotocol.GitBranchFacts, coreprotocol.GitCommitPatch, coreprotocol.GitSelectedPatch, coreprotocol.GitCompareWorkingTree:
		return prepareExtended(request, git, canSelectGit)
	case coreprotocol.GitPreviewIgnore:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitNamedRefRequest) (coreprotocol.GitIgnoreRequest, error) {
			service, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitIgnoreRequest{}, err
			}
			v, err := service.PreviewIgnore(ctx, in.Name)
			return coreprotocol.GitIgnoreRequest{Preview: v}, err
		})
	case coreprotocol.GitCommonLocalBranches:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCommonBranchesRequest) (coreprotocol.GitCommonBranchesResult, error) {
			if !canSelectGit {
				return coreprotocol.GitCommonBranchesResult{}, ErrCheckoutAuthority
			}
			names, err := git.CommonLocalBranches(ctx, in.Roots)
			return coreprotocol.GitCommonBranchesResult{Names: names}, err
		})
	case coreprotocol.GitRepositories:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRepositoriesRequest) (coreprotocol.GitRepositoriesResult, error) {
			if in.IncludeSummary {
				rows, err := gitrepo.ListRepositories(ctx, root)
				return coreprotocol.GitRepositoriesResult{Summaries: rows}, err
			}
			roots, err := gitrepo.FindRepositories(ctx, root)
			return coreprotocol.GitRepositoriesResult{Roots: roots}, err
		})
	case coreprotocol.GitRepositoryForPath:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRepositoryForPathRequest) (coreprotocol.GitRepositoryForPathResult, error) {
			if in.CheckLFS {
				owner, tracked, err := git.FileLFS(ctx, in.Path)
				return coreprotocol.GitRepositoryForPathResult{Root: owner, Tracked: tracked}, err
			}
			owner, err := git.RepositoryForPath(ctx, in.Path)
			return coreprotocol.GitRepositoryForPathResult{Root: owner}, err
		})
	case coreprotocol.GitSnapshot:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitSnapshotRequest) (coreprotocol.GitSnapshotResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitSnapshotResult{}, err
			}
			value, err := git.Snapshot(ctx)
			return coreprotocol.GitSnapshotResult{Snapshot: value}, err
		})
	case coreprotocol.GitCompare:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCompareRequest) (coreprotocol.GitCompareResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitCompareResult{}, err
			}
			value, err := git.Compare(ctx, in.Change)
			return coreprotocol.GitCompareResult{Comparison: value}, err
		})
	case coreprotocol.GitCompareChanges:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCompareChangesRequest) (coreprotocol.GitCompareChangesResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitCompareChangesResult{}, err
			}
			value, err := git.CompareChanges(ctx, in.Changes)
			items := make([]coreprotocol.GitChangeComparison, len(value))
			for i, item := range value {
				items[i] = coreprotocol.GitChangeComparison{Change: item.Change, Comparison: item.Comparison}
				if item.Err != nil {
					items[i].Error = coreprotocol.NewFault("git_compare_failed", item.Err)
				}
			}
			return coreprotocol.GitCompareChangesResult{Comparisons: items}, err
		})
	case coreprotocol.GitAnnotateFile:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitAnnotateFileRequest) (coreprotocol.GitAnnotateFileResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitAnnotateFileResult{}, err
			}
			if canSelectGit && in.RepositoryRoot == "" {
				git, err = git.RepositoryForFile(in.Path)
				if err != nil {
					return coreprotocol.GitAnnotateFileResult{}, err
				}
			}
			value, err := git.AnnotateFileWithOptions(ctx, in.Path, in.Content, in.Options)
			return coreprotocol.GitAnnotateFileResult{Annotation: value}, err
		})
	case coreprotocol.GitStageReviewed:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitStageReviewedRequest) (coreprotocol.GitStageReviewedResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitStageReviewedResult{}, err
			}
			return coreprotocol.GitStageReviewedResult{}, git.StageReviewed(ctx, in.Comparison)
		})
	case coreprotocol.GitUnstageReviewed:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitUnstageReviewedRequest) (coreprotocol.GitUnstageReviewedResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitUnstageReviewedResult{}, err
			}
			return coreprotocol.GitUnstageReviewedResult{}, git.UnstageReviewed(ctx, in.Comparison)
		})
	case coreprotocol.GitStageHunk:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitStageHunkRequest) (coreprotocol.GitStageHunkResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitStageHunkResult{}, err
			}
			return coreprotocol.GitStageHunkResult{}, git.StageHunk(ctx, in.Comparison, in.Hunk)
		})
	case coreprotocol.GitUnstageHunk:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitUnstageHunkRequest) (coreprotocol.GitUnstageHunkResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitUnstageHunkResult{}, err
			}
			return coreprotocol.GitUnstageHunkResult{}, git.UnstageHunk(ctx, in.Comparison, in.Hunk)
		})
	case coreprotocol.GitCommitStaged:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCommitStagedRequest) (coreprotocol.GitCommitStagedResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitCommitStagedResult{}, err
			}
			return coreprotocol.GitCommitStagedResult{}, git.CommitStaged(ctx, in.Expected, in.Message)
		})
	case coreprotocol.GitReviewCommit:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitReviewCommitRequest) (coreprotocol.GitReviewCommitResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitReviewCommitResult{}, err
			}
			review, err := git.ReviewCommit(ctx)
			return coreprotocol.GitReviewCommitResult{Review: review}, err
		})
	case coreprotocol.GitCommitReviewed:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCommitReviewedRequest) (coreprotocol.Empty, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, git.CommitReviewed(ctx, in.Expected, in.Message, in.Fingerprint, in.Options)
		})
	case coreprotocol.GitInspectCommit:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitInspectCommitRequest) (coreprotocol.GitInspectCommitResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitInspectCommitResult{}, err
			}
			value, err := git.InspectCommit(ctx, in.Hash)
			return coreprotocol.GitInspectCommitResult{Evidence: value}, err
		})
	case coreprotocol.GitCommitMessageSeed:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRefListRequest) (coreprotocol.GitMessageSeedResult, error) {
			service, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitMessageSeedResult{}, err
			}
			text, err := service.CommitMessageSeed(ctx)
			return coreprotocol.GitMessageSeedResult{Message: text}, err
		})
	case coreprotocol.GitReviewSwitchChanges:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCompareChangesRequest) (coreprotocol.GitSwitchChangesResult, error) {
			service, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitSwitchChangesResult{}, err
			}
			token, err := service.ReviewSwitchChanges(ctx, in.Changes)
			return coreprotocol.GitSwitchChangesResult{Token: token}, err
		})
	case coreprotocol.GitRestoreSwitchChanges:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRestoreSwitchRequest) (coreprotocol.Empty, error) {
			service, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.RestoreSwitchChanges(ctx, in.Plan, in.Stash)
		})
	case coreprotocol.GitCheckout:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCheckoutRequest) (coreprotocol.GitCheckoutResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitCheckoutResult{}, err
			}
			if in.Reviewed != nil {
				stash, err := git.SwitchReviewed(ctx, *in.Reviewed)
				return coreprotocol.GitCheckoutResult{Stash: stash}, err
			}
			return coreprotocol.GitCheckoutResult{}, git.Checkout(ctx, in.Branch)
		})
	case coreprotocol.GitLFS:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitLFSRequest) (coreprotocol.Empty, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, git.LFS(ctx, in.Operation, in.Paths...)
		})
	case coreprotocol.GitFetch, coreprotocol.GitPull, coreprotocol.GitPush, coreprotocol.GitAbortOperation, coreprotocol.GitContinueOperation:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRemoteRequest) (coreprotocol.GitRemoteResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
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
		return Bind(request, func(ctx context.Context, in coreprotocol.GitMergeRequest) (coreprotocol.GitRemoteResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitRemoteResult{}, err
			}
			sync, err := git.MergeWithStrategy(ctx, in.Ref, in.Strategy)
			return coreprotocol.GitRemoteResult{Sync: sync}, err
		})
	case coreprotocol.GitConflictFile:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitConflictFileRequest) (coreprotocol.GitConflictFileResult, error) {
			git, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitConflictFileResult{}, err
			}
			file, err := git.ConflictFile(ctx, in.Path)
			return coreprotocol.GitConflictFileResult{File: file}, err
		})
	}
	return nil, false
}

// Bind prepares a Git operation with the fault codes shared by repository and
// workspace-integrated Git calls.
func Bind[I, O any, PI interface {
	*I
	coreprotocol.Target
}, PO interface {
	*O
	coreprotocol.Value
}](request coreprotocol.Request, run func(context.Context, I) (O, error)) (func(context.Context) coreprotocol.Response, bool) {
	return rpccall.Bind[I, O, PI, PO](request, run, func(err error) string {
		if errors.Is(err, ErrCheckoutAuthority) {
			return "ownership_blocked"
		}
		switch request.Method {
		case coreprotocol.GitFetch, coreprotocol.GitPull, coreprotocol.GitPush, coreprotocol.GitMerge,
			coreprotocol.GitFetchRemote, coreprotocol.GitPullRemote, coreprotocol.GitPushReviewed, coreprotocol.GitPushTagReviewed, coreprotocol.GitPreviewRemoteTagDelete, coreprotocol.GitDeleteRemoteTag,
			coreprotocol.GitStartBisect, coreprotocol.GitMarkBisect, coreprotocol.GitUndoBisect, coreprotocol.GitStopBisect, coreprotocol.GitRunBisectStep, coreprotocol.GitApplyUndo, coreprotocol.GitApplyCommitAction, coreprotocol.GitApplyRebasePlan, coreprotocol.GitApplyBranchRebase, coreprotocol.GitApplyCommitExtract, coreprotocol.GitApplySubmoduleUpdate,
			coreprotocol.GitRemoteTags, coreprotocol.GitDeleteRemoteTagRecoverable, coreprotocol.GitRestoreDeletedTag:
			if errors.Is(err, context.Canceled) {
				return "cancelled"
			}
		}
		return ""
	})
}
