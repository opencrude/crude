package shellport

import (
	"context"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/eventbus"
	"crude/workspace/gitrepo"
	"crude/workspace/subpane"

	"crude/workspace/terminalruntime"

	"crude/agent/sessiondb"
	"crude/types/setting"
	"crude/workspace"
)

// local is the in-process Workspace: a thin delegating adapter over the real
// runtime. The core side and existing tests run through it. Method delegates
// live in local_delegates.go; this file holds the accessors and the lazy
// service constructors that cannot be written as plain delegation.
type local struct{ ws *workspace.Workspace }

var _ Workspace = (*local)(nil)

// Local adapts a concrete workspace to the shell port. The adapter is a
// pointer, so two values returned by one Local call compare equal and the
// shell may use a Workspace as an ownership token. A nil workspace yields a
// nil Workspace.
func Local(ws *workspace.Workspace) Workspace {
	if ws == nil {
		return nil
	}
	return &local{ws: ws}
}

// Unwrap returns the concrete workspace behind a Local adapter, or nil for any
// other implementation. It exists for the core side and for tests that must
// reach runtime internals; the shell never calls it.
func Unwrap(w Workspace) *workspace.Workspace {
	if l, ok := w.(*local); ok {
		return l.ws
	}
	return nil
}

func (l *local) RootPath() string                  { return l.ws.RootPath }
func (l *local) Username() string                  { return l.ws.Username }
func (l *local) StartTime() time.Time              { return l.ws.StartTime }
func (l *local) InitialSettings() setting.Settings { return l.ws.InitialSettings }
func (l *local) InitialModelName() string          { return l.ws.InitialModelName }
func (l *local) Logger() workspace.Logger          { return l.ws.Logger }

func (l *local) AgentMgr() *agentstate.Manager { return l.ws.AgentMgr }
func (l *local) PaneMgr() *subpane.PaneManager { return l.ws.PaneMgr }

func (l *local) Sessions() []*workspace.Session { return l.ws.Sessions }
func (l *local) SessionsByID() map[string]*workspace.Session {
	return l.ws.SessionsByID
}
func (l *local) SessionsByAgent() map[string]*workspace.Session {
	return l.ws.SessionsByAgent
}

func (l *local) WorkspaceDB() WorkspaceStore {
	if l.ws.WorkspaceDB == nil {
		return nil
	}
	return localWorkspaceStore{DB: l.ws.WorkspaceDB, ws: l.ws}
}

type localWorkspaceStore struct {
	*workspace.DB
	ws *workspace.Workspace
}

func (s localWorkspaceStore) ListSessions() ([]sessiondb.SessionMeta, error) {
	return s.ws.SessionRegistryReader()(context.Background())
}

func (l *local) Documents() DocumentService {
	if l.ws.Documents == nil {
		return nil
	}
	return l.ws.Documents
}

func (l *local) EnsureDocuments(bus *eventbus.Bus) DocumentService {
	return l.ws.EnsureDocumentSaves(bus)
}

func (l *local) LSPMgr() LSPService {
	if l.ws.LSPMgr == nil {
		return nil
	}
	return &localLSP{Manager: l.ws.LSPMgr}
}

func (l *local) Git() GitService {
	if l.ws.Git == nil {
		return nil
	}
	return l.ws.Git
}

func (l *local) EnsureGit() GitService {
	if l.ws.Git == nil {
		l.ws.Git = gitrepo.New(l.ws.RootPath)
	}
	return l.ws.Git
}

func (l *local) Repositories(ctx context.Context) ([]string, error) {
	return gitrepo.FindRepositories(ctx, l.ws.RootPath)
}

func (l *local) CreateGitRepository(ctx context.Context, setup gitrepo.Setup) (string, error) {
	return l.ws.CreateGitRepository(ctx, setup)
}

func (l *local) CommonLocalBranches(ctx context.Context, roots []string) ([]string, error) {
	return l.ws.Git.CommonLocalBranches(ctx, roots)
}

