package remote

import (
	"context"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.InlinePairingAdmin = (*Workspace)(nil)

func (w *Workspace) LocalHost() bool {
	client, _ := w.conn()
	return client != nil && client.LocalHost()
}

// adminCall runs one host operation with the workspace's lifetime. bounded
// adds the ordinary call timeout; a watch waits until its caller cancels.
func adminCall[T any](ctx context.Context, w *Workspace, bounded bool, call func(*coreclient.Client, context.Context) (T, error)) (T, error) {
	var zero T
	client, _ := w.conn()
	if client == nil {
		return zero, errDisconnected
	}
	ctx, cancel := context.WithCancel(ctx)
	if bounded {
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
	}
	defer cancel()
	stop := context.AfterFunc(w.ctx, cancel)
	defer stop()
	return call(client, ctx)
}

// RemoteCertificates lists host-local HTTPS identities on demand.
func (w *Workspace) RemoteCertificates(ctx context.Context) (coreprotocol.RemoteCertificates, error) {
	return adminCall(ctx, w, true, (*coreclient.Client).RemoteCertificates)
}

// RemoteAccess reads the core's remote access view.
func (w *Workspace) RemoteAccess(ctx context.Context) (coreprotocol.RemoteAccessView, error) {
	return adminCall(ctx, w, true, (*coreclient.Client).RemoteAccess)
}

// WatchRemoteAccess returns the view once its revision differs from
// revision.
func (w *Workspace) WatchRemoteAccess(ctx context.Context, revision uint64) (coreprotocol.RemoteAccessView, error) {
	return adminCall(ctx, w, false, func(c *coreclient.Client, ctx context.Context) (coreprotocol.RemoteAccessView, error) {
		return c.WatchRemoteAccess(ctx, revision)
	})
}

// ShowRemotePairing shows this shell's inline pairing window.
func (w *Workspace) ShowRemotePairing(ctx context.Context) (coreprotocol.RemoteAccessView, error) {
	return adminCall(ctx, w, true, (*coreclient.Client).ShowRemotePairing)
}

// HideRemotePairing releases the inline window if this shell opened it.
func (w *Workspace) HideRemotePairing(ctx context.Context) error {
	_, err := adminCall(ctx, w, true, func(c *coreclient.Client, ctx context.Context) (struct{}, error) {
		return struct{}{}, c.HideRemotePairing(ctx)
	})
	return err
}

// OpenRemotePairing opens the pairing window for one new device.
func (w *Workspace) OpenRemotePairing(ctx context.Context) (coreprotocol.RemotePairing, error) {
	return adminCall(ctx, w, true, (*coreclient.Client).OpenRemotePairing)
}

// CloseRemotePairing closes the pairing window.
func (w *Workspace) CloseRemotePairing(ctx context.Context) error {
	_, err := adminCall(ctx, w, true, func(c *coreclient.Client, ctx context.Context) (struct{}, error) {
		return struct{}{}, c.CloseRemotePairing(ctx)
	})
	return err
}

// DecideRemotePairing accepts or refuses one pairing request.
func (w *Workspace) DecideRemotePairing(ctx context.Context, id string, accept bool) error {
	_, err := adminCall(ctx, w, true, func(c *coreclient.Client, ctx context.Context) (struct{}, error) {
		return struct{}{}, c.DecideRemotePairing(ctx, id, accept)
	})
	return err
}

// RevokeRemoteDevice removes one paired device.
func (w *Workspace) RevokeRemoteDevice(ctx context.Context, id string) error {
	_, err := adminCall(ctx, w, true, func(c *coreclient.Client, ctx context.Context) (struct{}, error) {
		return struct{}{}, c.RevokeRemoteDevice(ctx, id)
	})
	return err
}
