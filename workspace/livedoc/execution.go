package livedoc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"crude/agent/worktree"
	"crude/workspace/fileio"
	"crude/workspace/localhistory"
	"crude/workspace/pathbrowse"
)

// ExecutionService borrows the logical workspace's document/history owners.
// Managed checkouts are artifacts, not additional workspaces or settings owners.
type ExecutionService struct {
	*worktree.Service
	documents *Service
	history   *localhistory.Store
}

// NewExecutionService binds managed checkouts to the workspace's document and
// Local History owners.
func NewExecutionService(service *worktree.Service, documents *Service, history *localhistory.Store) *ExecutionService {
	return &ExecutionService{Service: service, documents: documents, history: history}
}

// Create creates an execution against a baseline that includes the accepted document snapshots.
func (s *ExecutionService) Create(ctx context.Context, request worktree.Request) (worktree.Context, error) {
	if s.documents == nil {
		return worktree.Context{}, errors.New("accepted document authority unavailable")
	}
	// Capture while holding the authoritative lock through materialization: a
	// newer accepted edit cannot disappear between snapshot and checkout capture.
	s.documents.mu.Lock()
	defer s.documents.mu.Unlock()
	if s.documents.closed || s.documents.stateErr != nil {
		return worktree.Context{}, errors.New("accepted document authority unavailable")
	}
	if err := s.documents.integrationTable(); err != nil {
		return worktree.Context{}, err
	}
	var pending int
	if err := s.documents.stateDB.QueryRow(`SELECT count(*) FROM workspace_integrations WHERE json_extract(payload,'$.state')='prepared'`).Scan(&pending); err != nil {
		return worktree.Context{}, err
	}
	if pending != 0 {
		return worktree.Context{}, errors.New("unfinished integration requires explicit recovery before execution creation")
	}
	if request.SourceContextID == "" {
		documents, err := s.documents.executionDocumentsLocked()
		if err != nil {
			return worktree.Context{}, err
		}
		request.Documents = documents
	} else {
		request.Documents = nil
	}
	return s.Service.Create(ctx, request)
}

// Apply integrates a reviewed execution delta through the document and Local History owners.
func (s *ExecutionService) Apply(ctx context.Context, plan worktree.PlanDelta) (worktree.Receipt, error) {
	c, err := s.InspectSummary(plan.ContextID)
	if err != nil {
		return worktree.Receipt{}, err
	}
	if c.Investigation != nil {
		return worktree.Receipt{}, worktree.ErrInvestigationIntegration
	}
	if s.documents == nil || s.history == nil {
		return worktree.Receipt{}, errors.New("execution integration requires document authority and Local History")
	}
	return s.documents.applyExecution(ctx, s.Service, s.history, plan)
}

// Review binds the immutable source delta to current accepted document/disk
// state. The returned digest covers actual merged results, not a guessed patch.
func (s *ExecutionService) Review(ctx context.Context, id string) (worktree.PlanDelta, error) {
	return s.ReviewReplacing(ctx, id, nil)
}

// ReviewReplacing is Review with the worktree's version of the paths in replace
// for files that the project changed as well.
func (s *ExecutionService) ReviewReplacing(ctx context.Context, id string, replace []string) (worktree.PlanDelta, error) {
	if s.documents == nil {
		return worktree.PlanDelta{}, errors.New("document authority unavailable")
	}
	s.documents.mu.Lock()
	defer s.documents.mu.Unlock()
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return worktree.PlanDelta{}, err
	}
	defer unlock()
	c, err := s.InspectSummary(id)
	if err != nil {
		return worktree.PlanDelta{}, err
	}
	if err := s.checkoutDocumentsLocked(c); err != nil {
		return worktree.PlanDelta{}, err
	}
	if c.Investigation != nil {
		// Evidence describes the investigation's exact changes, independent
		// of accepted edits in the logical destination. It is not a merge plan.
		return s.Service.Review(ctx, id)
	}
	documents, err := s.documents.executionDocumentsLocked()
	if err != nil {
		return worktree.PlanDelta{}, err
	}
	return s.Resolve(ctx, id, documents, replace)
}

// ReviewDiscard reviews a discard only if the checkout has no unsaved or unresolved document work.
func (s *ExecutionService) ReviewDiscard(ctx context.Context, id string) (worktree.PlanDelta, error) {
	if s.documents == nil {
		return worktree.PlanDelta{}, errors.New("document authority unavailable")
	}
	s.documents.mu.Lock()
	defer s.documents.mu.Unlock()
	c, err := s.InspectSummary(id)
	if err != nil {
		return worktree.PlanDelta{}, err
	}
	if err := s.checkoutDocumentsLocked(c); err != nil {
		return worktree.PlanDelta{}, err
	}
	return s.Service.ReviewDiscard(ctx, id)
}

// PrepareInvestigationDiscard prepares a discard digest for an investigation after checking its open documents.
func (s *ExecutionService) PrepareInvestigationDiscard(ctx context.Context, id string) (string, error) {
	if s.documents == nil {
		return "", errors.New("document authority unavailable")
	}
	s.documents.mu.Lock()
	defer s.documents.mu.Unlock()
	c, err := s.InspectSummary(id)
	if err != nil {
		return "", err
	}
	if err := s.checkoutDocumentsLocked(c); err != nil {
		return "", err
	}
	return s.Service.PrepareInvestigationDiscard(ctx, id)
}

