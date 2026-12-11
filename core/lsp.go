package core

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/core/shellport"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/langserver"
)

func lspMethod(method string) bool {
	switch method {
	case coreprotocol.LSPSnapshotMethod, coreprotocol.LSPNotifyWatchedFilesChanged,
		coreprotocol.LSPSetActiveFile, coreprotocol.LSPStartForWorkspace, coreprotocol.LSPStop, coreprotocol.LSPRecheck, coreprotocol.LSPRestartAll, coreprotocol.LSPDiagnosticChangesMethod,
		coreprotocol.LSPRestartServer, coreprotocol.LSPControlServers,
		coreprotocol.LSPRequestDocumentSymbols, coreprotocol.LSPRequestHover,
		coreprotocol.LSPRequestSignatureHelp:
		return true
	}
	return false
}

// prepareLSP captures the core-owned service on the actor. All requests, including
// snapshot assembly, run on a resource worker; no RPC probes a root or pipe here.
func (a *actor) prepareLSP(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	if run, known := a.prepareProjectTools(request); known {
		return run, true
	}
	if run, known := a.prepareCompletions(request); known {
		return run, true
	}
	if run, known := a.prepareSuggestions(request); known {
		return run, true
	}
	if run, known := a.prepareInlay(request); known {
		return run, true
	}
	if run, known := a.prepareSemantic(request); known {
		return run, true
	}
	if run, known := a.prepareSelectionFormatting(request); known {
		return run, true
	}
	if run, known := a.prepareNavigation(request); known {
		return run, true
	}
	if run, known := a.prepareHighlights(request); known {
		return run, true
	}
	if run, known := a.prepareCodeActions(request); known {
		return run, true
	}
	if run, known := a.prepareReviewedLSP(request); known {
		return run, true
	}
	if !lspMethod(request.Method) {
		return nil, false
	}
	var in coreprotocol.LSPRequest
	if err := rpccall.DecodeRequest(request, &in); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.Fault(request, "invalid_request", err.Error())
		}, true
	}
	manager := a.ws.LSPMgr
	service := shellport.Local(a.ws).LSPMgr()
	root := a.ws.RootPath
	documents := a.ws.LiveDocuments
	return func(ctx context.Context) coreprotocol.Response {
		if err := ctx.Err(); err != nil {
			return rpccall.Fault(request, "cancelled", err.Error())
		}
		if request.Method == coreprotocol.LSPSnapshotMethod {
			return rpccall.Respond(request, lspSnapshot(manager))
		}
		if service == nil {
			return rpccall.Fault(request, "lsp_unavailable", "workspace language service is unavailable")
		}
		if (request.Method == coreprotocol.LSPStartForWorkspace || request.Method == coreprotocol.LSPRestartAll) && in.Path != "" && in.Path != root {
			return rpccall.Fault(request, "invalid_request", "LSP root must match attached workspace")
		}
		if request.Method == coreprotocol.LSPNotifyWatchedFilesChanged && documents != nil {
			if err := documents.ReconcileDisk(ctx, in.Path); err != nil {
				return rpccall.Fault(request, "lsp_failed", err.Error())
			}
		}
		result, err := runLSP(ctx, service, request.Method, in, root)
		if err != nil {
			var refusal usertext.InputError
			if request.Method == coreprotocol.LSPControlServers && errors.As(err, &refusal) {
				return rpccall.Fault(request, coreprotocol.FaultLanguageServerControlRefused, refusal.UserText())
			}
			if errors.Is(err, insight.ErrSignatureHelpUnsupported) {
				return rpccall.Fault(request, coreprotocol.FaultSignatureHelpUnsupported, err.Error())
			}
			return rpccall.Fault(request, "lsp_failed", err.Error())
		}
		return rpccall.Respond(request, result)
	}, true
}

func runLSP(ctx context.Context, service shellport.LSPService, method string, in coreprotocol.LSPRequest, root string) (coreprotocol.LSPResult, error) {
	out := coreprotocol.LSPResult{Applied: true}
	var err error
	switch method {
	case coreprotocol.LSPNotifyWatchedFilesChanged:
		service.NotifyWatchedFilesChanged(ctx, in.Path, in.ChangeType)
	case coreprotocol.LSPSetActiveFile:
		service.SetActiveFile(in.Path)
	case coreprotocol.LSPStartForWorkspace:
		service.StartForWorkspace(root)
	case coreprotocol.LSPStop:
		service.Stop()
	case coreprotocol.LSPRecheck:
		service.Recheck()
	case coreprotocol.LSPRestartAll:
		service.RestartAll(root)
	case coreprotocol.LSPDiagnosticChangesMethod:
		out.Diagnostics = service.DiagnosticChanges(in.Since)
	case coreprotocol.LSPRestartServer:
		out.Applied = service.RestartServer(in.ServerID)
	case coreprotocol.LSPControlServers:
		err = service.ControlServers(ctx, in.Control)
	case coreprotocol.LSPRequestDocumentSymbols:
		out.Symbols = service.RequestDocumentSymbols(ctx, in.Path)
	case coreprotocol.LSPRequestHover:
		out.Hover, err = service.RequestHover(ctx, in.Path, in.Line, in.Col)
	case coreprotocol.LSPRequestSignatureHelp:
		out.SignatureHelp, err = service.RequestSignatureHelp(ctx, in.Path, in.Line, in.Col, in.Trigger)
	}
	return out, err
}

