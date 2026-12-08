// Package lspclienttest provides in-memory language-server transports for tests
// of code that owns clients. Nothing here starts a process.
package lspclienttest

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"

	"crude/lsp/lspclient"
	"crude/types/insight"
	"crude/types/setting"
)

// Stub is an lspclient.Client that does nothing. Its Exited channel is the
// Done channel: a test closes it to simulate a server that died.
type Stub struct {
	Exited chan struct{}
}

// OnDiagnostics discards diagnostic registration for an inert transport.
func (c *Stub) OnDiagnostics(func(insight.DiagnosticPublication)) {}

// Start succeeds without starting a process.
func (c *Stub) Start(context.Context) error { return nil }

// Stop succeeds without stopping anything.
func (c *Stub) Stop() error { return nil }

// Done returns the channel that a test closes to end the connection.
func (c *Stub) Done() <-chan struct{} { return c.Exited }

// OpenFile returns the initial wire version without retaining the document.
func (c *Stub) OpenFile(context.Context, string, string, string, insight.Boundary) (int, error) {
	return 1, nil
}

// UpdateFile returns a later wire version without retaining the document.
func (c *Stub) UpdateFile(context.Context, string, string, insight.Boundary) (int, error) {
	return 2, nil
}

// CloseFile ignores the close event.
func (c *Stub) CloseFile(context.Context, string) {}

// NotifySave ignores save notifications.
func (c *Stub) NotifySave(context.Context, string, string, int, bool) error { return nil }

// NotifyWatchedFilesChanged ignores watched-file notifications.
func (c *Stub) NotifyWatchedFilesChanged(context.Context, []lspclient.WatchedFile) {
}

// RequestNavigation reports a canceled query unless a fixture overrides it.
func (c *Stub) RequestNavigation(context.Context, string, string, int, int, bool) (insight.LSPNavigationResponse, error) {
	return insight.LSPNavigationResponse{}, context.Canceled
}

// RequestDocumentSymbols returns no symbols.
func (c *Stub) RequestDocumentSymbols(context.Context, string) []insight.LSPSymbol {
	return nil
}

// RequestHover returns an empty hover.
func (c *Stub) RequestHover(context.Context, string, int, int) (insight.LSPHover, error) {
	return insight.LSPHover{}, nil
}

// RequestSignatureHelp returns no active signature.
func (c *Stub) RequestSignatureHelp(context.Context, string, int, int, insight.LSPSignatureContext) (insight.LSPSignatureHelp, error) {
	return insight.LSPSignatureHelp{}, nil
}

// RequestRename returns no edits.
func (c *Stub) RequestRename(context.Context, string, int, int, string) (insight.LSPRenameEdit, error) {
	return insight.LSPRenameEdit{}, nil
}

// RequestCodeActions reports a canceled query unless a fixture overrides it.
func (c *Stub) RequestCodeActions(context.Context, string, int, int, int, int) (insight.LSPCodeActionResponse, error) {
	return insight.LSPCodeActionResponse{}, context.Canceled
}

// ResolveCodeAction reports a canceled resolve unless a fixture overrides it.
func (c *Stub) ResolveCodeAction(context.Context, string, int, []byte) (insight.LSPCodeActionResponse, error) {
	return insight.LSPCodeActionResponse{}, context.Canceled
}

// RequestInlayHints reports a canceled query unless a fixture overrides it.
func (c *Stub) RequestInlayHints(context.Context, string, insight.LSPInlayRange) (insight.LSPInlayResponse, error) {
	return insight.LSPInlayResponse{}, context.Canceled
}

// ResolveInlayHint reports a canceled resolve unless a fixture overrides it.
func (c *Stub) ResolveInlayHint(context.Context, string, int, []byte) (insight.LSPInlayResponse, error) {
	return insight.LSPInlayResponse{}, context.Canceled
}

// RequestCompletions reports a canceled query unless a fixture overrides it.
func (c *Stub) RequestCompletions(context.Context, string, int, int, insight.LSPCompletionContext) (insight.LSPCompletionResponse, error) {
	return insight.LSPCompletionResponse{}, context.Canceled
}

