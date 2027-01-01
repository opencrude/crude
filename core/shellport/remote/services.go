package remote

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"crude/types/usertext"
	"crude/workspace/fileops"
	"crude/workspace/gitrepo"

	"crude/agent/memory"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	captypes "crude/types/capability"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/fileio"
	"crude/workspace/localhistory"
)

// ---- Source control -------------------------------------------------------

// gitService adapts the typed Git requests. Every method is already invoked
// from a command goroutine by the shell.
type gitService struct {
	w    *Workspace
	root string
}

var _ shellport.GitService = gitService{}
var _ shellport.GitRepositories = (*Workspace)(nil)

func (g gitService) client() *coreclient.GitService {
	client, id := g.w.conn()
	return coreclient.NewGitService(client, id).Repository(g.root)
}

func (g gitService) AnnotateFile(ctx context.Context, absPath, content string) (gitrepo.FileAnnotation, error) {
	return g.client().AnnotateFile(ctx, absPath, content)
}
func (g gitService) Fetch(ctx context.Context) error { return g.client().Fetch(ctx) }
func (g gitService) LFS(ctx context.Context, operation string, paths ...string) error {
	return g.w.callCancellable(ctx, coreprotocol.GitLFS, &coreprotocol.GitLFSRequest{RepositoryRoot: g.root, Operation: operation, Paths: paths}, &coreprotocol.Empty{})
}
func (g gitService) FetchFullHistory(ctx context.Context) error {
	return g.client().FetchFullHistory(ctx)
}

func (g gitService) Pull(ctx context.Context) (gitrepo.SyncResult, error) {
	return g.client().Pull(ctx)
}
func (g gitService) Merge(ctx context.Context, ref string) (gitrepo.SyncResult, error) {
	return g.client().Merge(ctx, ref)
}

// MergeWithStrategy applies a reviewed integration choice on the selected host.
func (g gitService) MergeWithStrategy(ctx context.Context, ref string, strategy gitrepo.PullStrategy) (gitrepo.SyncResult, error) {
	return g.client().MergeWithStrategy(ctx, ref, strategy)
}
func (g gitService) Push(ctx context.Context) error           { return g.client().Push(ctx) }
func (g gitService) AbortOperation(ctx context.Context) error { return g.client().AbortOperation(ctx) }
func (g gitService) ContinueOperation(ctx context.Context) error {
	return g.client().ContinueOperation(ctx)
}
func (g gitService) ConflictFile(ctx context.Context, path string) (gitrepo.ConflictFile, error) {
	return g.client().ConflictFile(ctx, path)
}
func (g gitService) Checkout(ctx context.Context, branch string) error {
	return g.client().Checkout(ctx, branch)
}

// ReviewSwitchChanges reads the selected worktree's exact preimage on the core.
func (g gitService) ReviewSwitchChanges(ctx context.Context, changes []gitrepo.Change) (string, error) {
	var out coreprotocol.GitSwitchChangesResult
	err := g.w.callCancellable(ctx, coreprotocol.GitReviewSwitchChanges, &coreprotocol.GitCompareChangesRequest{RepositoryRoot: g.root, Changes: changes}, &out)
	return out.Token, err
}

// SwitchReviewed sends both reviewed branch tips to the owning worktree.
func (g gitService) SwitchReviewed(ctx context.Context, plan gitrepo.BranchSwitch) (string, error) {
	var out coreprotocol.GitCheckoutResult
	err := g.w.callCancellable(ctx, coreprotocol.GitCheckout, &coreprotocol.GitCheckoutRequest{
		RepositoryRoot: g.root, Reviewed: &plan,
	}, &out)
	return out.Stash, err
}