func (l *local) RepositorySummaries(ctx context.Context) ([]gitrepo.RepositorySummary, error) {
	return gitrepo.ListRepositories(ctx, l.ws.RootPath)
}

func (l *local) FileLFS(ctx context.Context, path string) (string, bool, error) {
	return l.ws.Git.FileLFS(ctx, path)
}

func (l *local) GitRepositoryForPath(ctx context.Context, path string) (string, error) {
	return l.ws.Git.RepositoryForPath(ctx, path)
}

func (l *local) ResolveGitRepository(root string) (GitService, error) {
	if root == "" {
		return l.Git(), nil
	}
	return l.ws.Git.Repository(root)
}

func (l *local) PreviewGitDiscardAt(ctx context.Context, root string, change gitrepo.Change) (gitrepo.DiscardPreview, error) {
	git, err := l.ws.Git.Repository(root)
	if err != nil {
		return gitrepo.DiscardPreview{}, err
	}
	return l.ws.PreviewGitDiscardFor(ctx, git, change)
}

func (l *local) DiscardGitReviewedAt(ctx context.Context, root string, preview gitrepo.DiscardPreview) (string, error) {
	git, err := l.ws.Git.Repository(root)
	if err != nil {
		return "", err
	}
	return l.ws.DiscardGitReviewedFor(ctx, git, preview)
}

func (l *local) DiscardGitHunkAt(ctx context.Context, root string, comparison gitrepo.Comparison, hunk gitrepo.HunkRange) (string, error) {
	git, err := l.ws.Git.Repository(root)
	if err != nil {
		return "", err
	}
	return l.ws.DiscardGitHunkFor(ctx, git, comparison, hunk)
}

func (l *local) ResolveGitConflictAt(ctx context.Context, root, path, fingerprint string, choices []gitrepo.ConflictChoice) (string, error) {
	git, err := l.ws.Git.Repository(root)
	if err != nil {
		return "", err
	}
	return l.ws.ResolveGitConflictFor(ctx, git, path, fingerprint, choices)
}

func (l *local) PrepareCommitMessageWriterAt(root string) (CommitMessageWriter, error) {
	writer, err := l.ws.PrepareCommitMessageWriter()
	if err != nil {
		return nil, err
	}
	return localRepositoryWriter{writer: writer, owner: l.ws.Git, root: root}, nil
}

type localRepositoryWriter struct {
	writer workspace.CommitMessageWriter
	owner  *gitrepo.Service
	root   string
}

func (w localRepositoryWriter) Write(ctx context.Context, stageAll bool, emit func(string)) (string, error) {
	git, err := w.owner.Repository(w.root)
	if err != nil {
		return "", err
	}
	return w.writer.ForRepository(git).Write(ctx, stageAll, emit)
}

func (l *local) LocalHistory() LocalHistoryStore {
	if l.ws.LocalHistory == nil {
		return nil
	}
	return l.ws.LocalHistory
}

func (l *local) HistoryService() LocalHistoryService {
	if l.ws.HistoryService == nil {
		return nil
	}
	return l.ws.HistoryService
}

func (l *local) Terminals() TerminalService {
	if l.ws.Terminals == nil {
		return nil
	}
	return l.ws.Terminals
}

func (l *local) EnsureTerminals() (TerminalService, error) {
	if l.ws.Terminals == nil && l.ws.TermMgr != nil {
		service, err := terminalruntime.NewService(l.ws.TermMgr)
		if err != nil {
			return nil, err
		}
		l.ws.Terminals = service
	}
	return l.Terminals(), nil
}

func (l *local) TermMgr() TerminalManager {
	if l.ws.TermMgr == nil {
		return nil
	}
	return l.ws.TermMgr
}

func (l *local) Status() StatusService {
	if l.ws.Status == nil {
		return nil
	}
	return l.ws.Status
}

// BindMemory captures only the workspace database, so work queued before a
// workspace switch keeps writing to the database it started with.
func (l *local) BindMemory() MemoryStore {
	return &workspace.Workspace{WorkspaceDB: l.ws.WorkspaceDB}
}