func lspSnapshot(manager *langserver.Manager) coreprotocol.LSPSnapshot {
	if manager == nil {
		return coreprotocol.LSPSnapshot{}
	}
	// Version precedes contents so a concurrent publication cannot be hidden:
	// the owner broadcast announces it and the client reads a newer complete snapshot.
	out := coreprotocol.LSPSnapshot{Available: true, Version: manager.Version(), Diagnostics: manager.DiagnosticCursor()}
	out.Generation, out.ContextGeneration = manager.ContextCursor("")
	out.Symbols = make(map[string][]insight.LSPSymbol)
	for path, symbols := range manager.AllDocumentSymbols() {
		out.Symbols[path] = cloneLSPSymbols(symbols)
	}
	out.Insights, out.Health = manager.ProjectInsights(), manager.ServerHealthSnapshots()
	out.Assistance = manager.AssistanceSnapshots()
	out.Assembly = manager.Assembly()
	out.Settings = setting.CloneLSP(manager.Settings())
	out.Connected, out.Status, out.Error = manager.Status()
	out.Ready = manager.ServerReady()
	out.ShowInEditor, out.ShowInTree = manager.ShowDiagnosticsInEditor(), manager.ShowDiagnosticsInTree()
	out.ShowInlays, out.InlayGeneration = manager.InlayHintsState()
	out.ShowCompletions, out.CompletionGeneration = manager.CompletionsState()
	return out
}

func cloneLSPSymbols(in []insight.LSPSymbol) []insight.LSPSymbol {
	out := append([]insight.LSPSymbol(nil), in...)
	for i := range out {
		out[i].Children = cloneLSPSymbols(out[i].Children)
	}
	return out
}

func (a *actor) publishLSPIfChanged() {
	if a.ws.LSPMgr == nil {
		return
	}
	if version := a.ws.LSPMgr.Version(); version != a.lspVersion {
		a.lspVersion = version
		trust := a.ws.EffectiveAnalysisSettings()
		if trust != a.analysisTrust {
			a.analysisTrust = trust
			a.queueState(coreprotocol.TopicSettings)
		}
		// The core owns language-server issues, so they exist without a shell.
		workspace.SyncLSPIssues(a.ws.Status, a.ws.LSPMgr)
		a.broadcast(coreprotocol.Change{LSP: true})
	}
}

// These requests return passive, source-qualified evidence. They use the actor's
// existing bounded/joined job admission, not the serialized file-effect lane.
// Preview/apply commands, setup and server lifecycle changes stay ordered there.
func independentLSPRead(method string) bool {
	switch method {
	case coreprotocol.LSPSnapshotMethod, coreprotocol.LSPDiagnosticChangesMethod, coreprotocol.LSPRequestDocumentSymbols, coreprotocol.LSPRequestHover, coreprotocol.LSPRequestSignatureHelp,
		coreprotocol.LSPNavigationMethod, coreprotocol.LSPNavigationTargetMethod, coreprotocol.LSPHighlightsMethod,
		coreprotocol.LSPCompletionsMethod, coreprotocol.LSPCompletionInspectMethod, coreprotocol.LSPCompletionReleaseMethod,
		coreprotocol.EditorSuggestMethod, coreprotocol.EditorSuggestReleaseMethod, coreprotocol.EditorSuggestStatusMethod, coreprotocol.EditorRecentEditsMethod,
		coreprotocol.LSPInlayHintsMethod, coreprotocol.LSPInlayInspectMethod, coreprotocol.LSPInlayReleaseMethod,
		coreprotocol.LSPSemanticMethod, coreprotocol.LSPSemanticReleaseMethod,
		coreprotocol.LSPCodeActions, coreprotocol.LSPReleaseCodeActions, coreprotocol.LSPSelectionFormattingMethod:
		return true
	}
	return false
}
