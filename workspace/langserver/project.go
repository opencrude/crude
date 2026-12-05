package langserver

import (
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"crude/insight/facts"
	"crude/internal/fileuri"
	"crude/types/insight"
	"crude/types/setting"
)

// projectFactPrefix marks facts that a project producer reported for a file
// that no document holds. The prefix keeps them apart from canonical and
// probe sources, which use document identities. checkedFactPrefix marks the
// result Crude kept from a closed view of the file as it is on disk, from a
// server that does not report unopened files itself: Crude, not the server,
// must check that file again when it changes.
const (
	projectFactPrefix = "unopened:"
	checkedFactPrefix = "checked:"
)

// lspBusyClient is implemented by transports that report the server's own
// work-done progress.
type lspBusyClient interface{ Busy() bool }

// A server's project report is settled after it has been idle and quiet this
// long. Older results for files that no view holds then give way to it.
const lspProjectSettleQuiet = 3 * time.Second

// lspUnopenedDiagnostics is implemented by transports that report
// diagnostics for files the client has not opened.
type lspUnopenedDiagnostics interface {
	OnUnopenedDiagnostics(func(path string, p insight.DiagnosticPublication))
}

func isProjectFact(b insight.Boundary) bool {
	return b.Source.Kind == insight.SourceDisk &&
		(strings.HasPrefix(b.Source.DocumentID, projectFactPrefix) || isCheckedFact(b))
}

func isCheckedFact(b insight.Boundary) bool {
	return b.Source.Kind == insight.SourceDisk && strings.HasPrefix(b.Source.DocumentID, checkedFactPrefix)
}

// SetProjectProducers replaces the set of project-scoped servers. A project
// producer starts without an open document, inside the same process
// admission as document servers, when language servers may start for this
// workspace. Producers outside the workspace root are ignored. A removed
// producer stops when no document uses its server, and its facts go away.
func (m *Manager) SetProjectProducers(producers []insight.LSPProjectProducer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setProjectProducersLocked(producers)
}

func (m *Manager) setProjectProducersLocked(producers []insight.LSPProjectProducer) {
	if m.closed {
		return
	}
	next := make(map[string]insight.LSPProjectProducer, len(producers))
	for _, producer := range producers {
		root := filepath.Clean(producer.Root)
		if !filepath.IsAbs(root) || strings.TrimSpace(producer.Spec.Command) == "" ||
			m.workspaceRoot == "" || !pathWithin(m.workspaceRoot, root) {
			continue
		}
		producer.Root = root
		producer.Spec = setting.CloneLSPServerSpec(producer.Spec)
		next[lspServerKey(fileuri.FromPath(root), producer.Spec)] = producer
	}
	for key := range m.projects {
		if _, kept := next[key]; kept {
			continue
		}
		if state := m.states[key]; state != nil && m.documentCountLocked(key) == 0 {
			m.retireLocked(state)
		}
		m.removeProjectFactsLocked(func(b insight.Boundary) bool { return b.Context.ID == key })
	}
	m.projects = next
	m.projectOrder = make([]string, 0, len(next))
	for key := range next {
		m.projectOrder = append(m.projectOrder, key)
	}
	sort.Slice(m.projectOrder, func(i, j int) bool {
		a, b := m.projectOrder[i], m.projectOrder[j]
		if x, y := m.projectFilesLocked(a), m.projectFilesLocked(b); x != y {
			return x > y
		}
		return a < b
	})
	m.requestProjectCheckLocked()
	m.recomputeActiveStatusLocked()
	if len(next) > 0 || len(m.states) > 0 {
		m.signalLocked()
	}
}

// ProjectProducers returns the current project-scoped servers.
func (m *Manager) ProjectProducers() []insight.LSPProjectProducer {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]insight.LSPProjectProducer, 0, len(m.projects))
	for _, key := range m.projectOrder {
		producer := m.projects[key]
		producer.Spec = setting.CloneLSPServerSpec(producer.Spec)
		out = append(out, producer)
	}
	return out
}

func (m *Manager) projectFilesLocked(key string) int {
	if m.inventory != nil {
		if group := m.inventory.byKey[key]; group != nil {
			return len(group.paths)
		}
	}
	return 0
}

// projectWantedLocked reports whether a project producer may run now. It uses
// the same switches as editor documents: trust, the master switch, automatic
// start or an explicit start, and pause.
func (m *Manager) projectWantedLocked(key string) bool {
	_, ok := m.projects[key]
	return (ok || key == m.checkTarget && m.checkLaunch && m.projectCheckAllowedLocked() || m.workspacePullLocked(m.states[key])) && !m.projectWatchUnreliable && !m.paused && m.editorActiveLocked()
}

