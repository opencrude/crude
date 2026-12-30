package worktree

import (
	"context"
	"time"
)

// FormatVersion is the version of the execution records that Open reads.
const FormatVersion = 2

type Mode string

const (
	Auto     Mode = "auto"
	Shared   Mode = "shared"
	Isolated Mode = "worktree"
)

type Owner struct {
	AgentID string `json:"agent_id"`
	RunID   string `json:"run_id"`
}

// Document is accepted shared text, not a private shell draft. Deleted files
// have Exists=false; Revision must be supplied even for accepted deletion.
type Document struct {
	// DiskHash is the last accepted save baseline, not the dirty tab text.
	// It distinguishes a later generator write from a preexisting dirty tab.
	DiskHash [32]byte `json:"-"`
	Revision uint64   `json:"revision"`
	Exists   bool     `json:"exists"`
	Data     []byte   `json:"data,omitempty"`
	Mode     uint32   `json:"mode,omitempty"`
}

type File struct {
	Type             string `json:"type"`
	Mode             uint32 `json:"mode"`
	Hash             string `json:"hash"`
	Data             []byte `json:"data"`
	DocumentRevision uint64 `json:"document_revision,omitempty"`
}

type Options struct {
	MaxFiles     int
	MaxBytes     int64
	MaxFileBytes int64
}

type Request struct {
	Owner Owner
	// Investigation is set only by the planning session. These checkouts are
	// never ordinary execution targets or integration sources.
	Investigation Investigation
	// SourceContextID selects exact current checkout bytes, without logical document overlays.
	SourceContextID string
	Mode            Mode
	BaseCommit      string
	// Independent selects isolation for Auto; caller owns task classification.
	Independent bool
	Documents   map[string]Document
	// IncludeIgnored names files and folders that Git ignores and that the
	// checkout needs too. No patterns and no setup scripts.
	IncludeIgnored []string
}

type Investigation struct {
	SessionID string `json:"session_id"`
	Cycle     string `json:"cycle"`
}

type Context struct {
	Version         int            `json:"version"`
	ID              string         `json:"id"`
	SourceContextID string         `json:"source_context_id,omitempty"`
	LogicalRoot     string         `json:"logical_root"`
	Root            string         `json:"root"`
	CommonGitDir    string         `json:"common_git_dir,omitempty"`
	Mode            Mode           `json:"mode"`
	Reason          string         `json:"reason"`
	BaseCommit      string         `json:"base_commit,omitempty"`
	Owner           Owner          `json:"owner"`
	Investigation   *Investigation `json:"investigation,omitempty"`
	// Automatic discard never re-reviews later bytes under the same decision.
	InvestigationDiscardDigest  string            `json:"investigation_discard_digest,omitempty"`
	InvestigationDiscardBlocked bool              `json:"investigation_discard_blocked,omitempty"`
	CreatedAt                   time.Time         `json:"created_at"`
	Baseline                    map[string]File   `json:"baseline"`
	BaselineDigest              string            `json:"baseline_digest,omitempty"`
	DocumentRevisions           map[string]uint64 `json:"document_revisions,omitempty"`
	Pins                        []Owner           `json:"pins"`
	Kept                        bool              `json:"kept"`
	Ready                       bool              `json:"ready"`
	Removed                     bool              `json:"removed"`
	Integration                 *Receipt          `json:"integration,omitempty"`
	IntegratedSource            string            `json:"integrated_source,omitempty"`
	ArchivedResult              map[string]File   `json:"archived_result,omitempty"`
	ArchiveCommit               string            `json:"archive_commit,omitempty"`
	// StorageBytes is inventory telemetry, not persisted snapshot content.
	StorageBytes int64 `json:"storage_bytes,omitempty"`
}

// CleanupOptions makes discarding an unwanted result an explicit parent decision.
// Digest is the discard_digest returned by ReviewDiscard, rechecked before effects.
type CleanupOptions struct {
	Discard bool   `json:"discard,omitempty"`
	Digest  string `json:"digest,omitempty"`
	// InvestigationAutomatic uses the one durable, reviewed disposition of
	// a closed cycle. It is never caller input.
	InvestigationAutomatic bool `json:"-"`
	// Check is the workspace owner's final retained-use check under the shared
	// mutation lease, before locking artifact state. It is never caller input.
	Check func(context.Context) error `json:"-"`
}

type Change struct {
	Path   string `json:"path"`
	Before *File  `json:"before,omitempty"`
	After  *File  `json:"after,omitempty"`
}

type PlanDelta struct {
	ContextID      string   `json:"context_id"`
	Owner          Owner    `json:"owner"`
	Digest         string   `json:"digest"`
	SourceDigest   string   `json:"source_digest,omitempty"`
	BaselineDigest string   `json:"baseline_digest,omitempty"`
	Changes        []Change `json:"changes"`
	DiscardDigest  string   `json:"discard_digest,omitempty"`
	IgnoredPaths   []string `json:"ignored_paths,omitempty"`
	HeadCommit     string   `json:"head_commit,omitempty"`
	// Replace has the paths whose worktree version wins over a newer project
	// file. Regenerate has generated files that changed on both sides: the
	// project keeps its version until the generator runs again. Links has
	// changed symbolic links, which are never applied.
	Replace    []string `json:"replace,omitempty"`
	Regenerate []string `json:"regenerate,omitempty"`
	Links      []string `json:"links,omitempty"`
}

// Receipt is evidence supplied by the existing integration owner, not a claim
// that publishing a receipt itself applies files or makes cleanup safe.
type Receipt struct {
	PlanDigest       string `json:"plan_digest"`
	OperationID      string `json:"operation_id"`
	SafetySnapshotID string `json:"safety_snapshot_id"`
}
