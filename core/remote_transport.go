package core

import (
	"context"
	"errors"
	"strings"
	"time"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/core/internal/rpccall"
	"crude/core/remoteaccess"
	"crude/core/remotelink"
	"crude/internal/network"
)

// linkHandshakeTimeout bounds a device link's handshake. A pairing waits for
// two people, so it may take most of the owner's pairing window.
const linkHandshakeTimeout = 5 * time.Minute

func remotePreference(path []string) bool {
	if len(path) == 0 {
		return true
	}
	if !strings.EqualFold(path[0], "network") {
		return false
	}
	if len(path) == 1 {
		return true
	}
	switch strings.ToLower(path[1]) {
	case "remote_access_enabled", "remote_listen_address", "remote_public_url", "remote_certificate_id", "remote_certificate_file", "remote_key_file", "session_grace_seconds":
		return true
	}
	return false
}

// ConfigureRemoteAccess publishes committed application choices. The host owns
// the listener; this boundary serializes admission and revocation.
func (r *Runtime) ConfigureRemoteAccess(config coreprotocol.RemoteAccessConfig) error {
	r.remoteMu.Lock()
	defer r.remoteMu.Unlock()
	if r.remote == nil {
		return errors.New("remote admission is not installed")
	}
	if err := r.remote.Configure(config); err != nil {
		return err
	}
	r.mu.Lock()
	r.grace = r.remote.GracePeriod()
	var closeDevices []*Connection
	if !config.Enabled {
		for _, peer := range r.sessions {
			peer.mu.Lock()
			device := peer.principal.DeviceID != ""
			peer.mu.Unlock()
			if device {
				closeDevices = append(closeDevices, peer)
			}
		}
	}
	r.mu.Unlock()
	for _, peer := range closeDevices {
		peer.Close()
	}
	return nil
}

// SetRemoteAccess installs the host's single admission owner before serving.
// Configuration and device persistence remain with their existing owners.
func (r *Runtime) SetRemoteAccess(access *remoteaccess.Authority) error {
	if access == nil {
		return errors.New("remote admission owner is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || len(r.clients) != 0 {
		return errors.New("install remote admission before serving clients")
	}
	r.remote = access
	r.grace = access.GracePeriod()
	return nil
}

// ServeLink runs one device link: the end-to-end handshake, which pairs a new
// device or authenticates a paired one, then the session protocol over the
// link's sealed records. The link authenticates the device; the session
// handshake rechecks it under the revocation boundary.
func ServeLink(ctx context.Context, runtime *Runtime, carrier remotelink.Carrier) error {
	access := runtime.remote
	if access == nil {
		_ = carrier.Close()
		return errors.New("remote admission is not installed")
	}
	handshake, cancel := context.WithTimeout(ctx, linkHandshakeTimeout)
	link, device, err := remotelink.Accept(handshake, carrier, access.Identity(), access)
	cancel()
	if err != nil {
		return err
	}
	conn := corewire.NewMux(link, corewire.CarrierWeb, false)
	return ServeCarrier(ctx, runtime, conn, func(ctx context.Context, _ coreprotocol.Hello) (remoteaccess.Principal, error) {
		if err := access.CheckDevice(ctx, device.DeviceID); err != nil {
			return remoteaccess.Principal{}, err
		}
		return remoteaccess.Principal{DeviceID: device.DeviceID}, nil
	})
}

func (c *Connection) dispatchRemote(ctx context.Context, request coreprotocol.Request) (coreprotocol.Response, bool) {
	switch request.Method {
	case coreprotocol.RemoteCertificatesRead, coreprotocol.RemoteAccessRead, coreprotocol.RemoteAccessWatch, coreprotocol.RemotePairingShow, coreprotocol.RemotePairingHide, coreprotocol.RemotePairingOpen, coreprotocol.RemotePairingClose, coreprotocol.RemotePairingDecide, coreprotocol.RemoteDeviceRevoke:
	default:
		return coreprotocol.Response{}, false
	}
	service := c.runtime.remote
	if service == nil {
		return rpccall.Fault(request, "remote_unavailable", "remote access is not configured on this core"), true
	}
	c.mu.Lock()
	local := c.localHost
	c.mu.Unlock()
	if !local {
		return rpccall.Fault(request, "forbidden", "this operation requires an authenticated local host session"), true
	}
	var value coreprotocol.Value
	var err error
	switch request.Method {
	case coreprotocol.RemoteCertificatesRead:
		var out coreprotocol.RemoteCertificates
		out, err = service.Certificates(ctx)
		value = &out
	case coreprotocol.RemoteAccessRead:
		var out coreprotocol.RemoteAccessView
		out, err = service.View(ctx)
		value = &out
	case coreprotocol.RemoteAccessWatch:
		var in coreprotocol.RemoteAccessWatchRequest
		if err = rpccall.DecodeRequest(request, &in); err == nil {
			var out coreprotocol.RemoteAccessView
			out, err = service.Watch(ctx, in.Revision)
			value = &out
		}
	case coreprotocol.RemotePairingShow:
		var out coreprotocol.RemoteAccessView
		out, err = service.ShowPairing(ctx, c.Owner)
		value = &out
	case coreprotocol.RemotePairingHide:
		service.HidePairing(c.Owner)
		value = &coreprotocol.Empty{}
	case coreprotocol.RemotePairingOpen:
		var out coreprotocol.RemotePairing
		out, err = service.OpenPairing(ctx)
		value = &out
	case coreprotocol.RemotePairingClose:
		service.ClosePairing()
		value = &coreprotocol.Empty{}
	case coreprotocol.RemotePairingDecide:
		var in coreprotocol.RemotePairingDecision
		if err = rpccall.DecodeRequest(request, &in); err == nil {
			err = service.Decide(ctx, in.RequestID, in.Accept)
		}
		value = &coreprotocol.Empty{}
	case coreprotocol.RemoteDeviceRevoke:
		var in coreprotocol.RemoteRevokeRequest
		if err = rpccall.DecodeRequest(request, &in); err == nil {
			err = c.runtime.revokeDevice(ctx, in.DeviceID)
		}
		value = &coreprotocol.Empty{}
	}
	if err != nil {
		return rpccall.Fault(request, "remote_failed", err.Error()), true
	}
	// Read only for the authenticated host, outside the admission lock.
	if view, ok := value.(*coreprotocol.RemoteAccessView); ok {
		view.Interfaces = network.RemoteInterfaces()
	}
	return rpccall.RespondValue(request, value), true
}

// revokeDevice revokes a device and closes its sessions under the admission
// boundary, so that no handshake admits the device between the two steps.
func (r *Runtime) revokeDevice(ctx context.Context, id string) error {
	r.remoteMu.Lock()
	defer r.remoteMu.Unlock()
	if err := r.remote.Revoke(ctx, id); err != nil {
		return err
	}
	r.mu.Lock()
	var revoked []*Connection
	for _, peer := range r.sessions {
		peer.mu.Lock()
		matches := peer.principal.DeviceID == id
		peer.mu.Unlock()
		if matches {
			revoked = append(revoked, peer)
		}
	}
	r.mu.Unlock()
	for _, peer := range revoked {
		peer.Close()
	}
	return nil
}
