package langserver

import (
	"context"
	"path/filepath"

	"crude/insight/governor"
	"crude/types/insight"
)

// HeldDocument reports the text that the manager last took for path and
// whether an editor view holds it. held is false when the manager does not
// hold the document at all.
func (m *Manager) HeldDocument(path string) (text string, editor, held bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc := m.documents[filepath.Clean(path)]
	if doc == nil {
		return "", false, false
	}
	return doc.text, doc.editor, true
}

// WorkerDone returns the channel that the manager closes when its worker has
// ended, or nil while no worker was started.
func (m *Manager) WorkerDone() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.workerDone
}

// AwaitSynchronized waits until the language server has the current text of
// path, or ctx ends.
func (m *Manager) AwaitSynchronized(ctx context.Context, path string) error {
	return m.awaitSynchronized(ctx, path)
}

// The hooks below exist for the tests of the code that composes the manager
// with documents, project tools and views. They put the manager in a state
// that a slow server or an exact race would otherwise be needed to reach.
// Nothing in product code calls them.

// EditAssemblyForTest lets a test replace the project plan and its requested
// generation under the manager lock, then tells observers that it changed.
func (m *Manager) EditAssemblyForTest(edit func(plan *insight.AssemblyPlan, requested *uint64)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	edit(&m.assembly, &m.assemblyRequested)
	m.bumpVersionLocked()
}

// MarkSyncPendingForTest marks the document at path as awaiting its send
// receipt, so a test can observe how readers refuse an unsettled source.
func (m *Manager) MarkSyncPendingForTest(path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if doc := m.documents[filepath.Clean(path)]; doc != nil {
		doc.syncPending = true
	}
}

// HoldDocumentSendForTest blocks every document send until the returned
// function runs, so a test can change the context while a send is queued.
func (m *Manager) HoldDocumentSendForTest() (release func()) {
	m.documentSend.Lock()
	return m.documentSend.Unlock
}

// AdvanceContextForTest retires editor-bound facts as a project input change
// does and returns the new context generation.
func (m *Manager) AdvanceContextForTest(reason string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.advanceContextLocked(reason)
	generation := m.contextGeneration
	m.signalLocked()
	return generation
}

// AnalysisGovernor returns the admission governor that bounds analysis
// processes, or nil before one was bound.
func (m *Manager) AnalysisGovernor() *governor.Governor {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.analysisGovernor
}