// RestoreSwitchChanges applies an exact stash only at the expected checkout.
func (g gitService) RestoreSwitchChanges(ctx context.Context, plan gitrepo.BranchSwitch, stash string) error {
	return g.w.callCancellable(ctx, coreprotocol.GitRestoreSwitchChanges, &coreprotocol.GitRestoreSwitchRequest{
		RepositoryRoot: g.root, Plan: plan, Stash: stash,
	}, &coreprotocol.Empty{})
}
func (g gitService) CommitStaged(ctx context.Context, expected []string, message string) error {
	return g.client().CommitStaged(ctx, expected, message)
}
func (g gitService) CompareChanges(ctx context.Context, changes []gitrepo.Change) ([]gitrepo.ChangeComparison, error) {
	return g.client().CompareChanges(ctx, changes)
}
func (g gitService) InspectCommit(ctx context.Context, hash string) (gitrepo.CommitEvidence, error) {
	return g.client().InspectCommit(ctx, hash)
}
func (g gitService) Snapshot(ctx context.Context) (gitrepo.Snapshot, error) {
	// Refresh, fallback reconciliation and post-mutation reads must observe
	// the core's repository now, not the last topic value applied by this UI.
	// The response is immutable evidence; only Update installs presentation.
	return g.client().Snapshot(ctx)
}
func (g gitService) Stage(ctx context.Context, paths ...string) error {
	return g.w.call(ctx, coreprotocol.GitStagePaths, &coreprotocol.GitPathsRequest{RepositoryRoot: g.root, Paths: paths}, &coreprotocol.BoolResult{})
}
func (g gitService) Unstage(ctx context.Context, paths ...string) error {
	return g.w.call(ctx, coreprotocol.GitUnstagePaths, &coreprotocol.GitPathsRequest{RepositoryRoot: g.root, Paths: paths}, &coreprotocol.BoolResult{})
}
func (g gitService) StageHunk(ctx context.Context, comparison gitrepo.Comparison, hunk gitrepo.HunkRange) error {
	return g.client().StageHunk(ctx, comparison, hunk)
}
func (g gitService) StageReviewed(ctx context.Context, comparison gitrepo.Comparison) error {
	return g.client().StageReviewed(ctx, comparison)
}
func (g gitService) UnstageHunk(ctx context.Context, comparison gitrepo.Comparison, hunk gitrepo.HunkRange) error {
	return g.client().UnstageHunk(ctx, comparison, hunk)
}
func (g gitService) UnstageReviewed(ctx context.Context, comparison gitrepo.Comparison) error {
	return g.client().UnstageReviewed(ctx, comparison)
}

func (w *Workspace) Git() shellport.GitService       { return gitService{w: w} }
func (w *Workspace) EnsureGit() shellport.GitService { return gitService{w: w} }

// Repositories lists worktrees on the connected core, not the shell host.
func (w *Workspace) Repositories(ctx context.Context) ([]string, error) {
	var out coreprotocol.GitRepositoriesResult
	err := w.callCancellable(ctx, coreprotocol.GitRepositories, coreprotocol.GitRepositoriesRequest{}, &out)
	return out.Roots, err
}

// RepositorySummaries reads worktree names, paths and branches on the core host.
func (w *Workspace) RepositorySummaries(ctx context.Context) ([]gitrepo.RepositorySummary, error) {
	var out coreprotocol.GitRepositoriesResult
	err := w.callCancellable(ctx, coreprotocol.GitRepositories, coreprotocol.GitRepositoriesRequest{IncludeSummary: true}, &out)
	return out.Summaries, err
}

// CreateGitRepository waits for the original core job, including on cancellation.
func (w *Workspace) CreateGitRepository(ctx context.Context, setup gitrepo.Setup) (string, error) {
	var out coreprotocol.GitCreateRepositoryResult
	err := w.callCancellable(ctx, coreprotocol.GitCreateRepository, &coreprotocol.GitCreateRepositoryRequest{Setup: setup}, &out)
	return out.Root, err
}

// CommonLocalBranches reads all selected branch sets in a single core request.
func (w *Workspace) CommonLocalBranches(ctx context.Context, roots []string) ([]string, error) {
	var out coreprotocol.GitCommonBranchesResult
	err := w.callCancellable(ctx, coreprotocol.GitCommonLocalBranches, &coreprotocol.GitCommonBranchesRequest{Roots: roots}, &out)
	return out.Names, err
}

// FileLFS reads the effective filter and exact worktree on the connected host.
func (w *Workspace) FileLFS(ctx context.Context, path string) (string, bool, error) {
	var out coreprotocol.GitRepositoryForPathResult
	err := w.callCancellable(ctx, coreprotocol.GitRepositoryForPath, &coreprotocol.GitRepositoryForPathRequest{Path: path, CheckLFS: true}, &out)
	return out.Root, out.Tracked, err
}

