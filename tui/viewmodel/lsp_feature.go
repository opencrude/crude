package viewmodel

import (
	"context"

	"crude/core/shellport"
	"crude/tui/editor"
	"crude/types/insight"
)

// lspFeature is the shell state of language features: the popup, the running
// request, diagnostics and their projection on the project tree.
type lspFeature struct {
	popup         *LSPPopupState
	requestCtx    context.Context // canceled whenever the workspace generation changes
	requestCancel context.CancelFunc
	// cursor is this shell's position in the workspace's diagnostic log.
	cursor             insight.DiagnosticCursor
	facts              map[string]insight.Diagnostics
	retired            map[string][2]string // exact core revocations from the file event
	treeProjection     map[string]diagnosticTreeProjection
	treeVisible        bool
	pendingInsights    map[string]shellport.DocumentInsightMsg
	signature          *signatureHelpState
	signatureIntent    *signatureHelpIntent
	codeActions        *codeActionState
	navigation         *navigationState
	navigationWait     uint64 // the latest navigation that waits for its file to sync
	completion         *completionState
	completionIntent   *completionIntent
	completionSequence uint64
	inlays             map[*editor.Editor]*inlayViewState
	inlaySequence      uint64
	semantics          map[*editor.Editor]*semanticViewState
	semanticSequence   uint64
	occurrence         *occurrenceRequest
	inlayInspector     *inlayInspectorState
	hover              *symbolHoverRequest
	hoverCard          *symbolHoverCard
	hoverHideSequence  uint64
}

func (l *lspFeature) retiredBatch(path, id string) bool {
	ids := l.retired[path]
	return id != "" && (ids[0] == id || ids[1] == id)
}
