package shellport

import (
	"context"

	"crude/core/coreprotocol"
)

// RemoteAccessAdmin is an optional application-host service, not workspace
// authority. Calls perform I/O and must run off the shell's Update goroutine.
// The core must independently enforce local-host authority for every operation.
type RemoteAccessAdmin interface {
	RemoteCertificates(context.Context) (coreprotocol.RemoteCertificates, error)
	RemoteAccess(context.Context) (coreprotocol.RemoteAccessView, error)
	// WatchRemoteAccess returns the view once its revision differs from the
	// given one. It waits without a time limit until ctx ends.
	WatchRemoteAccess(context.Context, uint64) (coreprotocol.RemoteAccessView, error)
	OpenRemotePairing(context.Context) (coreprotocol.RemotePairing, error)
	CloseRemotePairing(context.Context) error
	DecideRemotePairing(ctx context.Context, requestID string, accept bool) error
	RevokeRemoteDevice(context.Context, string) error
}

// InlinePairingAdmin can show and release a session-owned pairing window.
// Explicit Settings actions retain their independent lifetime.
type InlinePairingAdmin interface {
	RemoteAccessAdmin
	ShowRemotePairing(context.Context) (coreprotocol.RemoteAccessView, error)
	HideRemotePairing(context.Context) error
}

// LocalHostAuthority reports immutable negotiated admission provenance, never a
// guess from the chosen transport, a loopback tunnel or a backend label.
type LocalHostAuthority interface{ LocalHost() bool }