// GitRepositoryForPath reads exact path ownership on the core host.
func (w *Workspace) GitRepositoryForPath(ctx context.Context, path string) (string, error) {
	var out coreprotocol.GitRepositoryForPathResult
	err := w.callCancellable(ctx, coreprotocol.GitRepositoryForPath, &coreprotocol.GitRepositoryForPathRequest{Path: path}, &out)
	return out.Root, err
}

func (g gitService) ReviewCommit(ctx context.Context) (gitrepo.CommitReview, error) {
	var out coreprotocol.GitReviewCommitResult
	err := g.w.callCancellable(ctx, coreprotocol.GitReviewCommit, &coreprotocol.GitReviewCommitRequest{RepositoryRoot: g.root}, &out)
	return out.Review, err
}

// CommitMessageSeed reads the template on the Git host, not the shell host.
func (g gitService) CommitMessageSeed(ctx context.Context) (string, error) {
	var out coreprotocol.GitMessageSeedResult
	err := g.w.callCancellable(ctx, coreprotocol.GitCommitMessageSeed, &coreprotocol.GitRefListRequest{RepositoryRoot: g.root}, &out)
	return out.Message, err
}

func (g gitService) CommitReviewed(ctx context.Context, expected []string, message, fingerprint string, options gitrepo.CommitOptions) error {
	return g.w.callCancellable(ctx, coreprotocol.GitCommitReviewed, &coreprotocol.GitCommitReviewedRequest{RepositoryRoot: g.root, Expected: expected, Message: message, Fingerprint: fingerprint, Options: options}, &coreprotocol.Empty{})
}

// GitRepository returns a facade that carries the explicit worktree on every request.
func (w *Workspace) GitRepository(root string) shellport.GitService {
	return gitService{w: w, root: root}
}

// ResolveGitRepository binds requests to the root. The core validates it on use.
func (w *Workspace) ResolveGitRepository(root string) (shellport.GitService, error) {
	return w.GitRepository(root), nil
}

// PreviewGitDiscard reviews a tracked change in the default repository.
func (w *Workspace) PreviewGitDiscard(ctx context.Context, change gitrepo.Change) (gitrepo.DiscardPreview, error) {
	return w.PreviewGitDiscardAt(ctx, "", change)
}

// PreviewGitDiscardAt sends the selected worktree to the connected recovery owner.
func (w *Workspace) PreviewGitDiscardAt(ctx context.Context, root string, change gitrepo.Change) (gitrepo.DiscardPreview, error) {
	return (gitService{w: w, root: root}).client().PreviewGitDiscard(ctx, change)
}

// DiscardGitReviewed discards a reviewed change in the default repository.
func (w *Workspace) DiscardGitReviewed(ctx context.Context, preview gitrepo.DiscardPreview) (string, error) {
	return w.DiscardGitReviewedAt(ctx, "", preview)
}

// DiscardGitReviewedAt sends the selected worktree to the connected recovery owner.
func (w *Workspace) DiscardGitReviewedAt(ctx context.Context, root string, preview gitrepo.DiscardPreview) (string, error) {
	return (gitService{w: w, root: root}).client().DiscardGitReviewed(ctx, preview)
}

// DiscardGitHunk discards one reviewed hunk in the default repository.
func (w *Workspace) DiscardGitHunk(ctx context.Context, comparison gitrepo.Comparison, hunk gitrepo.HunkRange) (string, error) {
	return w.DiscardGitHunkAt(ctx, "", comparison, hunk)
}

// DiscardGitHunkAt sends the selected worktree to the connected recovery owner.
func (w *Workspace) DiscardGitHunkAt(ctx context.Context, root string, comparison gitrepo.Comparison, hunk gitrepo.HunkRange) (string, error) {
	return (gitService{w: w, root: root}).client().DiscardGitHunk(ctx, comparison, hunk)
}