// ResolveCompletion reports a canceled resolve unless a fixture overrides it.
func (c *Stub) ResolveCompletion(context.Context, string, int, []byte) (insight.LSPCompletionResponse, error) {
	return insight.LSPCompletionResponse{}, context.Canceled
}

// AwaitDiagnostics returns an empty publication immediately.
func (*Stub) AwaitDiagnostics(context.Context, string) (insight.DiagnosticPublication, bool) {
	return insight.DiagnosticPublication{}, true
}

// AssistanceCapabilities announces the canned completion and signature capabilities.
func (*Stub) AssistanceCapabilities(string) insight.LSPAssistanceCapabilities {
	return insight.LSPAssistanceCapabilities{Completion: true, CompletionTriggers: []string{"."}, SignatureHelp: true, SignatureTriggers: []string{"(", ","}}
}

// NewStub returns a Stub whose connection is alive.
func NewStub() Stub { return Stub{Exited: make(chan struct{})} }

// Runtime creates Client fakes and records every launch. Its gates and errors
// apply to the clients that it creates after they are set.
// Runtime is the fake transport factory. Tests set its exported knobs before
// the clients start and read them back under Mu.
type Runtime struct {
	Mu                  sync.Mutex
	Clients             []*Client
	Roots               []string
	Specs               []setting.LSPServerSpec
	StartGate, StopGate <-chan struct{}
	Active, Peak        int
	// StartErrs fail the next starts in order, like a missing executable.
	StartErrs []error
	StopErr   error
}

// Client is the fake transport connection. It records every call and the
// boundary of every file it received, and lets a test emit diagnostics.
type Client struct {
	Stub
	Mu                  sync.Mutex
	Owner               *Runtime
	Diagnostics         func(insight.DiagnosticPublication)
	Unopened            func(string, insight.DiagnosticPublication)
	Calls               []string
	WireVersion         int
	Boundaries          map[string]insight.Boundary
	Versions            map[string]int
	Texts               map[string]string
	Publications        map[string]insight.DiagnosticPublication
	Sequence            uint64
	StartGate, StopGate <-chan struct{}
	Started, Stopped    bool
	StartErr, StopErr   error
	StartAdmission      func() error
	EvidenceLines       []string
	ErrorText           string
	// WatchBatches holds the size of each watched-file notification.
	WatchBatches []int
}

// NewClient creates and records a fake connection for one server launch.
func (r *Runtime) NewClient(spec setting.LSPServerSpec, root string, startAdmission func() error) lspclient.Client {
	r.Mu.Lock()
	defer r.Mu.Unlock()
	c := &Client{Owner: r, StartGate: r.StartGate, StopGate: r.StopGate, StopErr: r.StopErr, StartAdmission: startAdmission, Stub: NewStub()}
	if len(r.StartErrs) > 0 {
		c.StartErr, r.StartErrs = r.StartErrs[0], r.StartErrs[1:]
	}
	r.Clients = append(r.Clients, c)
	r.Roots = append(r.Roots, root)
	r.Specs = append(r.Specs, spec)
	return c
}

// OnDiagnostics sets the callback that receives fake server diagnostics.
func (c *Client) OnDiagnostics(fn func(insight.DiagnosticPublication)) {
	c.Mu.Lock()
	c.Diagnostics = fn
	c.Mu.Unlock()
}