func (m *Manager) removeProjectFactsLocked(match func(insight.Boundary) bool) {
	if m.facts() == nil {
		return
	}
	if m.facts().RemoveMatching(func(b insight.Boundary) bool { return isProjectFact(b) && match(b) }) > 0 {
		m.bumpVersionLocked()
	}
}

// receiveUnopenedDiagnostics publishes a server's report about a file that no
// document holds. For discovered files the same resolved root and launch own
// the disk report and the editor; an enclosing root cannot claim it first.
func (m *Manager) receiveUnopenedDiagnostics(key string, owner *lspClientState, path string, p insight.DiagnosticPublication) {
	path = filepath.Clean(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forceFallback || m.facts() == nil || m.closed || m.paused || m.projectWatchUnreliable || m.analysisErrorLocked() != nil ||
		m.states[key] != owner || owner.closing || owner.stopped || owner.teardownErr != nil || owner.instance == "" {
		return
	}
	root, err := fileuri.ToPath(owner.rootURI)
	if err != nil || !filepath.IsAbs(path) || m.workspaceRoot == "" || !pathWithin(m.workspaceRoot, path) || !pathWithin(root, path) {
		return
	}
	// Servers that check only open files clear a file's results when it
	// closes (the protocol asks them to). That empty report says nothing about
	// the file on disk, so it neither replaces Crude's own result nor marks
	// the server as one that reports the project. Only a server that reports
	// problems in closed files, or is known to, speaks for the project.
	if len(p.Diagnostics) == 0 && !p.Limited && !m.reportsProjectLocked(key, owner) {
		// Clear this server's own unsolicited result, not a retained disk view.
		if previous, ok := m.facts().Snapshot(projectFactPrefix + path); !ok || previous.Boundary.Context.ID != key {
			return
		}
	}
	if assigned := m.projectOwnerLocked(path); assigned != "" && assigned != key {
		return
	}
	if m.diskPullLanguageLocked(path, key) != "" {
		// A complete disk pull includes the native push's type errors as well
		// as analyzer findings. Do not let a later sparse push erase it.
		result, attempted := m.checkResults[path]
		if attempted && result.key == key && result.outcome == "" || m.facts().CurrentDocument(checkedFactPrefix+path, key) {
			return
		}
	}
	owner.reportedAt = time.Now()
	if m.documents[path] != nil {
		return
	}
	// This is a notification. The publisher records capacity limits; there
	// is no request to fail or acknowledge on an obsolete report.
	_ = m.publishProjectFactLocked(key, owner, root, path, projectFactPrefix, p)
}

func (m *Manager) projectOwnerLocked(path string) string {
	if m.inventory != nil {
		return m.inventory.owners[path]
	}
	return ""
}

// publishProjectFactLocked stores one file's result that no open view owns.
// Before discovery, prefer a more specific root to an enclosing one. Keep
// independent same-root producers separate until assembly can choose.
func (m *Manager) publishProjectFactLocked(key string, owner *lspClientState, root, path, prefix string, p insight.DiagnosticPublication) error {
	assigned := m.projectOwnerLocked(path)
	if assigned != "" && assigned != key {
		return errProbeStateChanged
	}
	store := m.facts()
	unknown := []string{
		"The file is not open; the server reported it from its view of the project.",
		"Complete dependency and build graph has not been established.",
		"Executable digest is unverified; tool identity describes launch configuration only.",
	}
	boundary := insight.Boundary{
		Source: insight.Source{WorkspaceGeneration: m.sources.Generation(), DocumentID: prefix + path,
			Path: path, Lifetime: owner.instance, Revision: 1, Kind: insight.SourceDisk},
		Context:  insight.Context{ID: key, Root: root, Generation: owner.epoch + 1, UnknownInputs: unknown},
		Producer: insight.Producer{InstanceID: owner.instance, Provider: owner.cmd, ToolIdentity: "launch-config:" + key},
	}
	for _, id := range []string{projectFactPrefix + path, checkedFactPrefix + path} {
		if current, ok := store.Snapshot(id); assigned == "" && ok && current.Boundary.Context.ID != key && current.State != insight.Stale {
			currentRoot := current.Boundary.Context.Root
			if root == currentRoot || !pathWithin(currentRoot, root) {
				return errProbeStateChanged
			}
		}
	}
	p.Boundary = boundary
	if prefix == checkedFactPrefix && !m.projectPublicationFitsLocked(p) {
		return facts.ErrLimit
	}
	store.RemoveMatching(func(b insight.Boundary) bool {
		return b.Source.Path == path && b.Source.DocumentID != boundary.Source.DocumentID
	})
	if err := store.Observe(boundary); err != nil {
		m.noteDiagnosticLimitLocked(err)
		return err
	}
	m.factSequence++
	p.Boundary, p.Sequence, p.WireVersion = boundary, m.factSequence, 1
	p.ReportedVersion = nil
	p.Diagnostics = slices.Clone(p.Diagnostics)
	_, err := store.Publish(p)
	if err != nil && !errors.Is(err, facts.ErrSequence) {
		m.noteDiagnosticLimitLocked(err)
	} else if err == nil && !p.Limited {
		m.dropCheckResultLocked(path)
	}
	m.bumpVersionLocked()
	return err
}

// retainDiskViewLocked keeps the result of a closed view of the file on disk
// as the file's project result, bound to the same server instance. A result
// that is out of date or from another instance is marked out of date instead.
func (m *Manager) retainDiskViewLocked(path string, doc *lspDocument) {
	if m.facts() == nil {
		return
	}
	store := m.facts()
	answer, ok := store.Snapshot(doc.source.DocumentID)
	state := m.states[doc.key]
	root, err := "", error(nil)
	if state != nil {
		root, err = fileuri.ToPath(state.rootURI)
	}
	if m.projectWatchUnreliable || !ok || answer.ID == "" || answer.State == insight.Stale || answer.Limited || err != nil || state == nil ||
		state.closing || state.stopped || state.instance == "" || answer.Boundary.Producer.InstanceID != state.instance ||
		answer.Boundary.Source != doc.source {
		if store.RemoveMatching(func(b insight.Boundary) bool { return b.Source == doc.source }) > 0 {
			m.bumpVersionLocked()
		}
		return
	}
	prefix := checkedFactPrefix
	if m.reportsProjectLocked(doc.key, state) {
		prefix = projectFactPrefix
	}
	store.RemoveMatching(func(b insight.Boundary) bool { return b.Source == doc.source })
	// A clean background answer needs only a receipt. Do not fill the
	// editor store or every shell snapshot with thousands of empty reports.
	if prefix == checkedFactPrefix && m.checkPaths[path] && len(answer.Diagnostics) == 0 && m.inventory != nil && m.inventory.owners[path] == doc.key {
		m.rememberProjectCheckLocked(path, state.cmd, doc.key, "")
		return
	}
	// Closing the view cannot fail if its diagnostic result is not retained.
	_ = m.publishProjectFactLocked(doc.key, state, root, path, prefix, insight.DiagnosticPublication{
		Diagnostics: answer.Diagnostics, Detail: answer.Detail})
}

// reportsProjectLocked reports whether the server reports files that are not
// open: the project scope is declared, or this exact launch offers
// workspace diagnostics that Crude requests.
func (m *Manager) reportsProjectLocked(key string, state *lspClientState) bool {
	// A provider that negotiated workspace pull but stopped answering cannot
	// reserve every closed file on the strength of its catalog declaration.
	// Keep any exact reports it already sent; disk checks fill the gaps.
	if m.forceFallback || state != nil && state.workspacePull.failed {
		return false
	}
	_, declared := m.projects[key]
	return declared || m.workspacePullLocked(state)
}

// settleProjectReportLocked runs once per server instance, when it is idle
// and has reported nothing for lspProjectSettleQuiet. A new instance reports
// only files that still have problems, so results that earlier, stopped
// instances of this server gave for files no view holds would otherwise stay
// as out-of-date rows forever.
func (m *Manager) settleProjectReportLocked(key string, state *lspClientState, now time.Time) {
	if state.settled || state.status != insight.LSPConnected || state.client == nil || state.closing || state.stopped || state.instance == "" {
		return
	}
	last := state.connectedAt
	if state.reportedAt.After(last) {
		last = state.reportedAt
	}
	if now.Sub(last) < lspProjectSettleQuiet {
		return
	}
	if busy, ok := state.client.(lspBusyClient); ok && busy.Busy() {
		return
	}
	state.settled = true
	if m.facts() == nil {
		return
	}
	root, err := fileuri.ToPath(state.rootURI)
	if err != nil {
		return
	}
	live := make(map[string]bool, len(m.states))
	for _, other := range m.states {
		if other.instance != "" && other.client != nil && !other.closing && !other.stopped {
			live[other.instance] = true
		}
	}
	// Crude's current results for closed files are not the old server's
	// report: they stay until the file or the configuration changes.
	store := m.facts()
	checked := make(map[string]bool)
	for _, fact := range store.All() {
		if isCheckedFact(fact.Boundary) && fact.State != insight.Stale {
			checked[fact.Boundary.Source.DocumentID] = true
		}
	}
	if store.RemoveMatching(func(b insight.Boundary) bool {
		path := b.Source.Path
		return b.Context.ID == key && m.documents[path] == nil && !live[b.Producer.InstanceID] &&
			!checked[b.Source.DocumentID] && pathWithin(root, path)
	}) > 0 {
		m.bumpVersionLocked()
		m.requestProjectCheckLocked()
	}
}

func (m *Manager) noteDiagnosticLimitLocked(err error) {
	if !errors.Is(err, facts.ErrLimit) {
		return
	}
	m.summary.note(err.Error())
	m.bumpVersionLocked()
}
