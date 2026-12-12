package lspclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/charmbracelet/x/powernap/pkg/lsp"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"

	"crude/insight/catalog"
	"crude/types/insight"
)

// Pull diagnostics (LSP 3.17). The design follows the specification's
// implementation considerations and VS Code's language client
// (vscode-languageserver-node client/src/common/diagnostic.ts): pull the
// document the user changes, pull the other open documents after it when the
// server declares inter-file dependencies, pull everything again on
// workspace/diagnostic/refresh, and keep a workspace request open when the
// server offers workspace diagnostics. Push (publishDiagnostics) keeps working
// beside it; each source is one part of a document's publication.
//
// Ordinary document pulls require an open document. Some providers return
// an empty report for unopened files. Only a provider with explicit catalog
// evidence of disk support may use PullDiskDiagnostics.

const (
	pushPart = "push"
	pullPart = "pull\x00"
	// Pause a silent provider after this many independent timeouts.
	pullTimeoutLimit = 3
)

var (
	// A pull that has no answer in this time leaves the push part alone.
	pullTimeout = 20 * time.Second
	// VS Code's background scheduler waits this long between documents.
	interFileSpacing = 500 * time.Millisecond
)

// ErrWorkspacePullRefresh ends a workspace pull that the server asked to
// start again (workspace/diagnostic/refresh or ServerCancelled).
var ErrWorkspacePullRefresh = errors.New("the language server asked for its workspace diagnostics again")

// ErrDiskDiagnosticsUnavailable means the running provider does not offer a
// diagnostic request for the file.
var ErrDiskDiagnosticsUnavailable = errors.New("the language server does not offer this file check")

// PullDiskDiagnostics uses the live document diagnostic capability, but
// creates no document state and sends no text or editor notifications.
func (l *LSPIntegration) PullDiskDiagnostics(ctx context.Context, path, language string) (insight.DiagnosticPublication, error) {
	l.mu.Lock()
	launch, client := l.launch, l.client
	if launch == nil || client == nil || l.openFiles[path] != nil {
		l.mu.Unlock()
		return insight.DiagnosticPublication{}, context.Canceled
	}
	ids := launch.pull.documentIdentifiers(path, language)
	if len(ids) == 0 {
		l.mu.Unlock()
		return insight.DiagnosticPublication{}, ErrDiskDiagnosticsUnavailable
	}
	launch.pull.wg.Add(1)
	l.mu.Unlock()
	defer launch.pull.wg.Done()

	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(launch.pull.work, cancel)
	defer stop()
	defer cancel()
	var all []protocol.Diagnostic
	for _, id := range ids {
		if id == commandDiagnosticID {
			return insight.DiagnosticPublication{}, ErrDiskDiagnosticsUnavailable
		}
		documentPulls.Inc()
		raw, err := client.RequestDocumentDiagnostics(ctx, protocol.URIFromPath(path), id, "")
		if err != nil {
			return insight.DiagnosticPublication{}, err
		}
		part, _, ok := documentReportPart(raw, &documentPull{})
		if !ok {
			return insight.DiagnosticPublication{}, errors.New("the language server did not send a full report")
		}
		all = append(all, part.diags...)
	}
	l.mu.Lock()
	valid := l.launch == launch && l.openFiles[path] == nil && ctx.Err() == nil
	if valid {
		for _, provider := range launch.pull.providers {
			if slices.Contains(ids, provider.Identifier) && selectorMatches(provider.Selector, path, language) {
				provider.silence.reset(launch.pull.issued)
			}
		}
	}
	l.mu.Unlock()
	if !valid {
		return insight.DiagnosticPublication{}, context.Canceled
	}
	diags, limited, detail := transportDiagnostics(all)
	return insight.DiagnosticPublication{Diagnostics: diags, Limited: limited, Detail: detail}, nil
}

// diagnosticPart is one source's report for the document's current version.
type diagnosticPart struct {
	diags []protocol.Diagnostic
	// raw holds the original protocol objects for code actions; nil when they
	// are unavailable or ambiguous. envelope is a push's own notification,
	// which code actions check as it arrived when it is the only part.
	raw      []json.RawMessage
	envelope json.RawMessage
	// unversioned marks a push without a document version.
	unversioned bool
}

// documentPull is one provider's pull state for one open document.
type documentPull struct {
	cancel   context.CancelFunc
	done     chan struct{}
	version  int // version of the request in flight
	inFlight bool
	timedOut bool
	again    bool // pull again for the current version when this one ends
	// resultID and kept are the last full report, which an "unchanged"
	// answer refers to.
	resultID string
	kept     diagnosticPart
}

// pullProvider is one provider of a launch: the static capability (key "")
// or one dynamic registration ID.
type pullProvider struct {
	lsp.DiagnosticSupport
	silence pullSilence
}

