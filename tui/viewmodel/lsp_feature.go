package viewmodel

import (
	"context"

	"crude/core/shellport"
	"crude/types/insight"
)

// lspFeature is the shell state of language features: the popup, the running
// request, diagnostics and their projection on the project tree.
type lspFeature struct {
	popup          *LSPPopupState
	requestCtx     context.Context // canceled whenever the workspace generation changes
	requestCancel  context.CancelFunc
	diagnostics    shellport.LSPDiagnosticConsumer
	facts          map[string]insight.Diagnostics
	treeProjection map[string]diagnosticTreeProjection
	treeVisible    bool
}
