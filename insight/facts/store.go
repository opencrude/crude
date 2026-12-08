// Package facts owns bounded, published diagnostic answers, not text, servers,
// project discovery, permissions or admission. A single coordinator must feed
// ordered immutable boundaries and recheck source/producer authority when using
// answers. Observe is not an authentication mechanism.
package facts

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"
	"unicode/utf8"

	"crude/types/insight"
)

const (
	MaxTextBytes     = 64 << 10
	MaxIdentityBytes = 4096
	MaxUnknownInputs = 64
	MaxRetainedBytes = 16 << 20
	MaxReasonBytes   = 512
)

var (
	ErrInvalid  = errors.New("invalid diagnostic fact")
	ErrBoundary = errors.New("diagnostic boundary is not active")
	ErrSequence = errors.New("diagnostic sequence is not increasing")
	ErrVersion  = errors.New("diagnostic version mismatch")
	ErrLimit    = errors.New("diagnostic fact capacity exceeded")
)

type entry struct {
	boundary    insight.Boundary
	active      bool
	sequence    uint64
	answer      insight.Diagnostics
	weight      int
	publishedAt time.Time
	// changed is the store version of this entry's last observable change.
	// Readers compare it instead of copying unchanged payloads.
	changed uint64
}

// Store retains one batch per document, including stale batches. There is no
// eviction: capacity exhaustion must be surfaced by the coordinator. Inputs
// must not be mutated concurrently with a call; all retained and returned slices
// and pointers are detached, so mutation after return is safe.
type Store struct {
	mu              sync.RWMutex
	documents       map[string]*entry
	maxDocuments    int
	maxDiagnostics  int
	diagnosticCount int
	version         uint64
	retainedBytes   int
	// unblamed holds the paths that this store saw clean or saw change. Their
	// errors come from code, not from a server that cannot see the project
	// (see ContextSummary.SetupSuspects). Bounded by maxUnblamed.
	unblamed map[string]struct{}
}

// maxUnblamed bounds the paths a store remembers as clean or changed. Past it,
// every file with errors counts as a setup suspect again, as before.
const maxUnblamed = 1 << 16

// Version changes only with retained observations, never with reads or focus.
func (s *Store) Version() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.version
}

// Usage is a cheap, payload-free capacity observation for the coordinator.
type Usage struct {
	Documents, MaxDocuments     int
	Diagnostics, MaxDiagnostics int
	Bytes                       int
}

func (s *Store) Usage() Usage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Usage{len(s.documents), s.maxDocuments, s.diagnosticCount, s.maxDiagnostics, s.retainedBytes}
}

// CanPublishWithReserve checks the exact publication weight without changing
// the store. The coordinator serializes its background publication with other
// writers; this observation is not a reservation or an authority grant.
func (s *Store) CanPublishWithReserve(p insight.DiagnosticPublication, documents, diagnostics, bytes int) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e := s.documents[p.Boundary.Source.DocumentID]
	if e == nil {
		return validateBoundary(p.Boundary) == nil && len(s.documents)+1 <= s.maxDocuments-documents &&
			s.diagnosticCount+len(p.Diagnostics) <= s.maxDiagnostics-diagnostics &&
			s.retainedBytes+boundaryWeight(p.Boundary)+publicationWeight(p) <= MaxRetainedBytes-bytes
	}
	return len(s.documents) <= s.maxDocuments-documents &&
		s.diagnosticCount-len(e.answer.Diagnostics)+len(p.Diagnostics) <= s.maxDiagnostics-diagnostics &&
		s.retainedBytes-e.weight+boundaryWeight(e.boundary)+publicationWeight(p) <= MaxRetainedBytes-bytes
}

// ContextSummary counts only published, non-stale results, grouped by the
// authoritative context ID. FilesAffected means files with an error, not
// warnings only. Observation timestamps are store-owned and never provider data.
// Provider is the producer that published the results.
type ContextSummary struct {
	Provider                    string
	FilesTracked, FilesAffected int
	// SetupSuspects counts files with errors that were never clean and did
	// not change while Crude watched them. Only these suggest a server that
	// cannot find the project's headers, modules or settings; an error that
	// an edit causes, in the file or in a file it depends on, is code.
	SetupSuspects                        int
	Errors, Warnings, Information, Hints int
	LastDiagnostics                      time.Time
}