// Several documents can wait on the same slow analysis. Only a request
// started after the last timeout can establish another period of silence.
// A response also fences off timeouts from requests already in flight.
type pullSilence struct {
	through uint64
	count   int
}

func (s *pullSilence) timeout(request, issued uint64) {
	if request > s.through {
		s.through = issued
		s.count++
	}
}

func (s *pullSilence) reset(issued uint64) {
	s.through, s.count = issued, 0
}

func (s *pullSilence) paused() bool { return s.count >= pullTimeoutLimit }

// An empty push may cover fewer checks than a document request. Keep it
// pending until the server answers, including a refusal for this file kind.
// A timeout is not a refusal and cannot confirm the file is clean.
func (s *openFileState) incompletePull(p *pullState, path string) bool {
	for _, pull := range s.pulls {
		if pull.inFlight || pull.timedOut && pull.version == s.version {
			return true
		}
	}
	if p != nil {
		for _, provider := range p.providers {
			if provider.silence.paused() && selectorMatches(provider.Selector, path, s.languageID) {
				if _, answered := s.parts[pullPart+provider.Identifier]; !answered {
					return true
				}
			}
		}
	}
	return false
}

// pullState belongs to one launch. Its maps are guarded by LSPIntegration.mu;
// work ends with the launch and wg joins its goroutines.
type pullState struct {
	work           context.Context
	stopWork       context.CancelFunc
	wg             sync.WaitGroup
	issued         uint64 // document request order within this launch
	providers      map[string]*pullProvider
	command        *catalog.DiagnosticCommand
	commandSlot    chan struct{}
	commandSilence pullSilence

	// background queues documents of inter-file providers, by identifier.
	background map[string][]string
	running    map[string]bool
	// workspaceResults are the result IDs of workspace reports, by identifier.
	workspaceResults map[string]map[protocol.DocumentURI]string
	// workspaceReported are the documents that the last complete workspace
	// report named, by identifier (see pullWorkspace).
	workspaceReported map[string]map[protocol.DocumentURI]bool
	workspaceCancel   context.CancelCauseFunc
	partial           map[string]func(json.RawMessage)
}

var partialTokens atomic.Uint64

func newPullState() *pullState {
	work, stop := context.WithCancel(context.Background())
	return &pullState{work: work, stopWork: stop, providers: map[string]*pullProvider{},
		background: map[string][]string{}, running: map[string]bool{},
		workspaceResults: map[string]map[protocol.DocumentURI]string{}, workspaceReported: map[string]map[protocol.DocumentURI]bool{},
		partial: map[string]func(json.RawMessage){}}
}

// registerPullHandlers installs the server requests of pull diagnostics.
func (l *LSPIntegration) registerPullHandlers(launch *lspLaunch, client *lsp.Client) {
	client.RegisterHandler("client/registerCapability", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		return nil, l.registerCapabilities(launch, params)
	})
	client.RegisterHandler("client/unregisterCapability", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		return nil, l.unregisterCapabilities(launch, params)
	})
	client.RegisterHandler("workspace/diagnostic/refresh", func(context.Context, string, json.RawMessage) (any, error) {
		l.refreshDiagnostics(launch)
		return nil, nil
	})
}

// installStaticProviderLocked records the initialize capability when the
// launch becomes the integration's client.
func installStaticProviderLocked(launch *lspLaunch, client *lsp.Client) {
	if support, ok, err := client.DiagnosticProvider(); ok && err == nil {
		launch.pull.providers[""] = &pullProvider{DiagnosticSupport: support}
	}
}

