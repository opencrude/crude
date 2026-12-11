package coreprotocol

import (
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace/docsave"
)

// LSP snapshot serves every synchronous shell read without remote I/O. Other
// methods are explicit worker requests; detach never stops shared intelligence.
const (
	LSPSnapshotMethod            = "lsp.snapshot"
	LSPNotifyWatchedFilesChanged = "lsp.notify_watched_files_changed"
	LSPSetActiveFile             = "lsp.set_active_file"
	LSPStartForWorkspace         = "lsp.start_for_workspace"
	LSPStop                      = "lsp.stop"
	LSPRecheck                   = "lsp.recheck"
	LSPRestartAll                = "lsp.restart_all"
	LSPDiagnosticChangesMethod   = "lsp.diagnostic_changes"
	LSPRestartServer             = "lsp.restart_server"
	LSPControlServers            = "lsp.control_servers"
	LSPRequestDocumentSymbols    = "lsp.document_symbols"
	LSPRequestHover              = "lsp.hover"
	LSPRequestSignatureHelp      = "lsp.signature_help"
)

// FaultLanguageServerControlRefused carries guidance from the server manager.
const FaultLanguageServerControlRefused = "language_server_control_refused"

type LSPRequest struct {
	Control    insight.LSPServerControl    `json:"control"`
	Trigger    insight.LSPSignatureContext `json:"trigger"`
	Path       string                      `json:"path,omitempty"`
	Line       int                         `json:"line,omitempty"`
	Col        int                         `json:"col,omitempty"`
	Reason     docsave.Reason              `json:"reason,omitempty"`
	Before     bool                        `json:"before,omitempty"`
	ChangeType int                         `json:"change_type,omitempty"`
	ServerID   string                      `json:"server_id,omitempty"`
	// Since is the caller's diagnostic cursor for lsp.diagnostic_changes.
	Since insight.DiagnosticCursor `json:"since"`
}

type LSPResult struct {
	Applied       bool                     `json:"applied"`
	Symbols       []insight.LSPSymbol      `json:"symbols,omitempty"`
	Hover         insight.LSPHover         `json:"hover"`
	SignatureHelp insight.LSPSignatureHelp `json:"signature_help"`
	// Diagnostics lists the files whose results changed after Since.
	Diagnostics insight.DiagnosticChanges `json:"diagnostics"`
}

// LSPSnapshot carries the diagnostic cursor, not the results: a shell whose
// mirror is behind reads only the changed files with lsp.diagnostic_changes.
type LSPSnapshot struct {
	Diagnostics          insight.DiagnosticCursor                     `json:"diagnostics"`
	Generation           string                                       `json:"generation"`
	ContextGeneration    uint64                                       `json:"context_generation"`
	Version              uint64                                       `json:"version"`
	Available            bool                                         `json:"available"`
	Symbols              map[string][]insight.LSPSymbol               `json:"symbols"`
	Insights             insight.ProjectInsights                      `json:"insights"`
	Health               []statuscenter.LSPServerHealth               `json:"health"`
	Assembly             insight.AssemblyPlan                         `json:"assembly"`
	Settings             setting.LSP                                  `json:"settings"`
	Assistance           map[string]insight.LSPAssistanceCapabilities `json:"assistance"`
	Connected            bool                                         `json:"connected"`
	Ready                bool                                         `json:"ready"`
	Status               insight.LSPStatus                            `json:"status"`
	Error                string                                       `json:"error,omitempty"`
	ShowInEditor         bool                                         `json:"show_in_editor"`
	ShowInTree           bool                                         `json:"show_in_tree"`
	ShowInlays           bool                                         `json:"show_inlays"`
	InlayGeneration      uint64                                       `json:"inlay_generation"`
	ShowCompletions      bool                                         `json:"show_completions"`
	CompletionGeneration uint64                                       `json:"completion_generation"`
}