// ContextSummaries groups current results for paths accepted by include.
// A nil filter includes every path.
func (s *Store) ContextSummaries(include func(string) bool) map[string]ContextSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]ContextSummary)
	files := make(map[string]map[string]bool)
	for _, e := range s.documents {
		a := e.answer
		if a.ID == "" || a.State == insight.Stale || include != nil && !include(a.Boundary.Source.Path) {
			continue
		}
		id, path := a.Boundary.Context.ID, a.Boundary.Source.Path
		summary := out[id]
		if summary.Provider == "" {
			summary.Provider = a.Boundary.Producer.Provider
		}
		if files[id] == nil {
			files[id] = make(map[string]bool)
		}
		affected, tracked := files[id][path]
		if !tracked {
			summary.FilesTracked++
		}
		for _, d := range a.Diagnostics {
			switch d.Severity {
			case insight.DiagError:
				summary.Errors++
				affected = true
			case insight.DiagWarning:
				summary.Warnings++
			case insight.DiagInfo:
				summary.Information++
			case insight.DiagHint:
				summary.Hints++
			}
		}
		if affected && !files[id][path] {
			summary.FilesAffected++
			if _, ok := s.unblamed[path]; !ok {
				summary.SetupSuspects++
			}
		}
		files[id][path] = affected
		if e.publishedAt.After(summary.LastDiagnostics) {
			summary.LastDiagnostics = e.publishedAt
		}
		out[id] = summary
	}
	return out
}

// New bounds document slots and the TOTAL number of retained diagnostics.
// Zero diagnostic capacity is valid (only observed empty batches fit).
func New(maxDocuments, maxDiagnostics int) (*Store, error) {
	if maxDocuments <= 0 || maxDiagnostics < 0 {
		return nil, fmt.Errorf("%w: invalid capacities", ErrInvalid)
	}
	return &Store{documents: make(map[string]*entry), maxDocuments: maxDocuments,
		maxDiagnostics: maxDiagnostics, unblamed: make(map[string]struct{})}, nil
}

// NoteChanged records that a file changed while Crude watched it: its later
// errors come from the change, not from the project's setup.
func (s *Store) NoteChanged(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unblameLocked(path)
}

// Unblamed reports whether the store saw the file clean or saw it change.
func (s *Store) Unblamed(path string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.unblamed[path]
	return ok
}

func (s *Store) unblameLocked(path string) {
	if len(s.unblamed) < maxUnblamed {
		s.unblamed[path] = struct{}{}
	}
}

// Observe installs the coordinator's current boundary. A changed boundary keeps
// the old batch and its ORIGINAL provenance as stale until replacement. Identical
// observations never reset sequence ordering. After Invalidate, Observe may
// reactivate the same boundary, but the old batch stays stale.
//
// Lifetime/producer tokens must never be reused; revisions and context generations
// must advance under their authority. Arbitrary rollback/reinstallation through
// Observe is not guarded by an unbounded history of retired boundaries.
func (s *Store) Observe(b insight.Boundary) error {
	if err := validateBoundary(b); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.documents[b.Source.DocumentID]
	if !ok {
		if len(s.documents) >= s.maxDocuments {
			return ErrLimit
		}
		answer := insight.Diagnostics{Boundary: b, State: insight.Pending}
		weight := boundaryWeight(b) + answerWeight(answer)
		if s.retainedBytes+weight > MaxRetainedBytes {
			return ErrLimit
		}
		s.version++
		s.documents[b.Source.DocumentID] = &entry{
			boundary: cloneBoundary(b), active: true,
			answer: insight.Diagnostics{Boundary: cloneBoundary(b), State: insight.Pending},
			weight: weight, changed: s.version,
		}
		s.retainedBytes += weight
		return nil
	}
	if !equalBoundary(e.boundary, b) {
		answer := e.answer
		if answer.ID == "" {
			answer = insight.Diagnostics{Boundary: b, State: insight.Pending}
		}
		weight := boundaryWeight(b) + answerWeight(answer)
		if s.retainedBytes-e.weight+weight > MaxRetainedBytes {
			return ErrLimit
		}
		s.retainedBytes += weight - e.weight
		e.weight = weight
		s.version++
		e.changed = s.version
		e.boundary = cloneBoundary(b)
		e.sequence = 0
		if e.answer.ID == "" {
			e.answer = insight.Diagnostics{Boundary: cloneBoundary(b), State: insight.Pending}
		} else {
			e.answer.State = insight.Stale
			e.answer.Detail = "source, context or producer boundary changed"
		}
	}
	e.active = true
	return nil
}

