package core

import (
	"context"
	"crude/types/usertext"
	"errors"
	"strings"
	"time"

	"crude/workspace/gitrepo"
	"crude/workspace/terminalruntime"

	"crude/agent/collaboration"
	"crude/agent/memory"
	"crude/core/coreprotocol"
	"crude/core/internal/gitservice"
	"crude/core/internal/rpccall"
	"crude/types/conversation"
	"crude/types/insight"
	"crude/workspace"
)

// serviceCall prepares non-Git work for the actor's joined worker.
func serviceCall[I, O any, PI interface {
	*I
	coreprotocol.Target
}, PO interface {
	*O
	coreprotocol.Value
}](request coreprotocol.Request, run func(context.Context, I) (O, error)) (func(context.Context) coreprotocol.Response, bool) {
	return rpccall.Bind[I, O, PI, PO](request, run, nil)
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
	if run, known := a.prepareNotebookKernels(request, root); known {
		return run, true
	}
	ws, git := a.ws, a.ws.Git
	if root != ws.RootPath {
		git = gitrepo.New(root)
		// Discard's recovery owner is currently logical-root scoped. Do not
		// substitute raw Git discard and lose its mandatory safety receipt.
		if request.Method == coreprotocol.PreviewGitDiscard || request.Method == coreprotocol.DiscardGitReviewed || request.Method == coreprotocol.DiscardGitHunk || request.Method == coreprotocol.ResolveGitConflict || request.Method == coreprotocol.GitApplySimpleConflicts {
			return func(context.Context) coreprotocol.Response {
				return rpccall.Fault(request, "unavailable", "isolated Git discard requires an execution-root Local History adapter")
			}, true
		}
	}
	if run, known := gitservice.Prepare(request, git, root, canSelectGit); known {
		return run, true
	}
	var store *memory.Store
	if ws.WorkspaceDB != nil {
		store = ws.WorkspaceDB.Memory
	}
	board := ws.Collaboration
	switch request.Method {
	case coreprotocol.ReadChatHistory:
		if root != ws.RootPath {
			return func(context.Context) coreprotocol.Response {
				return rpccall.FaultOf(request, "unavailable", usertext.InputError("Chat history belongs to the attached workspace."))
			}, true
		}
		return a.prepareChatHistory(request)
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
	case coreprotocol.GitListWorktrees, coreprotocol.GitPreviewWorktree, coreprotocol.GitCreateWorktree, coreprotocol.GitExportPatch, coreprotocol.GitCheckPatch, coreprotocol.GitApplyPatch:
		return gitWorktreeActionsServiceReply(request, ws, git, canSelectGit)
	case coreprotocol.GitReviewWorktreeAction, coreprotocol.GitApplyWorktreeAction:
		return gitWorktreeManageServiceReply(request, ws, git, canSelectGit)
	case coreprotocol.GitPreviewShelf, coreprotocol.GitCreateShelf, coreprotocol.GitListShelves, coreprotocol.GitPreviewUnshelf, coreprotocol.GitRestoreShelf:
		return gitShelfServiceReply(request, ws, git, canSelectGit)
	case coreprotocol.GitApplyUndo, coreprotocol.GitApplyCommitExtract, coreprotocol.GitApplySubmoduleUpdate:
		return gitRewriteServiceReply(request, ws, git, canSelectGit)
	case coreprotocol.GitStartBisect, coreprotocol.GitReadBisect, coreprotocol.GitMarkBisect, coreprotocol.GitUndoBisect, coreprotocol.GitStopBisect, coreprotocol.GitRunBisectStep:
		return gitservice.PrepareBisect(request, git, canSelectGit, func() bool { return ws.EffectiveAnalysisSettings().Trusted() })
	case coreprotocol.GitApplyIgnore:
		docs := ws.LiveDocuments
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitIgnoreRequest) (coreprotocol.Empty, error) {
			service, err := gitservice.ResolveRepository(ctx, git, in.Preview.Root, canSelectGit)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, gitrepo.ApplyIgnore(ctx, service, docs.HistoryMutationGuard(), in.Preview)
		})
	case coreprotocol.GitCreateRepository:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitCreateRepositoryRequest) (coreprotocol.GitCreateRepositoryResult, error) {
			if !canSelectGit {
				return coreprotocol.GitCreateRepositoryResult{}, gitservice.ErrCheckoutAuthority
			}
			created, err := ws.CreateGitRepository(ctx, in.Setup)
			return coreprotocol.GitCreateRepositoryResult{Root: created}, err
		})
	case coreprotocol.PreviewGitDiscard:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.PreviewGitDiscardRequest) (coreprotocol.PreviewGitDiscardResult, error) {
			if in.RepositoryRoot == "" {
				value, err := ws.PreviewGitDiscard(ctx, in.Change)
				return coreprotocol.PreviewGitDiscardResult{Preview: value}, err
			}
			git, err := gitservice.ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.PreviewGitDiscardResult{}, err
			}
			value, err := ws.PreviewGitDiscardFor(ctx, git, in.Change)
			return coreprotocol.PreviewGitDiscardResult{Preview: value}, err
		})
	case coreprotocol.DiscardGitReviewed:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.DiscardGitReviewedRequest) (coreprotocol.DiscardGitReviewedResult, error) {
			if in.RepositoryRoot == "" {
				value, err := ws.DiscardGitReviewed(ctx, in.Preview)
				return coreprotocol.DiscardGitReviewedResult{SafetyID: value}, err
			}
			git, err := gitservice.ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.DiscardGitReviewedResult{}, err
			}
			value, err := ws.DiscardGitReviewedFor(ctx, git, in.Preview)
			return coreprotocol.DiscardGitReviewedResult{SafetyID: value}, err
		})
	case coreprotocol.DiscardGitHunk:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.DiscardGitHunkRequest) (coreprotocol.DiscardGitHunkResult, error) {
			if in.RepositoryRoot == "" {
				value, err := ws.DiscardGitHunk(ctx, in.Comparison, in.Hunk)
				return coreprotocol.DiscardGitHunkResult{SafetyID: value}, err
			}
			git, err := gitservice.ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.DiscardGitHunkResult{}, err
			}
			value, err := ws.DiscardGitHunkFor(ctx, git, in.Comparison, in.Hunk)
			return coreprotocol.DiscardGitHunkResult{SafetyID: value}, err
		})
	case coreprotocol.GitPreviewSimpleConflicts, coreprotocol.GitApplySimpleConflicts:
		history, docs := ws.LocalHistory, ws.LiveDocuments
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitSimpleConflictsRequest) (coreprotocol.GitSimpleConflictsResult, error) {
			service, err := gitservice.ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
			if err != nil {
				return coreprotocol.GitSimpleConflictsResult{}, err
			}
			var result coreprotocol.GitSimpleConflictsResult
			if request.Method == coreprotocol.GitPreviewSimpleConflicts {
				result.View, err = service.PreviewSimpleConflicts(ctx)
			} else {
				result.View, err = service.ApplySimpleConflicts(ctx, history, docs.HistoryMutationGuard(), in.Reviewed)
			}
			return result, err
		})
	case coreprotocol.ResolveGitConflict:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.ResolveGitConflictRequest) (coreprotocol.ResolveGitConflictResult, error) {
			if in.RepositoryRoot == "" {
				value, err := ws.ResolveGitConflict(ctx, in.Path, in.Fingerprint, in.Choices)
				return coreprotocol.ResolveGitConflictResult{SafetyID: value}, err
			}
			git, err := gitservice.ResolveRepository(ctx, git, in.RepositoryRoot, canSelectGit)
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
				var text strings.Builder
				text.WriteString(strings.Join([]string{episode.ID, episode.SessionID, episode.Situation, episode.Method, episode.Outcome, episode.Conditions}, " "))
				for _, evidence := range episode.Evidence {
					text.WriteString(" ")
					text.WriteString(evidence.Summary)
					text.WriteString(" ")
					text.WriteString(evidence.MessageID)
					text.WriteString(" ")
					text.WriteString(evidence.ToolCallID)
				}
				if query == "" || strings.Contains(strings.ToLower(text.String()), query) {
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
			out.Detail, err = workspace.ReadMemory(ctx, store, in.ID)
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
			return out, store.DeleteRecords(ctx, in.Targets)
		})
	case coreprotocol.DeleteMemoryEpisode:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.DeleteMemoryEpisodeRequest) (coreprotocol.DeleteMemoryEpisodeResult, error) {
			var out coreprotocol.DeleteMemoryEpisodeResult
			if store == nil {
				return out, workspace.ErrMemoryUnavailable
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			return out, store.DeleteEpisodes(ctx, in.IDs)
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
	case coreprotocol.GitApplySimpleConflicts, coreprotocol.GitApplyIgnore, coreprotocol.GitCreateShelf, coreprotocol.GitRestoreShelf, coreprotocol.GitRestoreSwitchChanges, coreprotocol.GitCreateRepository:
		return true
	case coreprotocol.GitStartBisect, coreprotocol.GitMarkBisect, coreprotocol.GitUndoBisect, coreprotocol.GitStopBisect, coreprotocol.GitRunBisectStep:
		return true
	case coreprotocol.GitApplyUndo, coreprotocol.GitApplyBranchRebase, coreprotocol.GitApplyCommitExtract, coreprotocol.GitDeleteLocalTagReviewed, coreprotocol.GitDeleteRemoteTagRecoverable, coreprotocol.GitRestoreDeletedTag, coreprotocol.GitApplySigningSettings, coreprotocol.GitApplySubmoduleUpdate:
		return true
	case coreprotocol.GitCommitReviewed, coreprotocol.GitApplyCommitAction, coreprotocol.GitSetPushURLReviewed, coreprotocol.GitPushTagReviewed, coreprotocol.GitDeleteRemoteTag:
		return true
	case coreprotocol.GitCreateWorktree, coreprotocol.GitApplyWorktreeAction, coreprotocol.GitApplyRebasePlan, coreprotocol.GitExportPatch, coreprotocol.GitApplyPatch:
		return true
	case coreprotocol.GitCreateBranch, coreprotocol.GitRenameBranch, coreprotocol.GitDeleteBranch, coreprotocol.GitRestoreBranch,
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

// writesFiles reports a request that changes files of the project.
func writesFiles(method string) bool {
	switch method {
	case coreprotocol.FilesCreate, coreprotocol.FilesCreateFolder, coreprotocol.FilesRename, coreprotocol.FilesCopy, coreprotocol.FilesImport,
		coreprotocol.FilesDelete, coreprotocol.FilesEdit, coreprotocol.ReviewedEditApply, coreprotocol.HistoryApply, coreprotocol.ClientFilesSplice,
		coreprotocol.DocumentSave, coreprotocol.DocumentSaveUntitled, coreprotocol.DocumentSnapshotSave:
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
	if writesFiles(request.Method) {
		// The change can be in a folder that nobody shows, and the system can
		// lose its report. A refused change can still have done a part.
		a.queueState(coreprotocol.TopicGit)
	}
	if request.Method == coreprotocol.AgentPlanSettle {
		var in coreprotocol.AgentPlanSettleRequest
		if rpccall.DecodeRequest(request, &in) == nil {
			// A refused handoff can still leave a recorded check for the original destination.
			a.changed([]string{in.AgentID})
			if in.Settle.Action != conversation.PlanReviewFeedback && result.Error == nil {
				a.enqueuePlanInvestigationCleanup(in.AgentID)
			}
		}
		return
	}
	// Session controls are state every shell paints.
	if result.Error == nil {
		switch request.Method {
		case coreprotocol.AgentReview:
			var in coreprotocol.AgentReviewRequest
			if rpccall.DecodeRequest(request, &in) == nil {
				if root := a.ws.AgentMgr.OrchestratorFor(in.AgentID); root != nil {
					a.changed([]string{root.ID})
				}
			}
		case coreprotocol.ShellAccess:
			var in coreprotocol.ShellAccessRequest
			if rpccall.DecodeRequest(request, &in) == nil && in.Decision.AgentID != "" {
				a.changed([]string{in.Decision.AgentID})
			}
			var info terminalruntime.Info
			if decode(result.Payload, &info) == nil && info.ID != "" {
				a.broadcast(coreprotocol.Change{Terminals: []string{info.ID}})
			}
		case coreprotocol.AgentPlanMode:
			var in coreprotocol.AgentPlanModeRequest
			if rpccall.DecodeRequest(request, &in) == nil {
				a.changed([]string{in.AgentID})
				var settled coreprotocol.BoolResult
				if !in.Enabled && decode(result.Payload, &settled) == nil && settled.OK {
					a.enqueuePlanInvestigationCleanup(in.AgentID)
				}
			}
		case coreprotocol.AgentPlanComment:
			var in coreprotocol.AgentPlanCommentRequest
			if rpccall.DecodeRequest(request, &in) == nil {
				a.changed([]string{in.AgentID})
			}
		case coreprotocol.AgentGoal:
			var in coreprotocol.AgentGoalRequest
			if rpccall.DecodeRequest(request, &in) == nil {
				a.changed([]string{in.AgentID})
			}
		case coreprotocol.AgentLoop:
			var in coreprotocol.AgentLoopRequest
			if rpccall.DecodeRequest(request, &in) == nil {
				a.changed([]string{in.AgentID})
			}
		}
	}
}
