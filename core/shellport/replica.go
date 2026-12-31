package shellport

import (
	"context"

	"crude/types/conversation"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/gitrepo"
)

// SettingsChangedMsg asks the shell to refresh presentation from installed
// settings; it carries no credentials or persistence authority.
type SettingsChangedMsg struct{}

// ErrandPolicyChangedMsg carries the newly installed settings generation.
type ErrandPolicyChangedMsg struct {
	Owner  Workspace
	Policy setting.ErrandPolicy
}

// PreferencesSaveProgressMsg says what a running settings save waits for,
// such as another settings operation that still holds the settings lane.
type PreferencesSaveProgressMsg struct {
	Owner  Workspace
	SaveID uint64
	Text   string
}

// GitSnapshotChangedMsg publishes an installed Git topic to shell projections.
// Its attachment token prevents a queued old workspace from changing the UI.
type GitSnapshotChangedMsg struct {
	Owner    Workspace
	Snapshot gitrepo.Snapshot
	// Stale reports that the topic read failed; keep the displayed snapshot.
	Stale bool
}

// BoardSnapshotFreshnessMsg changes the freshness of the Board's latest page.
type BoardSnapshotFreshnessMsg struct {
	Owner    Workspace
	Stale    bool
	Snapshot *workspace.BoardSnapshot
}

// ReplicaFailureMsg reports a queued mutation failure on its exact attachment.
type ReplicaFailureMsg struct {
	Owner     Workspace
	Operation string
	Error     string
	// Reloaded reports that the replica rejected an update and reloads the
	// core state by itself. Nothing is left for the user to do.
	Reloaded bool
}

// FolderEntry can promote this exact file attachment without replacing its live views.
type FolderEntry interface {
	FileOnly() bool
	OpenFolder(context.Context) error
}

// Connection owns one client attachment, not the retained core workspace.
// A replacement is prepared off the UI thread before the old one is detached.
type Connection interface {
	WorkspaceID() string
	AttachWorkspace(context.Context, string) (Workspace, error)
	Close() error
}

// ReplicaChangesMsg is posted into the shell's FIFO by a connected workspace.
// Its batch is opaque to the shell: only the workspace that posted it can
// apply it, on the shell's Update goroutine, which is the replica's sole owner.
type ReplicaChangesMsg struct {
	Owner Workspace
	Batch any
}

// ReplicaApplied is what a shell presents after a batch was installed. The
// reductions were decided once by the core; the shell never re-runs them.
// LSPDiagnosticsChangedMsg reports that a connected workspace mirrored newer
// diagnostics for Paths. The shell reads them with DiagnosticChanges.
type LSPDiagnosticsChangedMsg struct {
	Owner any
	Paths []string
}

type ReplicaApplied struct {
	// Attached lists root agents to surface as tabs after an attach or resync,
	// in creation order.
	Attached []string
	// Conversations carries immutable payloads of installed full snapshots.
	// A shell can prepare a new projection from these without re-exporting
	// and cloning every message on its Update goroutine.
	Conversations map[string]ConversationSeed
	// Initial permits the first attachment to select a root; subsequent roots
	// must not steal an independently selected editor or agent.
	Initial         bool
	SessionsChanged bool
	// RegistryChanged reports a new saved-session registry: the shell reads
	// it again for Previous agents and the Workspace Sessions page.
	RegistryChanged bool
	Reductions      []workspace.AgentReduction
	Notices         []workspace.AgentNotice
	// Follow are existing shell messages (terminal, status, history events)
	// to dispatch after the replica reflects the batch.
	Follow []any
}

// ConversationSeed is a detached, immutable full conversation publication.
// Order is nil when Messages already follow transcript order.
type ConversationSeed struct {
	Messages []conversation.Message
	Order    []string
}

// Replica is implemented by connected workspaces whose state is a replica of
// a core. Local workspaces reduce their own events and do not implement it.
type Replica interface {
	// StartReplica starts FIFO delivery after the shell has installed its sink.
	StartReplica()
	ApplyReplicaChanges(ReplicaChangesMsg) ReplicaApplied
}