// Registrations are keyed by registration ID, but requests, result IDs and
// displayed parts are keyed by diagnostic identifier. Several registrations
// (or the static provider) may select the same document and identifier.
func (l *LSPIntegration) registerCapabilities(launch *lspLaunch, params json.RawMessage) error {
	var request struct {
		Registrations []struct {
			ID, Method      string
			RegisterOptions json.RawMessage `json:"registerOptions"`
		} `json:"registrations"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return err
	}
	diagnostics := map[string]*pullProvider{}
	completions := map[string]registeredCompletion{}
	for _, r := range request.Registrations {
		if r.ID == "" {
			return errors.New("missing language server registration ID")
		}
		switch r.Method {
		case lsp.MethodWorkspaceDidChangeConfiguration:
			// Configuration is immutable for this launch. The client sends its
			// initial settings after initialized and answers scoped pulls. Any
			// settings change replaces the launch, so there is no live change
			// listener to install (or remove on unregister).
			if len(r.RegisterOptions) != 0 {
				var options protocol.DidChangeConfigurationRegistrationOptions
				if err := json.Unmarshal(r.RegisterOptions, &options); err != nil {
					return err
				}
			}
		case "textDocument/diagnostic":
			support, err := lsp.ParseDiagnosticSupport(r.RegisterOptions)
			if err != nil {
				return err
			}
			diagnostics[r.ID] = &pullProvider{DiagnosticSupport: support}
		case "textDocument/completion":
			var options struct {
				protocol.CompletionOptions
				DocumentSelector []json.RawMessage `json:"documentSelector"`
			}
			if err := json.Unmarshal(r.RegisterOptions, &options); err != nil {
				return err
			}
			selector, err := lsp.ParseDocumentSelector(options.DocumentSelector)
			if err != nil {
				return err
			}
			completions[r.ID] = registeredCompletion{selector, options.CompletionOptions}
		default:
			return errors.New("unsupported dynamic registration: " + r.Method)
		}
	}
	l.mu.Lock()
	if l.launch != launch {
		l.mu.Unlock()
		return errors.New("language server launch ended")
	}
	for id, provider := range diagnostics {
		provider.silence.reset(launch.pull.issued)
		launch.pull.providers[id] = provider
	}
	if len(completions) > 0 {
		if launch.completions == nil {
			launch.completions = make(map[string]registeredCompletion)
		}
		maps.Copy(launch.completions, completions)
	}
	l.finishRegistrationLocked(launch, len(diagnostics) > 0, len(completions) > 0)
	return nil
}

func (l *LSPIntegration) unregisterCapabilities(launch *lspLaunch, params json.RawMessage) error {
	var request struct { // Historical spelling in LSP 3.17.
		Unregisterations []struct{ ID, Method string } `json:"unregisterations"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return err
	}
	l.mu.Lock()
	if l.launch != launch {
		l.mu.Unlock()
		return nil
	}
	var diagnostics, completions bool
	for _, r := range request.Unregisterations {
		if r.ID == "" {
			continue
		}
		switch r.Method {
		case "textDocument/diagnostic":
			if _, ok := launch.pull.providers[r.ID]; ok {
				delete(launch.pull.providers, r.ID)
				diagnostics = true
			}
		case "textDocument/completion":
			if _, ok := launch.completions[r.ID]; ok {
				delete(launch.completions, r.ID)
				completions = true
			}
		}
	}
	l.finishRegistrationLocked(launch, diagnostics, completions)
	return nil
}

// finishRegistrationLocked reconciles one batch and unlocks before delivery.
func (l *LSPIntegration) finishRegistrationLocked(launch *lspLaunch, diagnostics, completions bool) {
	var deliveries []func()
	if diagnostics && l.client != nil {
		for path, state := range l.openFiles {
			ids := launch.pull.documentIdentifiers(path, state.languageID)
			for _, id := range ids {
				if state.pulls[id] == nil {
					l.pullIdentifierLocked(launch, path, state, id)
				}
			}
			removed := false
			for id, pull := range state.pulls {
				if slices.Contains(ids, id) {
					continue
				}
				if pull.inFlight {
					pull.cancel()
				}
				delete(state.pulls, id)
				if _, ok := state.parts[pullPart+id]; ok {
					delete(state.parts, pullPart+id)
					removed = true
				}
			}
			if removed || state.pendingClear {
				deliveries = append(deliveries, l.publishPartsLocked(launch, path, state))
			}
		}
	}
	notify := l.onAssistanceChanged
	l.signalLocked()
	l.mu.Unlock()
	for _, deliver := range deliveries {
		deliver()
	}
	if completions && notify != nil {
		notify()
	}
}

// A missing identifier is itself a valid wire identifier, not a wildcard.
func (p *pullState) documentIdentifiers(path, language string) []string {
	var ids []string
	for _, provider := range p.providers {
		if providerMatches(provider, path, language) && !slices.Contains(ids, provider.Identifier) {
			ids = append(ids, provider.Identifier)
		}
	}
	if len(ids) == 0 && p.command != nil && !p.commandSilence.paused() {
		return []string{commandDiagnosticID}
	}
	return ids
}

// RecheckByReopening reports whether a manual recheck can safely request a
// versioned push by reopening the server view. An unversioned empty push may
// be a close notification's clear, not a result for the reopened view.
func (l *LSPIntegration) RecheckByReopening(path string, observedSave bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.openFiles[filepath.Clean(path)]
	if l.launch == nil || state == nil || l.client == nil ||
		(!state.observedVersionedPush || observedSave) && !l.reopenAfterSave {
		return false
	}
	return l.launch.pull == nil || len(l.launch.pull.documentIdentifiers(path, state.languageID)) == 0
}