// ResolveGitConflict submits a reviewed conflict resolution in the default repository.
func (w *Workspace) ResolveGitConflict(ctx context.Context, path, fingerprint string, choices []gitrepo.ConflictChoice) (string, error) {
	return w.ResolveGitConflictAt(ctx, "", path, fingerprint, choices)
}

// ResolveGitConflictAt sends the selected worktree to the connected recovery owner.
func (w *Workspace) ResolveGitConflictAt(ctx context.Context, root string, path, fingerprint string, choices []gitrepo.ConflictChoice) (string, error) {
	return (gitService{w: w, root: root}).client().ResolveGitConflict(ctx, path, fingerprint, choices)
}

// commitWriter generates through the core's Errand role, streaming the draft
// as request-scoped progress to this shell only.
type commitWriter struct {
	w    *Workspace
	root string
}

func (w *Workspace) PrepareCommitMessageWriter() (shellport.CommitMessageWriter, error) {
	return w.PrepareCommitMessageWriterAt("")
}

// PrepareCommitMessageWriterAt binds the draft to the selected worktree.
func (w *Workspace) PrepareCommitMessageWriterAt(root string) (shellport.CommitMessageWriter, error) {
	return commitWriter{w: w, root: root}, nil
}

func (c commitWriter) Write(ctx context.Context, stage []string, emit func(string)) (string, error) {
	var sent strings.Builder
	var mu sync.Mutex
	progress := func(text string) {
		mu.Lock()
		defer mu.Unlock()
		if emit != nil && strings.HasPrefix(text, sent.String()) && len(text) > sent.Len() {
			emit(text[sent.Len():])
			sent.Reset()
			sent.WriteString(text)
		}
	}
	var out coreprotocol.CommitMessageResult
	err := c.w.callWithProgress(ctx, coreprotocol.GitCommitMessage, &coreprotocol.CommitMessageRequest{RepositoryRoot: c.root, Stage: stage}, &out, progress)
	if failure, ok := errors.AsType[*coreprotocol.Fault](err); ok {
		if failure.Code == "git_no_changes" {
			return "", workspace.ErrGitNoChanges
		}
		return "", &coreprotocol.Fault{Message: failure.Message, Reason: failure.UserText()}
	}
	return out.Message, err
}

// ReviewGit asks the attached core to explain a read-only selection.
func (w *Workspace) ReviewGit(ctx context.Context, root string, in workspace.GitHelpRequest) (workspace.GitHelpResult, error) {
	var out coreprotocol.GitExplainResult
	err := w.callCancellable(ctx, coreprotocol.GitExplain, &coreprotocol.GitExplainRequest{RepositoryRoot: root, Selection: in}, &out)
	return out.Answer, err
}

// ---- Local History --------------------------------------------------------

type historyStore struct{ w *Workspace }

var _ shellport.LocalHistoryStore = historyStore{}
var _ shellport.LocalHistoryService = historyStore{}

func (h historyStore) svc() *coreclient.HistoryService { return h.w.rpc().History() }

func (h historyStore) AgentReceipts(ctx context.Context, q localhistory.AgentReceiptQuery) (localhistory.RunChangePage, error) {
	var out coreprotocol.AgentReceiptResult
	err := h.w.call(ctx, coreprotocol.HistoryAgentReceipts, &coreprotocol.AgentReceiptRequest{Query: q}, &out)
	return out.Page, err
}
func (h historyStore) Events(ctx context.Context, path string) ([]localhistory.Event, error) {
	var out coreprotocol.HistoryEventsResult
	err := h.w.call(ctx, coreprotocol.HistoryEvents, &coreprotocol.HistoryEventsRequest{Path: path}, &out)
	return out.Events, err
}
func (h historyStore) EventChanges(ctx context.Context, q localhistory.EventQuery) (localhistory.EventPage, error) {
	var out coreprotocol.HistoryEventChangesResult
	err := h.w.call(ctx, coreprotocol.HistoryEventChanges, &coreprotocol.HistoryEventChangesRequest{Query: q}, &out)
	return out.Page, err
}
func (h historyStore) FileHistory(path string, limit int) ([]localhistory.SnapshotRecord, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return h.svc().FileHistory(ctx, path, limit)
}
func (h historyStore) PlanRestore(ctx context.Context, id string, opts localhistory.SnapshotOptions) (localhistory.RestorePlan, error) {
	return h.svc().PlanRestore(ctx, id, opts)
}
func (h historyStore) PlanRestorePaths(ctx context.Context, id string, opts localhistory.SnapshotOptions, paths []string) (localhistory.RestorePlan, error) {
	return h.svc().PlanRestorePaths(ctx, id, opts, paths)
}
func (h historyStore) Prune(ctx context.Context, policy localhistory.RetentionPolicy) (localhistory.PruneResult, error) {
	return h.svc().Prune(ctx, policy)
}