// Start waits for the optional test gate, then records successful server admission.
func (c *Client) Start(ctx context.Context) error {
	if c.StartGate != nil {
		select {
		case <-c.StartGate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if c.StartErr != nil {
		return c.StartErr
	}
	if c.StartAdmission != nil {
		if err := c.StartAdmission(); err != nil {
			return err
		}
	}
	c.Mu.Lock()
	c.Started = true
	c.Mu.Unlock()
	c.Owner.Mu.Lock()
	c.Owner.Active++
	c.Owner.Peak = max(c.Owner.Peak, c.Owner.Active)
	c.Owner.Mu.Unlock()
	return nil
}

// Stop waits for the optional test gate and records the first verified stop.
func (c *Client) Stop() error {
	if c.StopGate != nil {
		<-c.StopGate
	}
	c.Mu.Lock()
	if c.StopErr != nil {
		err := c.StopErr
		c.Mu.Unlock()
		return err
	}
	if c.Stopped {
		c.Mu.Unlock()
		return nil
	}
	c.Stopped = true
	started := c.Started
	c.Mu.Unlock()
	if started {
		c.Owner.Mu.Lock()
		c.Owner.Active--
		c.Owner.Mu.Unlock()
	}
	return nil
}

// Record appends one observed call to the client log.
func (c *Client) Record(value string) {
	c.Mu.Lock()
	c.Calls = append(c.Calls, value)
	c.Mu.Unlock()
}
func (c *Client) send(path, call string, boundary insight.Boundary) (int, error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.Calls = append(c.Calls, call)
	c.WireVersion++
	if c.Boundaries == nil {
		c.Boundaries = make(map[string]insight.Boundary)
		c.Versions = make(map[string]int)
		c.Publications = make(map[string]insight.DiagnosticPublication)
	}
	c.Boundaries[path], c.Versions[path] = boundary, c.WireVersion
	return c.WireVersion, nil
}

// OpenFile records an open and assigns a wire version to the source boundary.
func (c *Client) OpenFile(_ context.Context, path, language, text string, boundary insight.Boundary) (int, error) {
	c.noteText(path, text)
	return c.send(path, "open:"+filepath.Base(path)+":"+language+":"+text, boundary)
}

// UpdateFile records a change and advances its wire version and boundary.
func (c *Client) UpdateFile(_ context.Context, path, text string, boundary insight.Boundary) (int, error) {
	c.noteText(path, text)
	return c.send(path, "change:"+filepath.Base(path)+":"+text, boundary)
}

func (c *Client) noteText(path, text string) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	if c.Texts == nil {
		c.Texts = make(map[string]string)
	}
	c.Texts[path] = text
}

// RelabelFile records a new source identity for unchanged text in the same
// context; it sends nothing and keeps the version.
func (c *Client) RelabelFile(path, text string, boundary insight.Boundary) (int, bool) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	old, ok := c.Boundaries[path]
	same := boundary
	same.Source = old.Source
	if !ok || c.Texts[path] != text || !reflect.DeepEqual(old, same) {
		return 0, false
	}
	c.Calls = append(c.Calls, "relabel:"+filepath.Base(path))
	c.Boundaries[path] = boundary
	return c.Versions[path], true
}

// CloseFile records a document close.
func (c *Client) CloseFile(_ context.Context, path string) {
	c.Record("close:" + filepath.Base(path))
}

// NotifyWatchedFilesChanged records each event of a watched-file
// notification and the size of the notification.
func (c *Client) NotifyWatchedFilesChanged(_ context.Context, files []lspclient.WatchedFile) {
	c.Mu.Lock()
	for _, file := range files {
		c.Calls = append(c.Calls, fmt.Sprintf("watch:%s:%d", filepath.Base(file.Path), file.Type))
	}
	c.WatchBatches = append(c.WatchBatches, len(files))
	c.Mu.Unlock()
}

// NotifySave records a before-save or after-save provider notification.
func (c *Client) NotifySave(_ context.Context, _ string, text string, _ int, before bool) error {
	phase := "didSave:"
	if before {
		phase = "willSave:"
	}
	c.Record(phase + text)
	return nil
}

// RequestCompletions returns a canned completion at the recorded wire version.
func (c *Client) RequestCompletions(_ context.Context, path string, _, _ int, trigger insight.LSPCompletionContext) (insight.LSPCompletionResponse, error) {
	c.Record("complete")
	c.Mu.Lock()
	defer c.Mu.Unlock()
	return insight.LSPCompletionResponse{WireVersion: c.Versions[path], JSON: []byte(`[{"label":"ok"}]`)}, nil
}

