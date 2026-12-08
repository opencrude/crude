package insight

import "slices"

const (
	// Stale means the published insight no longer matches its source.
	Stale State = "stale"
	// Blocked means the insight waits for input that it does not have.
	Blocked State = "blocked"
)

// InsightSource identifies an immutable source, not just equal text or a path.
// Kind is canonical or disk. Lifetime fences close/reopen and disk leases.
type Source struct {
	WorkspaceGeneration string
	DocumentID          string
	Path                string
	Lifetime            string
	Revision            uint64
	Kind                string
}

// InsightContext qualifies an answer; ID/generation are supplied by the context
// owner, not inferred from syntax. UnknownInputs must remain visible to readers.
// An empty UnknownInputs list alone is not evidence of complete build context.
type Context struct {
	ID            string
	Root          string
	Generation    uint64
	UnknownInputs []string
}

// InsightProducer identifies an actual instance, not merely a provider name.
type Producer struct {
	InstanceID   string
	Provider     string
	ToolIdentity string
}

// InsightBoundary is an authoritative coordinator's immutable observation.
// Possession of these caller-supplied fields is not proof of authenticity.
type Boundary struct {
	Source   Source
	Context  Context
	Producer Producer
}

// Equal reports whether both boundaries name the same source, producer and
// context, including the exact list of inputs the context does not know.
func (b Boundary) Equal(other Boundary) bool {
	return b.Source == other.Source && b.Producer == other.Producer &&
		b.Context.ID == other.Context.ID && b.Context.Root == other.Context.Root &&
		b.Context.Generation == other.Context.Generation &&
		slices.Equal(b.Context.UnknownInputs, other.Context.UnknownInputs)
}

// InsightDiagnosticPublication describes a published batch in the producer's
// UTF-16 coordinate space. WireVersion is the source's synchronized LSP version;
// a nil ReportedVersion is unverified, never an exact version match.
type DiagnosticPublication struct {
	Boundary        Boundary
	Sequence        uint64
	WireVersion     int
	ReportedVersion *int
	Diagnostics     []LSPDiagnostic
	Limited         bool
	Detail          string
	// Arrival records the version the client had sent when an unversioned
	// report arrived. The ranges must fit that text, but arrival is not
	// confirmation that the server checked it.
	Arrival bool
	// WorkspacePull marks reports delivered by the active workspace request,
	// not by an unsolicited notification.
	WorkspacePull bool
}

// InsightDiagnostics is a detached retained batch. ID is an opaque publication
// identity shared by consumers, never a permission token. Empty ID means no
// batch was observed; only a nonempty ID can represent an observed empty batch.
// Binding is exact-version, arrival (see DiagnosticPublication.Arrival) or
// unversioned. Even current, exact-version empty results do not establish
// project cleanliness or complete context.
type Diagnostics struct {
	ID              string
	Boundary        Boundary
	Sequence        uint64
	WireVersion     int
	ReportedVersion *int
	Binding         string
	State           State
	Detail          string
	Diagnostics     []LSPDiagnostic
	Limited         bool
	// Freshness is set by the manager when it hands the result to a
	// reader. The fact store does not retain it.
	Freshness Freshness
	// Setup is set by the manager like Freshness: every error says that the
	// server cannot find a header or module, in a file that Crude never saw
	// clean or changed. The likely cause is the server's project setup, for
	// example missing build flags, not the code. Such a result is listed but
	// not counted.
	Setup bool
	// Outside is set by the manager like Freshness: the file is outside the
	// workspace, for example a library file that Go to Definition opened.
	// Its editor shows the result while the file is open. Problems, counts
	// and agents leave it out: it is not a problem of this project.
	Outside bool
}

// Counted reports whether a result contributes to severity totals. A
// superseded or unverified report is not a confirmed finding, and a file
// outside the workspace is not part of the project.
func (d Diagnostics) Counted() bool {
	return d.State != Stale && !d.Freshness.Superseded() && d.Freshness != FreshUnverified && !d.Setup && !d.Outside
}

// Freshness tells a reader whether a retained result describes the file as it
// is now. The language-server manager decides it; readers do not guess it from
// the state, binding or age of a batch.
type Freshness string