// Root is the core's history location; a connected shell never opens it.
func (h historyStore) Root() string { return "" }

func (h historyStore) SnapshotIfChanged(ctx context.Context, opts localhistory.SnapshotOptions) (localhistory.Manifest, bool, error) {
	manifest, err := h.svc().Capture(ctx, opts)
	return manifest, err == nil && manifest.ID != "", err
}
func (h historyStore) Stats() (localhistory.Stats, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return h.svc().Stats(ctx)
}
func (h historyStore) Timeline(limit int) ([]localhistory.SnapshotRecord, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return h.svc().Timeline(ctx, limit)
}
func (h historyStore) VerifyAll(ctx context.Context) error { return h.svc().VerifyAll(ctx) }

func (h historyStore) AgentUndoableScopes(sessionID, agentID string) ([]localhistory.MessageScope, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var out coreprotocol.UndoScopesResult
	err := h.w.call(ctx, coreprotocol.HistoryUndoScopes, coreprotocol.UndoScopesRequest{SessionID: sessionID, AgentID: agentID}, &out)
	return out.Scopes, err
}
func (h historyStore) PlanAgentRestore(ctx context.Context, sessionID, messageID, agentID string) (localhistory.RestorePlan, error) {
	return h.svc().PlanAgentRestore(ctx, sessionID, messageID, agentID)
}
func (h historyStore) PlanMessageRestore(ctx context.Context, sessionID, messageID string) (localhistory.RestorePlan, error) {
	return h.svc().PlanMessageRestore(ctx, sessionID, messageID)
}

func (w *Workspace) LocalHistory() shellport.LocalHistoryStore     { return historyStore{w: w} }
func (w *Workspace) HistoryService() shellport.LocalHistoryService { return historyStore{w: w} }

func (w *Workspace) ApplyHistoryRestoreChoices(ctx context.Context, planID string, choices []localhistory.RestoreChoice) (localhistory.RestoreResult, error) {
	return w.rpc().History().ApplyRestoreChoices(ctx, planID, choices)
}

func (w *Workspace) HistoryRestoreReceipt(ctx context.Context, id string) (coreprotocol.Receipt, error) {
	var out coreprotocol.Receipt
	err := w.call(ctx, coreprotocol.GetReceipt, &coreprotocol.ReceiptRequest{RequestID: id}, &out)
	if err == nil && (out.RequestID != id || out.WorkspaceID != w.WorkspaceID() || out.Method != coreprotocol.HistoryApply) {
		err = errors.New("original restore receipt identity does not match this workspace")
	}
	return out, err
}

// ---- Memory and board -----------------------------------------------------

type memoryStore struct{ w *Workspace }

var _ shellport.MemoryStore = memoryStore{}

func (m memoryStore) SearchMemoryEpisodes(ctx context.Context, query string, limit int) ([]memory.Episode, error) {
	return m.w.rpc().SearchMemoryEpisodes(ctx, query, limit)
}
func (m memoryStore) SearchMemories(ctx context.Context, query memory.ListQuery) ([]memory.ScoredRecord, error) {
	return m.w.rpc().SearchMemories(ctx, query)
}
func (m memoryStore) InspectMemory(ctx context.Context, id string) (workspace.MemoryDetail, error) {
	return m.w.rpc().InspectMemory(ctx, id)
}
func (m memoryStore) PinMemory(ctx context.Context, id string, expectedRevision int64, pinned bool) error {
	return m.w.rpc().PinMemory(ctx, id, expectedRevision, pinned)
}
func (m memoryStore) DeleteMemory(ctx context.Context, targets []memory.RevisionRef) error {
	return m.w.rpc().DeleteMemory(ctx, targets)
}
func (m memoryStore) DeleteMemoryEpisode(ctx context.Context, ids []string) error {
	return m.w.rpc().DeleteMemoryEpisode(ctx, ids)
}
func (m memoryStore) CorrectMemory(ctx context.Context, replacement memory.Record) (memory.Record, error) {
	return m.w.rpc().CorrectMemory(ctx, replacement)
}