// Publication constructs a diagnostic reply for the recorded source boundary without delivering it.
func (c *Client) Publication(path string, ds []insight.LSPDiagnostic) insight.DiagnosticPublication {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.Sequence++
	v := c.Versions[path]
	return insight.DiagnosticPublication{Boundary: c.Boundaries[path], Sequence: c.Sequence,
		WireVersion: v, ReportedVersion: &v, Diagnostics: ds}
}

// Emit stores a diagnostic publication and sends it to the registered callback.
func (c *Client) Emit(p insight.DiagnosticPublication) {
	c.Mu.Lock()
	fn := c.Diagnostics
	if c.Publications == nil {
		c.Publications = make(map[string]insight.DiagnosticPublication)
	}
	c.Publications[p.Boundary.Source.Path] = p
	c.Mu.Unlock()
	if fn != nil {
		fn(p)
	}
}

// Snapshot copies the call log under the client lock.
func (c *Client) Snapshot() []string {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	return append([]string(nil), c.Calls...)
}

// Snapshot copies the retained client list under the runtime lock.
func (r *Runtime) Snapshot() []*Client {
	r.Mu.Lock()
	defer r.Mu.Unlock()
	return append([]*Client(nil), r.Clients...)
}

// AwaitDiagnostics returns or creates a diagnostic for the current wire version.
func (c *Client) AwaitDiagnostics(_ context.Context, path string) (insight.DiagnosticPublication, bool) {
	c.Record("await:" + filepath.Base(path))
	c.Mu.Lock()
	p, ok := c.Publications[path]
	current := ok && p.Boundary.Equal(c.Boundaries[path]) && p.WireVersion == c.Versions[path]
	c.Mu.Unlock()
	if !current {
		p = c.Publication(path, []insight.LSPDiagnostic{{Message: "probe diagnostic", Severity: 1}})
		c.Emit(p)
	}
	return p, true
}

// Evidence returns a detached copy of configured server evidence.
func (c *Client) Evidence() []string {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	return append([]string(nil), c.EvidenceLines...)
}

// ErrorMessage returns the configured error until the connection stops.
func (c *Client) ErrorMessage() string {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	if c.Stopped {
		return ""
	}
	return c.ErrorText
}

// OnUnopenedDiagnostics sets the callback for project diagnostics on files never opened by the client.
func (c *Client) OnUnopenedDiagnostics(fn func(string, insight.DiagnosticPublication)) {
	c.Mu.Lock()
	c.Unopened = fn
	c.Mu.Unlock()
}

// EmitUnopened sends a server publication for a file that the client did not
// open, as a project-scoped server does.
func (c *Client) EmitUnopened(path string, ds ...insight.LSPDiagnostic) {
	c.Mu.Lock()
	c.Sequence++
	p := insight.DiagnosticPublication{Sequence: c.Sequence, WireVersion: 1, Diagnostics: ds}
	fn := c.Unopened
	c.Mu.Unlock()
	if fn != nil {
		fn(path, p)
	}
}

// HeldClient is a Client whose AwaitDiagnostics answers only after Release is
// closed. It closes Entered when the request arrives, so a test can change the
// source while the answer is in flight.
type HeldClient struct {
	Client
	Entered chan struct{}
	Release chan struct{}
}

// AwaitDiagnostics holds the answer until Release closes or ctx ends.
func (c *HeldClient) AwaitDiagnostics(ctx context.Context, path string) (insight.DiagnosticPublication, bool) {
	p := c.Publication(path, []insight.LSPDiagnostic{{Message: "finding from the original source", Severity: insight.DiagError}})
	close(c.Entered)
	select {
	case <-ctx.Done():
		return insight.DiagnosticPublication{}, false
	case <-c.Release:
		return p, true
	}
}

// HeldRuntime always hands out the one HeldClient.
type HeldRuntime struct{ Client *HeldClient }

// NewClient returns the held client.
func (r HeldRuntime) NewClient(setting.LSPServerSpec, string, func() error) lspclient.Client {
	return r.Client
}