// RefreshDiagnostics lets Problems Refresh retry silent providers without
// restarting the server. Server-initiated refreshes do not reset this limit.
func (l *LSPIntegration) RefreshDiagnostics() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.launch == nil || l.client == nil || l.launch.pull == nil {
		return
	}
	p := l.launch.pull
	for _, provider := range p.providers {
		provider.silence.reset(p.issued)
	}
	p.commandSilence.reset(p.issued)
	l.refreshDiagnosticsLocked(l.launch)
}

// refreshDiagnostics answers workspace/diagnostic/refresh: pull every open
// document again and restart the workspace request.
func (l *LSPIntegration) refreshDiagnostics(launch *lspLaunch) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.launch != launch || l.client == nil {
		return
	}
	l.refreshDiagnosticsLocked(launch)
}

func (l *LSPIntegration) refreshDiagnosticsLocked(launch *lspLaunch) {
	for path, state := range l.openFiles {
		l.pullDocumentLocked(launch, path, state)
	}
	if launch.pull.workspaceCancel != nil {
		launch.pull.workspaceCancel(ErrWorkspacePullRefresh)
	}
}

// providerMatches reports whether a provider covers an open document. A
// filter matches by language, file scheme and LSP glob pattern.
func providerMatches(provider *pullProvider, path, languageID string) bool {
	if provider.silence.paused() {
		return false
	}
	return selectorMatches(provider.Selector, path, languageID)
}
func selectorMatches(selector []lsp.DiagnosticFilter, path, languageID string) bool {
	if selector == nil {
		return true
	}
	for _, filter := range selector {
		if filter.Notebook || filter.Language != "" && filter.Language != languageID || filter.Scheme != "" && filter.Scheme != "file" {
			continue
		}
		if filter.Pattern != "" {
			matched, err := doublestar.Match(filepath.ToSlash(filter.Pattern), filepath.ToSlash(path))
			if err != nil || !matched {
				continue
			}
		}
		return true
	}
	return false
}

// pullDocumentLocked asks once per wire identity, regardless of how many
// selectors match. Only an edit, save or explicit refresh supersedes a pull.
func (l *LSPIntegration) pullDocumentLocked(launch *lspLaunch, path string, state *openFileState) {
	if launch == nil || launch.pull == nil || l.client == nil {
		return
	}
	for _, id := range launch.pull.documentIdentifiers(path, state.languageID) {
		l.pullIdentifierLocked(launch, path, state, id)
	}
}

func (l *LSPIntegration) pullIdentifierLocked(launch *lspLaunch, path string, state *openFileState, identifier string) chan struct{} {
	if state.pulls == nil {
		state.pulls = map[string]*documentPull{}
	}
	pull := state.pulls[identifier]
	if pull == nil {
		pull = &documentPull{}
		state.pulls[identifier] = pull
	}
	if pull.inFlight {
		// As in VS Code, a new reason to pull cancels the request in
		// flight and pulls again when it ends: its answer may predate
		// the edit, save or refresh that asked.
		pull.again = true
		pull.cancel()
		return pull.done
	}
	ctx, cancel := context.WithTimeout(launch.pull.work, pullTimeout)
	pull.inFlight, pull.again, pull.version, pull.cancel, pull.done = true, false, state.version, cancel, make(chan struct{})
	launch.pull.issued++
	launch.pull.wg.Add(1)
	go l.runDocumentPull(ctx, documentPullRequest{launch: launch, client: l.client, path: path, state: state,
		identifier: identifier, ordinal: launch.pull.issued, pull: pull, done: pull.done, cancel: cancel, uri: state.uri, previous: pull.resultID})
	return pull.done
}

type documentPullRequest struct {
	launch        *lspLaunch
	client        *lsp.Client
	path          string
	state         *openFileState
	identifier    string
	ordinal       uint64
	pull          *documentPull
	done          chan struct{}
	cancel        context.CancelFunc
	uri, previous string
}