func (w *Workspace) SearchMemoryEpisodes(ctx context.Context, query string, limit int) ([]memory.Episode, error) {
	return memoryStore{w: w}.SearchMemoryEpisodes(ctx, query, limit)
}
func (w *Workspace) SearchMemories(ctx context.Context, query memory.ListQuery) ([]memory.ScoredRecord, error) {
	return memoryStore{w: w}.SearchMemories(ctx, query)
}
func (w *Workspace) InspectMemory(ctx context.Context, id string) (workspace.MemoryDetail, error) {
	return memoryStore{w: w}.InspectMemory(ctx, id)
}
func (w *Workspace) PinMemory(ctx context.Context, id string, expectedRevision int64, pinned bool) error {
	return memoryStore{w: w}.PinMemory(ctx, id, expectedRevision, pinned)
}

// DeleteMemory removes the reviewed revisions as one transaction in this attachment.
func (w *Workspace) DeleteMemory(ctx context.Context, targets []memory.RevisionRef) error {
	return memoryStore{w: w}.DeleteMemory(ctx, targets)
}

// DeleteMemoryEpisode removes the selected episode IDs from this attachment.
func (w *Workspace) DeleteMemoryEpisode(ctx context.Context, ids []string) error {
	return memoryStore{w: w}.DeleteMemoryEpisode(ctx, ids)
}
func (w *Workspace) CorrectMemory(ctx context.Context, replacement memory.Record) (memory.Record, error) {
	return memoryStore{w: w}.CorrectMemory(ctx, replacement)
}

// BindMemory pins memory requests to this attachment.
func (w *Workspace) BindMemory() shellport.MemoryStore { return memoryStore{w: w} }

func (w *Workspace) BoardSnapshot(ctx context.Context, query, thread string, since, snapshot int64) (workspace.BoardSnapshot, error) {
	// Explicit filtered and historical pages are resource reads, not replica
	// refreshes. Only the latest default page belongs to the pushed state topic.
	if query != "" || thread != "" || since != 0 || snapshot != 0 {
		return w.rpc().BoardSnapshot(ctx, query, thread, since, snapshot)
	}
	w.auxMu.RLock()
	value := w.boardState
	stateErr := w.boardError
	w.auxMu.RUnlock()
	if value == nil {
		if stateErr != nil {
			return workspace.BoardSnapshot{}, stateErr
		}
		return workspace.BoardSnapshot{}, shellport.ErrBoardPending
	}
	var out coreprotocol.BoardSnapshotResult
	body, err := coreprotocol.Marshal(value)
	if err == nil {
		err = coreprotocol.Decode(body, &out)
	}
	return out.Snapshot, err
}
func (w *Workspace) MarkBoardRead(ctx context.Context, through int64) error {
	return w.rpc().MarkBoardRead(ctx, through)
}

// ---- Capabilities ---------------------------------------------------------

func (w *Workspace) CapabilityRuntimeSnapshot(ctx context.Context) (captypes.Snapshot, error) {
	w.capabilities.mu.Lock()
	digest, known := w.capabilities.digest, w.capabilities.body
	w.capabilities.mu.Unlock()
	result, err := w.rpc().CapabilityRuntimeSnapshot(ctx, digest)
	if err != nil {
		return captypes.Snapshot{}, err
	}
	if result.Unchanged {
		// Every caller gets its own copy: an editor changes it in place.
		result = coreprotocol.CapabilityResult{}
		err = coreprotocol.Decode(known, &result)
		return editableCapabilitySnapshot(result), err
	}
	body, err := coreprotocol.Marshal(&result)
	if err != nil {
		return captypes.Snapshot{}, err
	}
	w.capabilities.mu.Lock()
	w.capabilities.digest, w.capabilities.body = result.Digest, body
	w.capabilities.mu.Unlock()
	return editableCapabilitySnapshot(result), nil
}

