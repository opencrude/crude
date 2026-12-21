package lspclient

import (
	"context"
	"encoding/json"

	"github.com/charmbracelet/x/powernap/pkg/lsp"

	"crude/insight/catalog"
	"crude/types/insight"
	"crude/types/setting"
)

// ResolvePendingCleanup observes the exact timed-out process owner. A server's
// own nonzero exit is not an outstanding process after its cleanup is joined.
func ResolvePendingCleanup(err error) (error, bool) {
	result, complete := lsp.ResolvePendingCleanup(err)
	if complete && reapedProcessExitOnly(result) {
		return nil, true
	}
	return result, complete
}

// Client is what a language-server connection offers its owner. The concrete
// subprocess transport is LSPIntegration; tests use lspclienttest.
type Client interface {
	OnDiagnostics(func(insight.DiagnosticPublication))
	Start(context.Context) error
	AssistanceCapabilities(string) insight.LSPAssistanceCapabilities
	// Stop joins the owned process lifetime. A non-nil result means retirement
	// could not be verified; its admission slot must not be reused.
	Stop() error
	// Done is closed when the underlying server connection dies (server
	// exit, pipe error, or a wedged server that hit the write-queue cap).
	// The manager reaps the client on Done and restarts it on demand.
	Done() <-chan struct{}
	OpenFile(context.Context, string, string, string, insight.Boundary) (int, error)
	UpdateFile(context.Context, string, string, insight.Boundary) (int, error)
	CloseFile(context.Context, string)
	NotifySave(context.Context, string, string, int, bool) error
	NotifyWatchedFilesChanged(context.Context, []WatchedFile)
	RequestNavigation(context.Context, string, string, int, int, bool) (insight.LSPNavigationResponse, error)
	RequestDocumentSymbols(context.Context, string) []insight.LSPSymbol
	RequestHover(context.Context, string, int, int) (insight.LSPHover, error)
	RequestSignatureHelp(context.Context, string, int, int, insight.LSPSignatureContext) (insight.LSPSignatureHelp, error)
	RequestRename(context.Context, string, int, int, string) (insight.LSPRenameEdit, error)
	RequestCodeActions(context.Context, string, int, int, int, int) (insight.LSPCodeActionResponse, error)
	ResolveCodeAction(context.Context, string, int, []byte) (insight.LSPCodeActionResponse, error)
	RequestInlayHints(context.Context, string, insight.LSPInlayRange) (insight.LSPInlayResponse, error)
	ResolveInlayHint(context.Context, string, int, []byte) (insight.LSPInlayResponse, error)
	RequestCompletions(context.Context, string, int, int, insight.LSPCompletionContext) (insight.LSPCompletionResponse, error)
	ResolveCompletion(context.Context, string, int, []byte) (insight.LSPCompletionResponse, error)
	// AwaitDiagnostics returns the open document's diagnostics once the
	// server has settled, or the latest seen and false when ctx ends first.
	AwaitDiagnostics(context.Context, string) (insight.DiagnosticPublication, bool)
}

// CommandClient is the optional command capability of a transport client.
// Read-only and test clients need not implement it.
type CommandClient interface {
	ExecuteCommand(context.Context, string, int, string, json.RawMessage) (insight.LSPCommandResponse, error)
}

// DiskDiagnosticClient requests a full diagnostic report without opening the
// file. Only the workspace can opt a proven disk-capable provider into this.
type DiskDiagnosticClient interface {
	PullDiskDiagnostics(context.Context, string, string) (insight.DiagnosticPublication, error)
}

// Runtime creates transport clients; language and project policy stay with its owner.
type Runtime interface {
	NewClient(spec setting.LSPServerSpec, rootURI string, startAdmission func() error) Client
}

// EvidenceClient exposes a bounded launch-owned tail. Data from a server is
// diagnostic evidence, not an instruction. Clients without a subprocess may
// omit this optional observation capability.
type EvidenceClient interface {
	Evidence() []string
	ErrorMessage() string
}

// subprocessRuntime supplies the real subprocess transport without a shell.
// Construction is inert; the manager retains ownership of startup policy.
type subprocessRuntime struct{}

// NewRuntime returns the subprocess transport factory. Constructing it never
// launches a server; the owner retains startup and shutdown policy.
func NewRuntime() Runtime { return subprocessRuntime{} }

type subprocessClient struct {
	*LSPIntegration
}

var _ Runtime = subprocessRuntime{}
var _ Client = (*subprocessClient)(nil)

func (subprocessRuntime) NewClient(spec setting.LSPServerSpec, rootURI string, startAdmission func() error) Client {
	return &subprocessClient{LSPIntegration: NewLSPIntegration(
		spec.Command, spec.Args, rootURI,
		WithPackageProgram(PackageProgram(spec)),
		WithServerConfiguration(spec.Environment, spec.Settings, spec.InitializationOptions),
		WithConfigurationScopes(spec.ConfigurationScopes),
		WithStartAdmission(startAdmission),
		func(l *LSPIntegration) {
			l.commandDiagnostics = diagnosticCommand(spec)
			server, _ := catalog.Current().Server(spec.ServerID)
			l.reopenAfterSave = server.ReopenAfterObservedSave
			l.saveReadiness = server.SaveReadiness
		},
	)}
}

// PackageProgram returns the package-manager recipe that starts the server of
// spec, or an empty recipe when the catalog does not list one.
func PackageProgram(spec setting.LSPServerSpec) catalog.PackageManagerRecipe {
	c := catalog.Current()
	server, ok := c.Server(spec.ServerID)
	if !ok {
		return catalog.PackageManagerRecipe{}
	}
	pkg, ok := c.Package(server.Package)
	if !ok {
		return catalog.PackageManagerRecipe{}
	}
	program, _ := pkg.PackageManagerFor(spec.Command)
	return program
}
