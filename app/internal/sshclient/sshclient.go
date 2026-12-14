// Package sshclient opens remote core sessions over verified system SSH.
package sshclient

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/internal/buildinfo"
)

// Dialer authenticates every new session with system SSH. A missing or
// mismatched remote core gets a matching install instead of a session.
func Dialer(options corewire.SSHOptions) func(context.Context, string) (*coreclient.Client, error) {
	ssh := Carrier(options)
	return func(ctx context.Context, clientID string) (*coreclient.Client, error) {
		client, err := coreclient.Dial(ctx, ssh, clientID)
		if err != nil {
			var fault *coreprotocol.Fault
			if errors.As(err, &fault) && fault.Code == "build_mismatch" || strings.Contains(err.Error(), "CRUDE_REMOTE_CORE_MISSING:") {
				return nil, prepareRemoteInstall(ctx, options, err)
			}
			return nil, fmt.Errorf("SSH core session failed: %w", err)
		}
		return client, nil
	}
}

// Carrier starts the remote core's stdio relay through system SSH.
func Carrier(options corewire.SSHOptions) coreclient.Dialer {
	return func(ctx context.Context) (corewire.Conn, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Handshake cancellation closes the mux and joins SSH. The handshake
		// context must not own the established process after Dial returns.
		conn, err := corewire.DialSSHBuild(context.Background(), options, buildinfo.DataDirName, buildinfo.ProtocolBuild)
		if err != nil {
			return nil, err
		}
		return corewire.NewMux(conn, corewire.CarrierSSH, true), nil
	}
}