// capabilityObservation is the last runtime observation. The core sends it
// again only when it changed.
type capabilityObservation struct {
	mu     sync.Mutex
	digest string
	body   []byte
}

func (w *Workspace) CapabilitySnapshot(ctx context.Context) (captypes.Snapshot, error) {
	result, err := w.rpc().CapabilitySnapshot(ctx)
	return editableCapabilitySnapshot(result), err
}

func editableCapabilitySnapshot(result coreprotocol.CapabilityResult) captypes.Snapshot {
	markStoredConnections(result.Snapshot.Settings, result.ConnectionSecretFields)
	return result.Snapshot
}

// CapabilityAction converts edited connection/source values into write-only
// updates against the replica the edit started from.
func (w *Workspace) CapabilityAction(ctx context.Context, action captypes.Action) (captypes.Snapshot, []captypes.Entry, string, error) {
	request := coreprotocol.CapabilityActionRequest{Action: action}
	if action.Connection != nil && (action.Operation == "save-connection" || action.Operation == "test") {
		conn := *action.Connection
		request.ConnectionSecrets = connectionSecrets(conn, w.capabilityBase(action.Scope).Connections[conn.ID])
		conn.Args, conn.Environment, conn.Headers, conn.SecretRefs, conn.CredentialRef = nil, nil, nil, nil, ""
		conn.URL = ""
		request.Action.Connection = &conn
	}
	if action.Source != nil && action.Operation == "save-source" {
		source := *action.Source
		if before, ok := w.capabilityBase(action.Scope).Sources[source.ID]; ok && before.Location == source.Location {
			request.SourceLocation.Keep = true
		} else {
			location := source.Location
			request.SourceLocation.Value = &location
		}
		source.Location = ""
		request.Action.Source = &source
	}
	result, err := w.rpc().CapabilityAction(ctx, request)
	if err != nil {
		if failure, ok := errors.AsType[*coreprotocol.Fault](err); ok && failure.Code == "capability_failed" {
			// The core prepared this explanation for the user. Fault codes
			// identify RPC failures and do not belong in Settings.
			err = usertext.InputError(failure.UserText())
		}
		return captypes.Snapshot{}, nil, "", err
	}
	w.refreshSettings()
	return editableCapabilitySnapshot(result), result.Entries, result.Content, nil
}

// The installed wire projection is immutable. Match public endpoint and source
// URLs against the same layer the core will use for Keep.
func (w *Workspace) capabilityBase(scope captypes.Scope) captypes.Settings {
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	if scope == captypes.ScopeApplication {
		return w.settings.current.fetch.Application.Capabilities
	}
	return w.settings.current.fetch.Effective.Capabilities
}

func connectionSecrets(conn, before captypes.ConnectionConfig) coreprotocol.ConnectionSecretUpdates {
	var out coreprotocol.ConnectionSecretUpdates
	if before.ID != "" && conn.URL == before.URL {
		out.Endpoint.Keep = true
	} else {
		url := conn.URL
		out.Endpoint.Value = &url
	}
	// The marker belongs to the edited snapshot. A separate settings fetch
	// may be older or newer; it must never turn a marker into a replacement.
	if slices.Equal(conn.Args, storedArgs) {
		out.Args.Keep = true
	} else if len(conn.Args) != 0 {
		out.Args.Value = slices.Clone(conn.Args)
	}
	out.Environment = mapUpdate(conn.Environment)
	out.Headers = mapUpdate(conn.Headers)
	out.SecretRefs = mapUpdate(conn.SecretRefs)
	if conn.CredentialRef == StoredSecret {
		out.CredentialRef.Keep = true
	} else if conn.CredentialRef != "" {
		ref := conn.CredentialRef
		out.CredentialRef.Value = &ref
	}
	return out
}

var storedArgs = []string{StoredSecret}