func (l *LSPIntegration) runDocumentPull(ctx context.Context, r documentPullRequest) {
	defer r.launch.pull.wg.Done()
	defer close(r.done)
	defer r.cancel()
	documentPulls.Inc()
	var raw json.RawMessage
	var commandPart diagnosticPart
	var err error
	command := r.identifier == commandDiagnosticID
	if command {
		commandPart, err = requestCommandDiagnostics(ctx, r.client, r.launch.pull.command, r.launch.pull.commandSlot, r.uri)
	} else {
		raw, err = r.client.RequestDocumentDiagnostics(ctx, protocol.DocumentURI(r.uri), r.identifier, r.previous)
	}
	cancelled, retrigger := lsp.DiagnosticRetrigger(err)
	if cancelled || errors.Is(ctx.Err(), context.Canceled) {
		cancelledPulls.Inc()
	}
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	l.mu.Lock()
	r.pull.inFlight = false
	state := r.state
	if l.launch != r.launch || l.client != r.client || l.openFiles[r.path] != state || state.pulls[r.identifier] != r.pull {
		l.mu.Unlock()
		return
	}
	r.pull.timedOut = timedOut
	current := r.pull.version == state.version && ctx.Err() == nil && !r.pull.again
	var deliver func()
	answered := false
	switch {
	case command && err == nil && current:
		if state.parts == nil {
			state.parts = map[string]diagnosticPart{}
		}
		delete(state.parts, pushPart)
		state.parts[pullPart+r.identifier] = commandPart
		answered = true
		deliver = l.publishPartsLocked(r.launch, r.path, state)
	case !command && err == nil:
		if part, resultID, ok := documentReportPart(raw, r.pull); ok {
			answered = current
			r.pull.resultID, r.pull.kept = resultID, part
			if current {
				if state.parts == nil {
					state.parts = map[string]diagnosticPart{}
				}
				state.parts[pullPart+r.identifier] = part
				deliver = l.publishPartsLocked(r.launch, r.path, state)
			}
		}
	case cancelled && retrigger:
		r.pull.again = true
	}
	p := r.launch.pull
	record := func(s *pullSilence) {
		if answered {
			s.reset(p.issued)
		} else if timedOut && !r.pull.again && !errors.Is(err, errCommandAdmission) {
			s.timeout(r.ordinal, p.issued)
		}
	}
	if command {
		record(&p.commandSilence)
	} else {
		for _, provider := range p.providers {
			if provider.Identifier == r.identifier && selectorMatches(provider.Selector, r.path, state.languageID) {
				record(&provider.silence)
			}
		}
	}
	if r.pull.again && !timedOut && slices.Contains(p.documentIdentifiers(r.path, state.languageID), r.identifier) {
		l.pullIdentifierLocked(r.launch, r.path, state, r.identifier)
	} else if answered && state.changed {
		state.changed = false
		l.queueInterFileLocked(r.launch, r.path, r.identifier)
	} else if current && !answered && state.pendingClear {
		deliver = l.publishPartsLocked(r.launch, r.path, state)
	}
	// A waiter for settled diagnostics counts a pull in flight as an
	// answer still to come; wake it whatever this pull's outcome.
	l.signalLocked()
	l.mu.Unlock()
	if deliver != nil {
		deliver()
	}
}

// documentReportPart reads a full or unchanged document report. An unchanged
// report repeats the kept full report for its result ID.
func documentReportPart(raw json.RawMessage, pull *documentPull) (diagnosticPart, string, bool) {
	var report struct {
		Kind     *string           `json:"kind"`
		ResultID string            `json:"resultId"`
		Items    []json.RawMessage `json:"items"`
	}
	if json.Unmarshal(raw, &report) != nil || report.Kind == nil {
		return diagnosticPart{}, "", false
	}
	switch *report.Kind {
	case "unchanged":
		if report.ResultID == "" || report.ResultID != pull.resultID {
			return diagnosticPart{}, "", false
		}
		return pull.kept, report.ResultID, true
	case "full", "":
		// Some servers serialize the required union tag as its zero value
		// (gopls's experimental document diagnostics). Accept only an
		// explicit array of items, not a missing or null report.
		if report.Items == nil || *report.Kind == "" && report.ResultID != "" {
			return diagnosticPart{}, "", false
		}
		part, ok := reportItemsPart(report.Items, validOriginalDiagnosticJSON(raw))
		return part, report.ResultID, ok
	}
	return diagnosticPart{}, "", false
}

// reportItemsPart decodes report items. Original objects are kept for code
// actions only when the whole report passed the strict original-JSON check.
func reportItemsPart(items []json.RawMessage, strict bool) (diagnosticPart, bool) {
	part := diagnosticPart{diags: make([]protocol.Diagnostic, 0, len(items))}
	for _, item := range items {
		var diagnostic protocol.Diagnostic
		if json.Unmarshal(item, &diagnostic) != nil {
			return diagnosticPart{}, false
		}
		part.diags = append(part.diags, diagnostic)
	}
	if strict && len(items) <= lsp.MaxCodeActionDiagnostics {
		part.raw = make([]json.RawMessage, len(items))
		for index, item := range items {
			part.raw[index] = bytes.Clone(item)
		}
	}
	return part, true
}

