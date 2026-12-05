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
}

// InsightDiagnostics is a detached retained batch. ID is an opaque publication
// identity shared by consumers, never a permission token. Empty ID means no
// batch was observed; only a nonempty ID can represent an observed empty batch.
// Binding is exact-version or unversioned. Even current, exact-version empty
// results do not establish project cleanliness or complete context.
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
		(d.State == Current || d.State == Provisional) && !d.Limited
}

// HasExactSource describes source association, not semantic correctness or
// complete build context. Consumers must still match their actual source owner.
func (d Diagnostics) HasExactSource() bool {
	return d.ID != "" && d.Binding == "exact-version" && d.WireVersion > 0 &&
		d.ReportedVersion != nil && *d.ReportedVersion == d.WireVersion &&
		(d.State == Current || d.State == Provisional) && !d.Limited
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
