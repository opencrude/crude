package remote

import (
	"context"

	"crude/workspace/docsave"
	"crude/workspace/eventbus"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

// documentService schedules locally but delegates writes to the core.
type documentService struct {
	*docsave.Scheduler
	w *Workspace
}

var _ shellport.DocumentService = (*documentService)(nil)

func newDocumentService(w *Workspace) *documentService {
	var send func(context.Context, docsave.Due)
	if w != nil {
		send = func(ctx context.Context, due docsave.Due) { w.sendContext(ctx, due) }
	}
	return &documentService{w: w, Scheduler: docsave.NewScheduler(send)}
}

func (w *Workspace) Documents() shellport.DocumentService { return w.documents }

// EnsureDocuments returns the document service already bound to this attachment.
func (w *Workspace) EnsureDocuments(_ *eventbus.Bus) shellport.DocumentService {
	return w.documents
}

// Save is command-owned; Schedule, Cancel and AcceptDue never issue RPCs.
func (s *documentService) Save(ctx context.Context, request docsave.Request) docsave.Result {
	if s.Closed() {
		return docsave.Result{Request: request, Err: context.Canceled}
	}
	var result coreprotocol.DocumentSnapshotSaveResult
	if err := s.w.call(ctx, coreprotocol.DocumentSnapshotSave, &coreprotocol.DocumentSnapshotSaveRequest{Request: request}, &result); err != nil {
		return docsave.Result{Request: request, Err: err}
	}
	return result.DocumentResult()
}
