package shellport

import (
	"context"
	"errors"
	"time"

	"crude/core/remoteconn"
)

// RemoteManager is client-owned, not a service on the selected core. All methods
// may do I/O and must run off the shell's Update goroutine. Credentials never
// appear in snapshots or results.
type RemoteManager interface {
	Snapshot(context.Context) (remoteconn.Snapshot, error)
	// Test connects to the saved connection id and disconnects.
	Test(context.Context, string) (RemoteStatus, error)
	Remove(context.Context, string) error
	Attach(context.Context, string, string) (Workspace, error)
	RecordUse(context.Context, string, string) error
	// Pair starts to pair this device with the core at the draft's address.
	// It returns when both screens show the emoji; the pairing then waits
	// for Finish.
	Pair(context.Context, RemoteConnectionDraft) (RemotePairing, error)
	// Folders connects to the saved connection id for folder navigation on
	// its computer, without opening a workspace there.
	Folders(context.Context, string) (RemoteFolders, error)
}

// RemoteConnectionDraft is a connection the person entered. Pin is the core
// fingerprint from the #pair= part of the address, empty when they typed
// the address without it. Connection.ID names an unpaired saved connection
// to pair again, or a new one.
type RemoteConnectionDraft struct {
	Connection        remoteconn.Connection
	Pin               string
	AllowFileFallback bool
	// NameByAddress is true while nobody chose the name. The connection then
	// takes the name of the computer when it pairs.
	NameByAddress bool
}

// RemotePairing is a pairing that waits for the person to compare emoji.
// The core's owner compares the same emoji on the host. Finish with match
// false, or Cancel, ends the pairing on both sides.
type RemotePairing interface {
	Emoji() []string
	EmojiNames() []string
	// Finish reports the person's answer and, on a match, waits for the
	// owner, tests the paired connection and saves it.
	Finish(ctx context.Context, match bool) (RemoteStatus, error)
	Cancel()
}

// RemoteFolders browses folders on a remote computer before a workspace
// opens there. Close ends the connection; it opens nothing on the remote.
type RemoteFolders interface {
	Startup
	Close() error
}

// ErrRemoteIdentityStorage is why a pairing cannot start: the system
// keychain cannot hold the device identity, and the person has not allowed
// a private file. Nothing reached the host.
var ErrRemoteIdentityStorage = errors.New("the system keychain cannot save the device identity")

func (RemoteConnectionDraft) String() string     { return "[remote connection draft]" }
func (v RemoteConnectionDraft) GoString() string { return v.String() }

type RemoteStatus struct {
	State       string // connected, reconnecting, offline
	Carrier     string
	RTT         time.Duration
	Notice      string
	CoreBuildID string
	CoreVersion string // reported by the attached core, empty when unknown
	// Name is the name of the connection that a pairing saved, or else what the
	// computer of the core calls itself.
	Name string
	// CoreStartedAt is the attached core process start; zero when unknown.
	CoreStartedAt time.Time
}

// BackendLink projects the attached SDK session without network work on Update.
type BackendLink interface{ BackendStatus() RemoteStatus }
