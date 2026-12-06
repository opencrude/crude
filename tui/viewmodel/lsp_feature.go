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
	popup              *LSPPopupState
	requestCtx         context.Context // canceled whenever the workspace generation changes
	requestCancel      context.CancelFunc
	diagnostics        shellport.LSPDiagnosticConsumer
	facts              map[string]insight.Diagnostics
	treeProjection     map[string]diagnosticTreeProjection
	treeVisible        bool
	pendingInsights    map[string]shellport.DocumentInsightMsg
	signature          *signatureHelpState
	signatureIntent    *signatureHelpIntent
	codeActions        *codeActionState
	navigation         *navigationState
	completion         *completionState
	completionIntent   *completionIntent
	completionSequence uint64
	inlays             map[*editor.Editor]*inlayViewState
	inlaySequence      uint64
	semantics          map[*editor.Editor]*semanticViewState
	semanticSequence   uint64
	occurrence         *occurrenceRequest
	inlayInspector     *inlayInspectorState
}