const (
	// FreshCurrent describes the current text, or the file on disk for a
	// file that no editor holds.
	FreshCurrent Freshness = "current"
	// FreshRechecking is an older result while its server checks the file
	// again. A newer result replaces it without user action.
	FreshRechecking Freshness = "rechecking"
	// FreshUnverified cannot be tied to the current text, for example a
	// report without a document version. It is not known to be old.
	FreshUnverified Freshness = "unverified"
	// FreshOutOfDate is an older result that nothing will check again
	// until the user refreshes or restarts the server.
	FreshOutOfDate Freshness = "out_of_date"
)

// Superseded reports that a result is known to describe an older input.
func (f Freshness) Superseded() bool { return f == FreshRechecking || f == FreshOutOfDate }

// Settled reports a result that is not known to be superseded. Unverified
// results still need independent confirmation before they justify edits.
func (f Freshness) Settled() bool { return f == FreshCurrent || f == FreshUnverified }

// DiagnosticCursor names a position in a path-keyed diagnostic log.
type DiagnosticCursor struct {
	Log      string
	Revision uint64
}

// DiagnosticChanges lists the files whose results changed after a cursor.
// Reset means the reader replaces every retained result with Changed.
type DiagnosticChanges struct {
	Cursor  DiagnosticCursor
	Reset   bool
	Changed map[string]Diagnostics
	Removed []string
}

// Insight source kinds. A canonical source is an editor document at an exact
// revision. A disk source is a file that no editor has open; a project check
// reported it from the file on disk.
const (
	SourceCanonical = "canonical"
	SourceDisk      = "disk"
)

// FromProjectCheck reports a current batch for a file that is not open. A
// project-scoped language server reported it without a document version, so
// it is bound to the producer's view of the project, not to an exact text.
func (d Diagnostics) FromProjectCheck() bool {
	return d.ID != "" && d.Boundary.Source.Kind == SourceDisk && d.ReportedVersion == nil &&
		d.Binding != "arrival" && (d.State == Current || d.State == Provisional) && !d.Limited
}

// HasExactSource describes source association, not semantic correctness or
// complete build context. Consumers must still match their actual source owner.
func (d Diagnostics) HasExactSource() bool {
	return d.ID != "" && d.VersionBound() && (d.State == Current || d.State == Provisional) && !d.Limited
}

// VersionBound reports a result tied to one sent document version: the
// server named it, or the report arrived after it was sent (Arrival).
func (d Diagnostics) VersionBound() bool {
	switch d.Binding {
	case "exact-version":
		return d.WireVersion > 0 && d.ReportedVersion != nil && *d.ReportedVersion == d.WireVersion
	case "arrival":
		return d.WireVersion > 0 && d.ReportedVersion == nil
	}
	return false
}

// CloneDiagnostics returns a copy with detached slices and version pointer.
func CloneDiagnostics(d Diagnostics) Diagnostics {
	d.Boundary.Context.UnknownInputs = slices.Clone(d.Boundary.Context.UnknownInputs)
	d.Diagnostics = slices.Clone(d.Diagnostics)
	if d.ReportedVersion != nil {
		v := *d.ReportedVersion
		d.ReportedVersion = &v
	}
	return d
}

// WorkingSetEvidence is a small, source-only turn brief. An omitted row is
// not a closed file. An unavailable brief does not mean the workspace is empty.
type WorkingSetEvidence struct {
	Available bool              `json:"available"`
	Open      []WorkingDocument `json:"open_named_documents"`
	Omitted   int               `json:"omitted,omitempty"`
}

type WorkingDocument struct {
	Path     string `json:"path"`
	Revision uint64 `json:"revision"`
	Dirty    bool   `json:"dirty,omitempty"`
}

// WorkingTreeEvidence is the repository's uncommitted state, read from the
// workspace's Git owner. Available is false when the read failed; it does not
// mean the tree is clean. A workspace without a repository has no evidence.
type WorkingTreeEvidence struct {
	Available bool                `json:"available"`
	Branch    string              `json:"branch,omitempty"`
	Changes   []WorkingTreeChange `json:"changes,omitempty"`
}

// WorkingTreeChange is one repository-relative path and its state, such as
// "modified" or "staged added". A path with staged and unstaged edits appears
// once for each.
type WorkingTreeChange struct {
	Path  string `json:"path"`
	State string `json:"state"`
}