// pushDiagnosticPart turns one publishDiagnostics notification into the push
// part. The original items are kept only from a strictly valid envelope.
func pushDiagnosticPart(diags []protocol.Diagnostic, version *int32, originals []json.RawMessage) diagnosticPart {
	part := diagnosticPart{diags: diags, unversioned: version == nil}
	if len(originals) != 1 {
		return part
	}
	part.envelope = originals[0]
	if len(originals[0]) > lsp.MaxCodeActionDiagnosticBytes+(16<<10) || !validOriginalDiagnosticJSON(originals[0]) {
		return part
	}
	var envelope struct {
		Diagnostics []json.RawMessage `json:"diagnostics"`
	}
	if json.Unmarshal(originals[0], &envelope) != nil || len(envelope.Diagnostics) != len(diags) {
		return part
	}
	part.raw = envelope.Diagnostics
	return part
}

// publishPartsLocked publishes the union of the current version's parts:
// push first, then pull providers by identifier. It returns the callback
// delivery, which the caller runs after unlocking.
func (l *LSPIntegration) publishPartsLocked(launch *lspLaunch, path string, state *openFileState) func() {
	client := l.client
	keys := make([]string, 0, len(state.parts))
	for key := range state.parts {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b string) int {
		switch {
		case a == b:
			return 0
		case a == pushPart:
			return -1
		case b == pushPart:
			return 1
		case a < b:
			return -1
		}
		return 1
	})
	var diags []protocol.Diagnostic
	var raw []json.RawMessage
	exact, originals := true, true
	var seen map[insight.LSPDiagnostic]json.RawMessage
	if len(keys) > 1 {
		seen = make(map[insight.LSPDiagnostic]json.RawMessage)
	}
	for _, key := range keys {
		part := state.parts[key]
		exact = exact && !part.unversioned
		originals = originals && (part.raw != nil || len(part.diags) == 0)
		if seen == nil {
			diags, raw = part.diags, part.raw
			continue
		}
		for i, diagnostic := range part.diags {
			var original json.RawMessage
			if i < len(part.raw) {
				original = part.raw[i]
			}
			visible := projectDiagnostic(diagnostic)
			if previous, duplicate := seen[visible]; duplicate {
				// Display an identical problem once. Do not select one
				// provider's opaque action data if the originals disagree.
				originals = originals && bytes.Equal(previous, original)
				continue
			}
			seen[visible] = original
			diags = append(diags, diagnostic)
			raw = append(raw, original)
		}
	}
	state.pendingClear = len(diags) == 0 && state.incompletePull(launch.pull, path)
	if state.pendingClear {
		state.actionDiagnostics = codeActionDiagnosticAdjunct{}
		l.signalLocked()
		return func() {}
	}
	publication := insight.DiagnosticPublication{
		Boundary: cloneBoundary(state.boundary), WireVersion: state.version, Sequence: l.sequence + 1,
	}
	if exact {
		reported := state.version
		publication.ReportedVersion = &reported
	} else {
		// A push without a version arrived after this version was sent.
		publication.Arrival = true
	}
	// Only one bounded transient publication per synchronized document is kept
	// for protocol waiters. Product fact identity and validity live upstream.
	publication.Diagnostics, publication.Limited, publication.Detail = transportDiagnostics(diags)
	l.sequence = publication.Sequence
	state.publishedAt, state.publication = time.Now(), publication
	var envelope []json.RawMessage
	if push, ok := state.parts[pushPart]; ok && len(keys) == 1 {
		// The common push-only case keeps the server's own notification.
		if push.envelope != nil {
			envelope = []json.RawMessage{push.envelope}
		}
	} else if originals && exact {
		if items := raw; items != nil || len(diags) == 0 {
			if items == nil {
				items = []json.RawMessage{}
			}
			if data, err := json.Marshal(map[string]any{"uri": state.uri, "version": state.version, "diagnostics": items}); err == nil {
				envelope = []json.RawMessage{data}
			}
		}
	}
	state.actionDiagnostics = qualifyActionDiagnostics(state.text, publication, envelope)
	l.signalLocked()
	cb := l.onDiagnostics
	// The callback gets its own mutable containers, not the waiter's storage.
	publication = clonePublication(publication)
	return func() {
		if cb == nil {
			return
		}
		l.mu.Lock()
		current := l.launch == launch && l.client == client && l.openFiles[path] == state &&
			state.version == publication.WireVersion && equalBoundary(state.boundary, publication.Boundary) &&
			state.publication.Sequence == publication.Sequence
		l.mu.Unlock()
		if current {
			cb(publication)
		}
	}
}

