package shellport

import (
	"context"
	"time"

	"crude/core/remoteconn"
)

// RemoteManager is client-owned, not a service on the selected core. All methods
// may do I/O and must run off the shell's Update goroutine. Credentials never
// appear in snapshots or results.
type RemoteManager interface {
	Snapshot(context.Context) (remoteconn.Snapshot, error)
	Save(context.Context, RemoteConnectionDraft) (RemoteStatus, error)
	Test(context.Context, remoteconn.Connection) (RemoteStatus, error)
	Remove(context.Context, string) error
	Attach(context.Context, string, string) (Workspace, error)
	RecordUse(context.Context, string, string) error
	// Pair starts to pair a web connection with its core. It returns when
	// both screens show the emoji; the pairing then waits for Finish.
	Pair(context.Context, RemoteConnectionDraft) (RemotePairing, error)
}

// RemoteConnectionDraft is a connection the person entered. Pin is the core
// fingerprint from the #pair= part of a web address, empty when they typed
// the address without it.
type RemoteConnectionDraft struct {
	Connection        remoteconn.Connection
	Pin               string
	AllowFileFallback bool
}

// RemotePairing is a pairing that waits for the person to compare emoji.
// The core's owner compares the same emoji on the host. Finish with match
// false, or Cancel, ends the pairing on both sides.
type RemotePairing interface {
	HostFingerprint() string
	Emoji() []string
	EmojiNames() []string
	// Finish reports the person's answer and, on a match, waits for the
	// owner, tests the paired connection and saves it.
	Finish(ctx context.Context, match bool) (RemoteStatus, error)
	Cancel()
}

func (RemoteConnectionDraft) String() string     { return "[remote connection draft]" }
func (v RemoteConnectionDraft) GoString() string { return v.String() }

type RemoteStatus struct {
	State       string // connected, reconnecting, offline, needs install
	Carrier     string
	RTT         time.Duration
	Notice      string
	CoreBuildID string
	CoreVersion string // reported by the attached core, empty when unknown
	// CoreStartedAt is the attached core process start; zero when unknown.
	CoreStartedAt time.Time
}

// BackendLink projects the attached SDK session without network work on Update.
type BackendLink interface{ BackendStatus() RemoteStatus }

// SSHConfigHostSource offers literal aliases from this client's SSH config.
// System ssh remains authoritative for Include, Match and ProxyJump at dial.
type SSHConfigHostSource interface {
	SSHConfigHosts(context.Context) ([]string, error)
}

// RemoteInstallOffer is an immutable, destination-specific consent challenge.
// Merely receiving an offer performs no installation. The shell must obtain
// explicit approval and fence the exact form and request before calling it.
type RemoteInstallOffer interface {
	error
	RemoteInstallSummary() string
	InstallRemote(context.Context) error
}
