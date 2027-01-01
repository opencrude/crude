package remote

import (
	"context"
	"errors"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace/gitrepo"
)

var (
	_ shellport.GitBranchRebase     = gitService{}
	_ shellport.GitCommitExtract    = gitService{}
	_ shellport.GitTagRecovery      = gitService{}
	_ shellport.GitRevisionTree     = gitService{}
	_ shellport.GitSigning          = gitService{}
	_ shellport.GitSubmodules       = gitService{}
	_ shellport.GitBlameOptions     = gitService{}
	_ shellport.GitWorktreeCreation = gitService{}
)

func (g gitService) AnnotateFileWithOptions(ctx context.Context, absPath, content string, options gitrepo.BlameOptions) (gitrepo.FileAnnotation, error) {
	return g.client().AnnotateFileWithOptions(ctx, absPath, content, options)
}

func (g gitService) PreviewWorktree(ctx context.Context, branch, path string, setup []string) (gitrepo.WorktreeIncludePreview, error) {
	var out coreprotocol.GitPreviewWorktreeResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewWorktree, &coreprotocol.GitPreviewWorktreeRequest{RepositoryRoot: g.root, Path: path, Branch: branch, Setup: setup}, &out)
	return out.Preview, err
}

func (g gitService) CreateWorktreeReviewed(ctx context.Context, branch, path, token string, setup []string) (gitrepo.Worktree, error) {
	var out coreprotocol.GitCreateWorktreeResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitCreateWorktree, &coreprotocol.GitCreateWorktreeRequest{RepositoryRoot: g.root, Path: path, Branch: branch, Token: token, Setup: setup}, &out)
	// A failed receipt cleanup cannot change a known setup failure into
	// success. Never infer a partial result after a lost response.
	if out.SetupProblem != nil {
		uncertain, ok := errors.AsType[*coreclient.UncertainError](err)
		if err == nil || ok && uncertain.ResultKnown && uncertain.ResultFault == nil {
			return out.Worktree, out.SetupProblem
		}
	}
	return out.Worktree, err
}

func (g gitService) PreviewBranchRebase(ctx context.Context, rebase gitrepo.BranchRebase) (gitrepo.BranchRebasePreview, error) {
	var out coreprotocol.GitPreviewBranchRebaseResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewBranchRebase, &coreprotocol.GitPreviewBranchRebaseRequest{RepositoryRoot: g.root, Rebase: rebase}, &out)
	return out.Preview, err
}

func (g gitService) ApplyBranchRebase(ctx context.Context, rebase gitrepo.BranchRebase, token string) (gitrepo.SyncResult, error) {
	var out coreprotocol.GitApplyBranchRebaseResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitApplyBranchRebase, &coreprotocol.GitApplyBranchRebaseRequest{RepositoryRoot: g.root, Rebase: rebase, Token: token}, &out)
	return out.Sync, err
}

func (g gitService) PreviewCommitExtract(ctx context.Context, extract gitrepo.CommitExtract) (gitrepo.ExtractPreview, error) {
	var out coreprotocol.GitPreviewCommitExtractResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewCommitExtract, &coreprotocol.GitPreviewCommitExtractRequest{RepositoryRoot: g.root, Extract: extract}, &out)
	return out.Preview, err
}

func (g gitService) ApplyCommitExtract(ctx context.Context, extract gitrepo.CommitExtract, token string) (gitrepo.ExtractResult, error) {
	var out coreprotocol.GitApplyCommitExtractResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitApplyCommitExtract, &coreprotocol.GitApplyCommitExtractRequest{RepositoryRoot: g.root, Extract: extract, Token: token}, &out)
	return out.Extracted, err
}

func (g gitService) RemoteTags(ctx context.Context, remote string) ([]gitrepo.Tag, error) {
	var out coreprotocol.GitRemoteTagsResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitRemoteTags, &coreprotocol.GitRemoteTagsRequest{RepositoryRoot: g.root, Remote: remote}, &out)
	return out.Tags, err
}

func (g gitService) DeleteLocalTagReviewed(ctx context.Context, tag gitrepo.Tag) (gitrepo.DeletedTag, error) {
	var out coreprotocol.GitDeleteLocalTagReviewedResult
	err := g.w.call(ctx, coreprotocol.GitDeleteLocalTagReviewed, &coreprotocol.GitDeleteLocalTagReviewedRequest{RepositoryRoot: g.root, Tag: tag}, &out)
	return out.Deleted, err
}

func (g gitService) DeleteRemoteTagRecoverable(ctx context.Context, review gitrepo.RemoteTagDeletion) (gitrepo.DeletedTag, error) {
	var out coreprotocol.GitDeleteRemoteTagRecoverableResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitDeleteRemoteTagRecoverable, &coreprotocol.GitDeleteRemoteTagRecoverableRequest{RepositoryRoot: g.root, Review: review}, &out)
	return out.Deleted, err
}

func (g gitService) RestoreDeletedTag(ctx context.Context, deleted gitrepo.DeletedTag) error {
	return g.callRemoteTransfer(ctx, coreprotocol.GitRestoreDeletedTag, &coreprotocol.GitRestoreDeletedTagRequest{RepositoryRoot: g.root, Deleted: deleted}, &coreprotocol.Empty{})
}

func (g gitService) ListRevisionDirectory(ctx context.Context, directory gitrepo.RevisionDirectory) (gitrepo.RevisionPage, error) {
	var out coreprotocol.GitListRevisionDirectoryResult
	err := g.w.callCancellable(ctx, coreprotocol.GitListRevisionDirectory, &coreprotocol.GitListRevisionDirectoryRequest{RepositoryRoot: g.root, Directory: directory}, &out)
	return out.Page, err
}

func (g gitService) ReadSigningSettings(ctx context.Context) (gitrepo.SigningSettings, error) {
	var out coreprotocol.GitReadSigningSettingsResult
	err := g.w.callCancellable(ctx, coreprotocol.GitReadSigningSettings, &coreprotocol.GitReadSigningSettingsRequest{RepositoryRoot: g.root}, &out)
	return out.Settings, err
}

func (g gitService) ApplySigningSettings(ctx context.Context, token string, edits []gitrepo.SigningEdit) error {
	return g.w.call(ctx, coreprotocol.GitApplySigningSettings, &coreprotocol.GitApplySigningSettingsRequest{RepositoryRoot: g.root, Token: token, Edits: edits}, &coreprotocol.Empty{})
}

func (g gitService) PreviewSubmoduleUpdate(ctx context.Context) (gitrepo.SubmodulePlan, error) {
	var out coreprotocol.GitPreviewSubmoduleUpdateResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewSubmoduleUpdate, &coreprotocol.GitPreviewSubmoduleUpdateRequest{RepositoryRoot: g.root}, &out)
	return out.Plan, err
}

func (g gitService) ApplySubmoduleUpdate(ctx context.Context, plan gitrepo.SubmodulePlan) (gitrepo.SubmodulePlan, error) {
	var out coreprotocol.GitApplySubmoduleUpdateResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitApplySubmoduleUpdate, &coreprotocol.GitApplySubmoduleUpdateRequest{RepositoryRoot: g.root, Plan: plan}, &out)
	return out.Plan, err
}