// queueInterFileLocked pulls the server's other open documents after a
// change, one at a time, when the provider declares inter-file dependencies.
func (l *LSPIntegration) queueInterFileLocked(launch *lspLaunch, changed, identifier string) {
	for _, provider := range launch.pull.providers {
		if provider.Identifier != identifier || !provider.InterFileDependencies || provider.silence.paused() {
			continue
		}
		queue := launch.pull.background[identifier]
		for path := range l.openFiles {
			if path != changed && !slices.Contains(queue, path) {
				queue = append(queue, path)
			}
		}
		slices.Sort(queue)
		launch.pull.background[identifier] = queue
		if !launch.pull.running[identifier] && len(queue) > 0 {
			launch.pull.running[identifier] = true
			launch.pull.wg.Add(1)
			go l.runInterFile(launch, identifier)
		}
		return
	}
}

func (l *LSPIntegration) runInterFile(launch *lspLaunch, identifier string) {
	defer launch.pull.wg.Done()
	for {
		timer := time.NewTimer(interFileSpacing)
		select {
		case <-launch.pull.work.Done():
			timer.Stop()
			l.mu.Lock()
			launch.pull.running[identifier] = false
			l.mu.Unlock()
			return
		case <-timer.C:
		}
		l.mu.Lock()
		queue := launch.pull.background[identifier]
		if l.launch != launch || len(queue) == 0 {
			launch.pull.running[identifier] = false
			l.mu.Unlock()
			return
		}
		path := queue[0]
		launch.pull.background[identifier] = queue[1:]
		var done chan struct{}
		if state := l.openFiles[path]; state != nil && slices.Contains(launch.pull.documentIdentifiers(path, state.languageID), identifier) {
			done = l.pullIdentifierLocked(launch, path, state, identifier)
		}
		l.mu.Unlock()
		if done != nil {
			select {
			case <-done:
			case <-launch.pull.work.Done():
			}
		}
	}
}

// WorkspaceDiagnostics reports whether the server offers workspace
// diagnostics, so that it reports files that are not open when asked.
func (l *LSPIntegration) WorkspaceDiagnostics() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.launch == nil || l.launch.pull == nil || l.client == nil {
		return false
	}
	for _, provider := range l.launch.pull.providers {
		if provider.WorkspaceDiagnostics && !provider.silence.paused() {
			return true
		}
	}
	return false
}

// PullWorkspaceDiagnostics runs one workspace diagnostic request for each
// provider that offers it and returns when the server ends them. Reports for
// files that no document holds go to the unopened callback; an open document
// keeps its own pulls, which win over workspace reports. The caller decides
// when to ask again.
func (l *LSPIntegration) PullWorkspaceDiagnostics(ctx context.Context) error {
	l.mu.Lock()
	launch, client := l.launch, l.client
	if launch == nil || launch.pull == nil || client == nil {
		l.mu.Unlock()
		return errors.New("LSP client is unavailable")
	}
	var identifiers []string
	for _, provider := range launch.pull.providers {
		if provider.WorkspaceDiagnostics && !provider.silence.paused() && !slices.Contains(identifiers, provider.Identifier) {
			identifiers = append(identifiers, provider.Identifier)
		}
	}
	l.mu.Unlock()
	slices.Sort(identifiers)
	for _, identifier := range identifiers {
		if err := l.pullWorkspace(ctx, launch, client, identifier); err != nil {
			return err
		}
	}
	return nil
}

