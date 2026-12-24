package workspace

import (
	"context"
	"sync"
	"time"

	"crude/internal/metrics"
	"crude/workspace/fileio"
)

var projectSearches = metrics.NewLatency(metrics.Meta{Name: "files.search", Group: metrics.GroupFiles, Title: "Find in files",
	Help: "Project-wide text searches from start to the last result.", Warn: 1_000_000, Crit: 5_000_000})

// ProjectSearchRequest is an immutable search operation created by
// ProjectSearchService.Begin. Execute may run on a Bubble Tea command goroutine.
type ProjectSearchRequest struct {
	ID      uint64
	Root    string
	Query   string
	Options fileio.ProjectSearchOptions
	ctx     context.Context
}

// ProjectSearchResult is domain output for one request.
type ProjectSearchResult struct {
	RequestID uint64
	Matches   []fileio.ProjectSearchMatch
	Err       error
	Duration  time.Duration
}

// ProjectSearchService owns recursive search execution identity and cancellation.
// UI widgets emit search intents and display results; they never create contexts or
// call fileio.SearchProject directly.
type ProjectSearchService struct {
	mu        sync.Mutex
	currentID uint64
	cancel    context.CancelFunc
	pending   func()
	workers   int
	joined    sync.WaitGroup
	closed    bool
}

// NewProjectSearchService creates an idle workspace search service.
func NewProjectSearchService() *ProjectSearchService {
	return &ProjectSearchService{}
}

// Begin cancels the previous operation and returns a new immutable request.
func (s *ProjectSearchService) Begin(root, query string, opts fileio.ProjectSearchOptions) ProjectSearchRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.begin(root, query, opts)
}

func (s *ProjectSearchService) begin(root, query string, opts fileio.ProjectSearchOptions) ProjectSearchRequest {
	s.pending = nil
	if s.cancel != nil {
		s.cancel()
	}
	s.currentID++
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	if s.closed {
		cancel()
	}
	return ProjectSearchRequest{
		ID:      s.currentID,
		Root:    root,
		Query:   query,
		Options: opts,
		ctx:     ctx,
	}
}

// Execute performs one request synchronously. Callers choose the goroutine or
// command context; the service owns the cancellation context and request identity.
func (s *ProjectSearchService) Execute(req ProjectSearchRequest) ProjectSearchResult {
	return req.execute(func(ctx context.Context, query string, opts fileio.ProjectSearchOptions) ([]fileio.ProjectSearchMatch, error) {
		return fileio.SearchProject(ctx, req.Root, query, opts)
	})
}

type projectScan func(context.Context, string, fileio.ProjectSearchOptions) ([]fileio.ProjectSearchMatch, error)

func (req ProjectSearchRequest) execute(scan projectScan) ProjectSearchResult {
	start := time.Now()
	matches, err := scan(req.ctx, req.Query, req.Options)
	projectSearches.Since(start)
	return ProjectSearchResult{RequestID: req.ID, Matches: matches, Err: err, Duration: time.Since(start)}
}

// Accept completes result if it still belongs to the active request. Stale and
// canceled results are rejected without exposing service state to the widget.
func (s *ProjectSearchService) Accept(result ProjectSearchResult) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.cancel == nil || result.RequestID != s.currentID {
		return false
	}
	if s.cancel != nil {
		s.cancel()
	}
	s.cancel = nil
	return true
}

// Cancel stops the current search and invalidates all outstanding results.
func (s *ProjectSearchService) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	s.cancel = nil
	s.pending = nil
	s.currentID++
}

// StartProjectSearch starts a workspace-rooted search. Completion is published
// through the event bus as ProjectSearchCompletedMsg; no domain result is returned to
// the TUI method caller.
func (w *Workspace) StartProjectSearch(query string, opts fileio.ProjectSearchOptions) uint64 {
	if w.ProjectSearch == nil {
		w.ProjectSearch = NewProjectSearchService()
	}
	root, bus := w.RootPath, w.eventBus
	return w.ProjectSearch.Start(query, opts, func(ctx context.Context, query string, opts fileio.ProjectSearchOptions) ([]fileio.ProjectSearchMatch, error) {
		return fileio.SearchProject(ctx, root, query, opts)
	}, func(ctx context.Context, msg any) bool { return bus != nil && bus.SendContext(ctx, msg) })
}

// Start replaces both an obsolete scan and its pending delivery. One new
// scan can start while its predecessor retires (e.g. waiting for an RPC
// cancellation). If both are occupied only the latest request waits.
func (s *ProjectSearchService) Start(query string, opts fileio.ProjectSearchOptions, scan projectScan, deliver func(context.Context, any) bool) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0
	}
	req := s.begin("", query, opts)
	s.pending = func() {
		result := req.execute(scan)
		if req.ctx.Err() == nil {
			deliver(req.ctx, ProjectSearchCompletedMsg{Result: result})
		}
		s.Accept(result)
	}
	if s.workers < 2 {
		s.workers++
		s.joined.Go(s.run)
	}
	return req.ID
}

func (s *ProjectSearchService) run() {
	for {
		s.mu.Lock()
		job := s.pending
		if job == nil {
			s.workers--
			s.mu.Unlock()
			return
		}
		s.pending = nil
		s.mu.Unlock()
		job()
	}
}

// Close fences future searches and joins admitted work off the UI thread.
func (s *ProjectSearchService) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.Cancel()
	s.joined.Wait()
}

// CancelProjectSearch stops the active workspace project search.
func (w *Workspace) CancelProjectSearch() {
	if w.ProjectSearch != nil {
		w.ProjectSearch.Cancel()
	}
}