// Managed source edits must be saved before review so no accepted human text is
// silently omitted. Cleanup holds this same owner lock through removal.
func (s *ExecutionService) checkoutDocumentsLocked(c worktree.Context) error {
	if c.Root == c.LogicalRoot {
		return nil
	}
	for _, doc := range s.documents.docs {
		rel, err := filepath.Rel(c.Root, doc.snapshot.Path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && (doc.snapshot.Dirty || doc.snapshot.Conflict || doc.diskIntent != nil || doc.relocation != nil) {
			return fmt.Errorf("checkout document %s has unsaved or unresolved work; save or resolve it before execution review/cleanup", doc.snapshot.Path)
		}
	}
	return nil
}

// RecoverIntegration returns the recorded outcome or rolls back an unfinished integration.
func (s *ExecutionService) RecoverIntegration(ctx context.Context, operationID string) (worktree.Receipt, error) {
	if s.documents == nil {
		return worktree.Receipt{}, errors.New("document authority unavailable")
	}
	return s.documents.recoverExecution(ctx, s.Service, operationID)
}

// Undo reverses a committed integration while preserving compatible later edits.
func (s *ExecutionService) Undo(ctx context.Context, operationID string) (worktree.Receipt, error) {
	if s.documents == nil || s.history == nil {
		return worktree.Receipt{}, errors.New("integration authority unavailable")
	}
	return s.documents.undoExecution(ctx, s.Service, s.history, operationID)
}

// Integration reads the durable integration record for one operation.
func (s *ExecutionService) Integration(operationID string) (IntegrationStatus, error) {
	if s.documents == nil {
		return IntegrationStatus{}, errors.New("document authority unavailable")
	}
	s.documents.mu.Lock()
	defer s.documents.mu.Unlock()
	return s.documents.loadIntegration(operationID)
}

// Cleanup requires the authoritative durable transaction receipt, not caller
// supplied evidence. The artifact owner additionally verifies source archives
// and refuses pins/Keep/newer unintegrated changes before ordinary Git removal.
func (s *ExecutionService) Cleanup(ctx context.Context, id string, owner worktree.Owner, options ...worktree.CleanupOptions) error {
	c, err := s.InspectSummary(id)
	if err != nil {
		return err
	}
	if c.Integration != nil {
		j, err := s.Integration(c.Integration.OperationID)
		if err != nil {
			return err
		}
		if (j.State != "committed" && j.State != "undone") || j.Receipt != *c.Integration || j.Plan.Owner != owner {
			return errors.New("integration receipt unavailable for cleanup")
		}
		if s.history == nil {
			return errors.New("integration backup authority unavailable")
		}
		if _, err = s.history.LoadManifest(j.Receipt.SafetySnapshotID); err != nil {
			return err
		}
	}
	if s.documents == nil {
		return errors.New("document authority unavailable")
	}
	s.documents.mu.Lock()
	defer s.documents.mu.Unlock()
	if err := s.checkoutDocumentsLocked(c); err != nil {
		return err
	}
	return s.Service.Cleanup(ctx, id, owner, options...)
}

// Integrations is passive recovery discovery; callers must not replay prepared
// entries. Payload backup bytes are available only through exact Integration.
func (s *ExecutionService) Integrations() ([]IntegrationStatus, error) {
	if s.documents == nil {
		return nil, errors.New("document authority unavailable")
	}
	s.documents.mu.Lock()
	defer s.documents.mu.Unlock()
	if err := s.documents.integrationTable(); err != nil {
		return nil, err
	}
	rows, err := s.documents.stateDB.Query(`SELECT payload FROM workspace_integrations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := []IntegrationStatus{}
	for rows.Next() {
		var data []byte
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		var j IntegrationStatus
		if err = json.Unmarshal(data, &j); err != nil {
			return nil, err
		}
		j.Documents = nil
		j.Disk = nil
		result = append(result, j)
	}
	return result, rows.Err()
}

// CatalogExecutionFiles resolves a retained checkout through its owner. Never
// redirect a removed checkout to a similarly named logical-workspace file.
func CatalogExecutionFiles(ctx context.Context, service *ExecutionService, logicalRoot, id string, req pathbrowse.Request) (pathbrowse.Catalog, error) {
	req.Root = logicalRoot
	if id != "" {
		if service == nil {
			return pathbrowse.Catalog{}, errors.New("checkout unavailable")
		}
		c, err := service.InspectSummary(id)
		if err != nil || c.Investigation != nil || c.Removed || !c.Ready || c.LogicalRoot != logicalRoot || !filepath.IsAbs(c.Root) {
			return pathbrowse.Catalog{}, errors.New("checkout unavailable")
		}
		if err := fileio.CheckDirectoryNoSymlinks(c.Root); err != nil {
			return pathbrowse.Catalog{}, err
		}
		req.Root = c.Root
	}
	return pathbrowse.Scan(ctx, req)
}