func (l *LSPIntegration) pullWorkspace(ctx context.Context, launch *lspLaunch, client *lsp.Client, identifier string) error {
	token := "crude-workspace-diagnostics-" + strconv.FormatUint(partialTokens.Add(1), 10)
	request, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(launch.pull.work, func() { cancel(context.Canceled) })
	defer stop()
	l.mu.Lock()
	if l.launch != launch {
		l.mu.Unlock()
		return errors.New("LSP client is unavailable")
	}
	results := launch.pull.workspaceResults[identifier]
	if results == nil {
		results = map[protocol.DocumentURI]string{}
		launch.pull.workspaceResults[identifier] = results
	}
	previous := make([]lsp.PreviousResultID, 0, len(results))
	for uri, value := range results {
		previous = append(previous, lsp.PreviousResultID{URI: uri, Value: value})
	}
	slices.SortFunc(previous, func(a, b lsp.PreviousResultID) int {
		switch {
		case a.URI < b.URI:
			return -1
		case a.URI > b.URI:
			return 1
		}
		return 0
	})
	launch.pull.workspaceCancel = cancel
	seen := map[protocol.DocumentURI]bool{}
	var malformed atomic.Bool
	launch.pull.partial[token] = func(value json.RawMessage) {
		if request.Err() == nil && !l.receiveWorkspaceReport(request, launch, identifier, value, seen) {
			malformed.Store(true)
		}
	}
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(launch.pull.partial, token)
		launch.pull.workspaceCancel = nil
		l.mu.Unlock()
	}()
	raw, err := client.RequestWorkspaceDiagnostics(request, identifier, previous, token)
	if errors.Is(context.Cause(request), ErrWorkspacePullRefresh) {
		return ErrWorkspacePullRefresh
	}
	if cancelled, retrigger := lsp.DiagnosticRetrigger(err); cancelled {
		if retrigger {
			return ErrWorkspacePullRefresh
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !l.receiveWorkspaceReport(request, launch, identifier, raw, seen) || malformed.Load() {
		return errors.New("the language server sent an invalid workspace diagnostic report")
	}
	l.clearUnreported(request, launch, identifier, seen)
	return nil
}

// clearUnreported clears the closed documents that the previous complete
// workspace report named and this one does not. csharp-ls reports only the
// documents that have problems: a closed file whose error was fixed through
// a file it uses dropped out of the report, and Problems kept the error as
// current.
func (l *LSPIntegration) clearUnreported(ctx context.Context, launch *lspLaunch, identifier string, seen map[protocol.DocumentURI]bool) {
	l.mu.Lock()
	if l.launch != launch || ctx.Err() != nil {
		l.mu.Unlock()
		return
	}
	previous := launch.pull.workspaceReported[identifier]
	launch.pull.workspaceReported[identifier] = maps.Clone(seen)
	cb := l.onUnopened
	type cleared struct {
		path        string
		publication insight.DiagnosticPublication
	}
	var clear []cleared
	for uri := range previous {
		if seen[uri] {
			continue
		}
		delete(launch.pull.workspaceResults[identifier], uri)
		path := l.uriToPath(uri)
		if _, open := l.openFiles[path]; open || !filepath.IsAbs(path) || cb == nil || l.sequence == math.MaxUint64 {
			continue
		}
		l.sequence++
		clear = append(clear, cleared{path, insight.DiagnosticPublication{Sequence: l.sequence, WireVersion: 1, WorkspacePull: true}})
	}
	l.mu.Unlock()
	for _, c := range clear {
		cb(c.path, c.publication)
	}
}

// receivePartialResult routes a $/progress value to the workspace request
// that owns its token. It reports false for ordinary work-done progress.
func (l *LSPIntegration) receivePartialResult(launch *lspLaunch, token string, value json.RawMessage) bool {
	if launch.pull == nil {
		return false
	}
	l.mu.Lock()
	handler := launch.pull.partial[token]
	l.mu.Unlock()
	if handler == nil {
		return false
	}
	handler(value)
	return true
}

// receiveWorkspaceReport applies a workspace report or partial result; the
// last report for a document wins, as the specification says.
func (l *LSPIntegration) receiveWorkspaceReport(ctx context.Context, launch *lspLaunch, identifier string, raw json.RawMessage, seen map[protocol.DocumentURI]bool) bool {
	if len(raw) > lsp.MaxWorkspaceDiagnosticBytes {
		return false
	}
	var report struct {
		Items []struct {
			URI      protocol.DocumentURI `json:"uri"`
			Kind     string               `json:"kind"`
			ResultID string               `json:"resultId"`
			Items    []json.RawMessage    `json:"items"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &report) != nil || report.Items == nil {
		return false
	}
	for _, item := range report.Items {
		if !filepath.IsAbs(l.uriToPath(item.URI)) {
			return false
		}
		switch item.Kind {
		case "full":
			if item.Items == nil {
				return false
			}
		case "unchanged":
			if item.ResultID == "" {
				return false
			}
		default:
			return false
		}
	}
	valid := true
	for _, item := range report.Items {
		path := l.uriToPath(item.URI)
		l.mu.Lock()
		if l.launch != launch || ctx.Err() != nil {
			l.mu.Unlock()
			return false
		}
		seen[item.URI] = true
		// A document the client holds is pulled for its own version.
		_, open := l.openFiles[path]
		cb := l.onUnopened
		var publication insight.DiagnosticPublication
		if item.Kind == "full" && !open && cb != nil && l.sequence != math.MaxUint64 {
			if part, ok := reportItemsPart(item.Items, false); ok {
				l.sequence++
				publication = insight.DiagnosticPublication{Sequence: l.sequence, WireVersion: 1, WorkspacePull: true}
				publication.Diagnostics, publication.Limited, publication.Detail = transportDiagnostics(part.diags)
			} else {
				valid = false
			}
		}
		// Only a full report actually consumed by the closed-file collection
		// can be the base of a later unchanged response. Releasing an open file
		// must not leave a token for a result the workspace never received.
		if results := launch.pull.workspaceResults[identifier]; results != nil && item.Kind == "full" {
			if publication.Sequence != 0 && item.ResultID != "" {
				results[item.URI] = item.ResultID
			} else {
				delete(results, item.URI)
			}
		}
		l.mu.Unlock()
		if publication.Sequence != 0 {
			cb(path, publication)
		}
	}
	return valid
}