// Publish atomically accepts a complete batch or returns an error. Rejection
// never replaces prior diagnostics with an empty or truncated set. Capacity
// rejection marks the retained view limited, keeps its original provenance, and
// consumes the sequence so an older batch cannot undo the limit observation.
func (s *Store) Publish(p insight.DiagnosticPublication) (insight.Diagnostics, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.documents[p.Boundary.Source.DocumentID]
	if !ok || !e.active || !equalBoundary(e.boundary, p.Boundary) {
		return insight.Diagnostics{}, ErrBoundary
	}
	if p.Sequence == 0 || p.Sequence <= e.sequence {
		return cloneAnswer(e.answer), ErrSequence
	}
	if p.WireVersion <= 0 || (p.ReportedVersion != nil && *p.ReportedVersion != p.WireVersion) {
		return cloneAnswer(e.answer), ErrVersion
	}
	err := validatePublication(p, s.maxDiagnostics-s.diagnosticCount+len(e.answer.Diagnostics))
	if err == nil && s.retainedBytes-e.weight+boundaryWeight(e.boundary)+publicationWeight(p) > MaxRetainedBytes {
		err = ErrLimit
	}
	if err != nil {
		if errors.Is(err, ErrLimit) {
			e.sequence = p.Sequence
			e.answer.State = insight.Limited
			e.answer.Limited = true
			e.answer.Detail = err.Error()
			s.version++
			e.changed = s.version
		}
		return cloneAnswer(e.answer), err
	}
	answer := insight.Diagnostics{
		ID: rand.Text(), Boundary: cloneBoundary(p.Boundary), Sequence: p.Sequence,
		WireVersion: p.WireVersion, Binding: "unversioned", State: insight.Provisional,
		Detail: p.Detail, Diagnostics: append([]insight.LSPDiagnostic{}, p.Diagnostics...), Limited: p.Limited,
	}
	if p.ReportedVersion != nil {
		v := *p.ReportedVersion
		answer.ReportedVersion = &v
		answer.Binding = "exact-version"
		if len(p.Boundary.Context.UnknownInputs) == 0 {
			answer.State = insight.Current
		}
	} else if p.Arrival {
		answer.Binding = "arrival"
	}
	if !hasError(p.Diagnostics) && !p.Limited {
		s.unblameLocked(p.Boundary.Source.Path)
	}
	if p.Limited {
		answer.State = insight.Limited
	}
	for i := range answer.Diagnostics {
		if answer.Diagnostics[i].Severity == 0 {
			answer.Diagnostics[i].Severity = insight.DiagError
		}
	}
	if sameFacts(e.answer, answer) {
		// Servers publish the same result again for the same version (gopls
		// does after its analysis pass). The facts did not change, so the batch
		// keeps its identity: open readers stay open and rows do not flash.
		e.sequence, e.publishedAt = p.Sequence, time.Now()
		return cloneAnswer(e.answer), nil
	}
	s.diagnosticCount += len(answer.Diagnostics) - len(e.answer.Diagnostics)
	e.answer, e.sequence, e.publishedAt = answer, p.Sequence, time.Now()
	weight := boundaryWeight(e.boundary) + answerWeight(answer)
	s.retainedBytes += weight - e.weight
	e.weight = weight
	s.version++
	e.changed = s.version
	return cloneAnswer(answer), nil
}

// Invalidate fences publications until the coordinator next calls Observe.
// Failure/blocked reasons retain all old facts as stale, not as a clean result.
// Repeated retirement of an inactive boundary preserves its first stale reason.
func (s *Store) Invalidate(documentID, reason string) error {
	_, err := s.Retire(documentID, reason)
	return err
}

// Retire invalidates one entry and returns the exact answer it revoked.
// The ID can travel with the source change without copying the report.
func (s *Store) Retire(documentID, reason string) (string, error) {
	if err := boundedString(reason, MaxReasonBytes); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.documents[documentID]
	if !ok {
		return "", ErrBoundary
	}
	if invalidateEntry(e, reason) {
		s.version++
		e.changed = s.version
		return e.answer.ID, nil
	}
	return "", nil
}