// mapUpdate converts an edited stored map into a write-only update: an entry
// that still holds the stored marker keeps its stored value under its name,
// any other entry replaces or adds a value, and a missing name removes it.
func mapUpdate(value map[string]string) coreprotocol.SecretMap {
	var update coreprotocol.SecretMap
	for key, entry := range value {
		if entry == StoredSecret {
			update.KeepKeys = append(update.KeepKeys, key)
			continue
		}
		if update.Value == nil {
			update.Value = make(map[string]string, len(value))
		}
		update.Value[key] = entry
	}
	slices.Sort(update.KeepKeys)
	return update
}

// markStoredConnections installs write-only markers on a detached projection.
func markStoredConnections(caps captypes.Settings, presence map[string]coreprotocol.ConnectionSecretPresence) {
	for id, p := range presence {
		conn, ok := caps.Connections[id]
		if !ok {
			continue
		}
		if p.Args {
			conn.Args = slices.Clone(storedArgs)
		}
		if len(p.EnvironmentNames) != 0 {
			conn.Environment = setting.StoredEntries(p.EnvironmentNames)
		}
		if len(p.HeaderNames) != 0 {
			conn.Headers = setting.StoredEntries(p.HeaderNames)
		}
		if len(p.SecretRefNames) != 0 {
			conn.SecretRefs = setting.StoredEntries(p.SecretRefNames)
		}
		if p.CredentialRef {
			conn.CredentialRef = StoredSecret
		}
		caps.Connections[id] = conn
	}
}

// ---- Files and project search --------------------------------------------

func (w *Workspace) fileContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), callTimeout)
}

// CreateFile creates an empty file in the attached workspace.
func (w *Workspace) CreateFile(path string) fileops.ResultMsg {
	ctx, cancel := w.fileContext()
	defer cancel()
	return w.rpc().CreateFile(ctx, path)
}

// CreateFolder creates a folder in the attached workspace.
func (w *Workspace) CreateFolder(path string) fileops.ResultMsg {
	ctx, cancel := w.fileContext()
	defer cancel()
	return w.rpc().CreateFolder(ctx, path)
}

// RenamePath renames or moves a file or folder in the attached workspace.
func (w *Workspace) RenamePath(oldPath, newPath string) fileops.ResultMsg {
	ctx, cancel := w.fileContext()
	defer cancel()
	return w.rpc().RenamePath(ctx, oldPath, newPath)
}

// CopyPath copies a file or folder in the attached workspace.
func (w *Workspace) CopyPath(oldPath, newPath string) fileops.ResultMsg {
	ctx, cancel := w.fileContext()
	defer cancel()
	return w.rpc().CopyPath(ctx, oldPath, newPath)
}

// DeletePath deletes a file or folder through the core and reports its progress.
func (w *Workspace) DeletePath(ctx context.Context, path string, progress func(string)) fileops.ResultMsg {
	var out coreprotocol.FileOperationResult
	err := w.callCancellableWithProgress(ctx, coreprotocol.FilesDelete, coreprotocol.FilePathRequest{Path: path}, &out, progress)
	if err == nil && out.Error != nil {
		err = out.Error
	}
	return fileops.ResultMsg{Op: fileops.OpDelete, Path: path, IsDir: out.IsDir, Err: err, Detail: out.Detail}
}

// ApplyWorkspaceEdit applies a checked batch of file edits through the core.
func (w *Workspace) ApplyWorkspaceEdit(edits []fileops.Edit) fileops.ResultMsg {
	ctx, cancel := w.fileContext()
	defer cancel()
	return w.rpc().ApplyWorkspaceEdit(ctx, edits)
}

// StartProjectSearch runs a cancellable core search and publishes the shell's
// usual completion message; a newer search supersedes an older one.
func (w *Workspace) StartProjectSearch(query string, opts fileio.ProjectSearchOptions) uint64 {
	// Pin the connection at admission, without retaining a whole replica
	// receiver for every query superseded before its scan starts.
	client, id := w.conn()
	return w.search.Start(query, opts, func(ctx context.Context, query string, opts fileio.ProjectSearchOptions) ([]fileio.ProjectSearchMatch, error) {
		rpc := coreclient.WorkspaceView{Client: client, ID: id}
		return rpc.SearchProject(ctx, query, opts)
	}, w.sendContext)
}

func (w *Workspace) CancelProjectSearch() {
	w.search.Cancel()
}