func invalidateEntry(e *entry, reason string) bool {
	if !e.active {
		return false
	}
	e.active = false
	e.answer.State, e.answer.Detail = insight.Stale, reason
	return true
}

// InvalidateSource is the bounded identity-only canonical mutation path. It
// never exports or copies the retained diagnostic payload.
func (s *Store) InvalidateSource(source insight.Source) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.documents[source.DocumentID]
	if e == nil || e.boundary.Source == source {
		return false
	}
	changed := invalidateEntry(e, "Canonical source changed.")
	if changed {
		s.version++
		e.changed = s.version
	}
	return changed
}

// InvalidateAll conservatively retires tracked context. It preserves original
// provenance and warnings, and does no result-sized allocation.
func (s *Store) InvalidateAll(reason string) bool {
	if len(reason) > MaxReasonBytes || !utf8.ValidString(reason) {
		reason = "Diagnostic context invalidated; the producer reason exceeded its bounded status field."
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invalidateLocked(func(insight.Boundary) bool { return true }, reason, nil)
}

// invalidateLocked stamps every retired entry with one new store version.
func (s *Store) invalidateLocked(match func(insight.Boundary) bool, reason string, problem func(string)) bool {
	next := s.version + 1
	changed := false
	for _, e := range s.documents {
		if match(e.boundary) && invalidateEntry(e, reason) {
			e.changed = next
			changed = true
			if problem != nil && len(e.answer.Diagnostics) != 0 {
				problem(e.boundary.Source.Path)
			}
		}
	}
	if changed {
		s.version = next
	}
	return changed
}

// InvalidateMatching retires only entries whose boundary matches. It lets a
// coordinator invalidate one producer's facts without touching facts that a
// different authority owns.
func (s *Store) InvalidateMatching(match func(insight.Boundary) bool, reason string) bool {
	return s.RetireMatching(match, reason, nil)
}

// RetireMatching invalidates the matching entries and calls problem for every
// newly retired answer with findings. The callbacks must not call the store.
func (s *Store) RetireMatching(match func(insight.Boundary) bool, reason string, problem func(string)) bool {
	if len(reason) > MaxReasonBytes || !utf8.ValidString(reason) {
		reason = "Diagnostic context invalidated; the producer reason exceeded its bounded status field."
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invalidateLocked(match, reason, problem)
}

// RemoveMatching deletes entries whose boundary matches and releases their
// capacity. Use it only when the producer that owns the facts retires them,
// for example when a project check stops or an open document replaces the
// project view of the same file. It returns the number of removed entries.
func (s *Store) RemoveMatching(match func(insight.Boundary) bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for id, e := range s.documents {
		if !match(e.boundary) {
			continue
		}
		s.diagnosticCount -= len(e.answer.Diagnostics)
		s.retainedBytes -= e.weight
		delete(s.documents, id)
		removed++
	}
	if removed > 0 {
		s.version++
	}
	return removed
}

func boundaryWeight(b insight.Boundary) int {
	n := 256 + len(b.Source.WorkspaceGeneration) + len(b.Source.DocumentID) + len(b.Source.Path) + len(b.Source.Lifetime) +
		len(b.Context.ID) + len(b.Context.Root) + len(b.Producer.InstanceID) + len(b.Producer.Provider) + len(b.Producer.ToolIdentity)
	for _, v := range b.Context.UnknownInputs {
		n += 16 + len(v)
	}
	return n
}

func publicationWeight(p insight.DiagnosticPublication) int {
	n := 512 + MaxReasonBytes + boundaryWeight(p.Boundary) + max(0, len(p.Detail)-MaxReasonBytes)
	for _, d := range p.Diagnostics {
		n += 96 + len(d.Message) + len(d.Source) + len(d.Code)
	}
	return n
}

func answerWeight(a insight.Diagnostics) int {
	return publicationWeight(insight.DiagnosticPublication{Boundary: a.Boundary, Detail: a.Detail, Diagnostics: a.Diagnostics})
}

// Header is the identity and change stamp of one retained entry. It carries
// no diagnostic payload, so a reader can find changed entries cheaply.
type Header struct {
	DocumentID, Path, ContextID string
	State                       insight.State
	// Answered is false while the entry waits for its first answer.
	Answered bool
	// Bound is an answer tied to an exact document version or to the
	// producer's report of a file that no editor holds.
	Bound   bool
	Limited bool
	// Problems is the number of diagnostics in the answer.
	Problems int
	Changed  uint64
}

// Headers appends one header per retained entry to buf, in no fixed order.
func (s *Store) Headers(buf []Header) []Header {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for id, e := range s.documents {
		buf = append(buf, e.header(id))
	}
	return buf
}

// CurrentDocument reports whether a usable answer exists for this document and launch.
func (s *Store) CurrentDocument(id, key string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e := s.documents[id]
	return e != nil && usableAnswer(e) && e.answer.Boundary.Context.ID == key
}

// usableAnswer is an answer that settles its file: a report that only arrived
// after a send, without a version, is not confirmation and leaves the file
// to be checked (and counted as checked) by a confirmed report.
func usableAnswer(e *entry) bool {
	return e.answer.ID != "" && !e.answer.Limited && e.answer.State != insight.Stale && e.answer.State != insight.Limited &&
		e.answer.Binding != "arrival"
}

// CountCurrent returns current file counts for the supplied path-to-launch inventory
// and coverage filter. The filter must not call the store.
// It reads provenance only; it never exports diagnostic payloads.
func (s *Store) CountCurrent(owners map[string]string, covers func(insight.Boundary) bool) (uint64, map[string]int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	counts := make(map[string]int)
	seen := make(map[string]bool, len(s.documents))
	for _, e := range s.documents {
		b := e.answer.Boundary
		if usableAnswer(e) && b.Context.ID != "" && owners[b.Source.Path] == b.Context.ID && !seen[b.Source.Path] && covers(b) {
			seen[b.Source.Path] = true
			counts[b.Context.ID]++
		}
	}
	return s.version, counts
}

// StaleProblemPaths lists reported problems that no longer describe current
// input for this producer. It does not copy diagnostic payloads or clean files.
func (s *Store) StaleProblemPaths(key string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var paths []string
	for _, e := range s.documents {
		a := &e.answer
		if a.State == insight.Stale && a.Boundary.Context.ID == key && len(a.Diagnostics) > 0 {
			paths = append(paths, a.Boundary.Source.Path)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

// SnapshotPath reads the preferred retained answer for path without exporting
// every document. Paths are presentation keys; document identity remains the
// primary key. When several entries name one path, Prefer chooses.
func (s *Store) SnapshotPath(path string) (insight.Diagnostics, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best *entry
	for id, e := range s.documents {
		if e.answer.Boundary.Source.Path == path && (best == nil || Prefer(e.header(id), best.header(best.answer.Boundary.Source.DocumentID))) {
			best = e
		}
	}
	if best == nil {
		return insight.Diagnostics{}, false
	}
	return cloneAnswer(best.answer), true
}

func (e *entry) header(id string) Header {
	return Header{DocumentID: id, Path: e.answer.Boundary.Source.Path, ContextID: e.answer.Boundary.Context.ID,
		State: e.answer.State, Answered: e.answer.ID != "",
		Bound:   (e.answer.Binding == "exact-version" && e.answer.HasExactSource()) || e.answer.FromProjectCheck(),
		Limited: e.answer.Limited || e.answer.State == insight.Limited, Problems: len(e.answer.Diagnostics), Changed: e.changed}
}

// Prefer reports whether a should represent its path instead of b: an
// answer before none, a result that is not stale before a stale one, then
// the most recent change. Every reader uses this one rule, so the Problems
// panel, agents and the editor see the same result for a file.
func Prefer(a, b Header) bool {
	if a.Answered != b.Answered {
		return a.Answered
	}
	if aStale, bStale := a.State == insight.Stale, b.State == insight.Stale; aStale != bStale {
		return !aStale
	}
	if a.Changed != b.Changed {
		return a.Changed > b.Changed
	}
	return a.DocumentID < b.DocumentID
}

// Snapshot returns the diagnostics stored for one document.
func (s *Store) Snapshot(documentID string) (insight.Diagnostics, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.documents[documentID]
	if !ok {
		return insight.Diagnostics{}, false
	}
	return cloneAnswer(e.answer), true
}

// All returns detached snapshots ordered by document ID, including pending and
// stale entries. It does not compute unqualified project diagnostic totals.
func (s *Store) All() []insight.Diagnostics {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]insight.Diagnostics, 0, len(s.documents))
	for _, e := range s.documents {
		out = append(out, cloneAnswer(e.answer))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Boundary.Source.DocumentID < out[j].Boundary.Source.DocumentID
	})
	return out
}

func cloneBoundary(b insight.Boundary) insight.Boundary {
	b.Context.UnknownInputs = slices.Clone(b.Context.UnknownInputs)
	return b
}

func cloneAnswer(a insight.Diagnostics) insight.Diagnostics {
	a.Boundary = cloneBoundary(a.Boundary)
	a.Diagnostics = slices.Clone(a.Diagnostics)
	if a.ReportedVersion != nil {
		v := *a.ReportedVersion
		a.ReportedVersion = &v
	}
	return a
}

// sameFacts reports whether b states exactly what a states. Batch identity and
// sequence are not facts.
func sameFacts(a, b insight.Diagnostics) bool {
	return a.ID != "" && equalBoundary(a.Boundary, b.Boundary) && a.WireVersion == b.WireVersion &&
		(a.ReportedVersion == nil) == (b.ReportedVersion == nil) &&
		(a.ReportedVersion == nil || *a.ReportedVersion == *b.ReportedVersion) &&
		a.Binding == b.Binding && a.State == b.State && a.Detail == b.Detail && a.Limited == b.Limited &&
		slices.Equal(a.Diagnostics, b.Diagnostics)
}

func equalBoundary(a, b insight.Boundary) bool {
	return a.Source == b.Source && a.Producer == b.Producer &&
		a.Context.ID == b.Context.ID && a.Context.Root == b.Context.Root &&
		a.Context.Generation == b.Context.Generation &&
		slices.Equal(a.Context.UnknownInputs, b.Context.UnknownInputs)
}

func boundedString(v string, limit int) error {
	if len(v) > limit {
		return ErrLimit
	}
	if !utf8.ValidString(v) {
		return fmt.Errorf("%w: invalid UTF-8", ErrInvalid)
	}
	return nil
}

func validateBoundary(b insight.Boundary) error {
	if b.Source.Revision == 0 || b.Context.Generation == 0 ||
		(b.Source.Kind != "canonical" && b.Source.Kind != "disk") {
		return fmt.Errorf("%w: source kind or generation", ErrInvalid)
	}
	for _, v := range []string{b.Source.WorkspaceGeneration, b.Source.DocumentID, b.Source.Path,
		b.Source.Lifetime, b.Context.ID, b.Context.Root, b.Producer.InstanceID,
		b.Producer.Provider, b.Producer.ToolIdentity} {
		if v == "" {
			return fmt.Errorf("%w: empty boundary identity", ErrInvalid)
		}
		if err := boundedString(v, MaxIdentityBytes); err != nil {
			return err
		}
	}
	if len(b.Context.UnknownInputs) > MaxUnknownInputs {
		return ErrLimit
	}
	for _, v := range b.Context.UnknownInputs {
		if err := boundedString(v, MaxIdentityBytes); err != nil {
			return err
		}
	}
	return nil
}

func validatePublication(p insight.DiagnosticPublication, available int) error {
	if len(p.Diagnostics) > available {
		return ErrLimit
	}
	if err := boundedString(p.Detail, MaxTextBytes); err != nil {
		return err
	}
	for _, d := range p.Diagnostics {
		if d.Severity < 0 || d.Severity > insight.DiagHint ||
			d.Line < 0 || d.Col < 0 || d.EndLine < d.Line || d.EndCol < 0 ||
			(d.EndLine == d.Line && d.EndCol < d.Col) {
			return fmt.Errorf("%w: severity or range", ErrInvalid)
		}
		for _, v := range []struct {
			text  string
			limit int
		}{{d.Message, MaxTextBytes}, {d.Source, MaxIdentityBytes}, {d.Code, MaxIdentityBytes}} {
			if err := boundedString(v.text, v.limit); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasError(diagnostics []insight.LSPDiagnostic) bool {
	for _, d := range diagnostics {
		if d.Severity == insight.DiagError {
			return true
		}
	}
	return false
}
