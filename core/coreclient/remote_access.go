package coreclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/coder/websocket"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/core/remotelink"
)

// LinkPath is the WebSocket path of device links below a core's address.
const LinkPath = "/link"

// LinkSocketURL turns a core's http or https address into its link socket.
// A plain http address is refused unless its host is a loopback address:
// remote links are reached only through HTTPS.
func LinkSocketURL(address string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Host == "" || u.User != nil || u.Opaque != "" {
		return "", errors.New("enter the core's address, for example https://host.example.ts.net")
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		if !loopbackHost(u.Hostname()) {
			return "", errors.New("use the core's https address; plain http works only on this computer")
		}
		u.Scheme = "ws"
	default:
		return "", errors.New("enter an http or https address")
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + LinkPath
	u.RawQuery, u.Fragment = "", ""
	return u.String(), nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// DialLink opens an end-to-end link to the core at address. A device that is
// not paired sets config.Pair and asks the core owner to admit it.
func DialLink(ctx context.Context, address string, config remotelink.ClientConfig) (*remotelink.Link, remotelink.ClientResult, error) {
	socket, err := LinkSocketURL(address)
	if err != nil {
		return nil, remotelink.ClientResult{}, err
	}
	pin := config.CoreFingerprint
	if !config.Core.IsZero() {
		pin = config.Core.Fingerprint()
	}
	conn, err := dialWebSocket(ctx, socket, pin)
	if err != nil {
		return nil, remotelink.ClientResult{}, err
	}
	return remotelink.Connect(ctx, remotelink.WebSocket(conn), config)
}

// Try system trust first. Only a failed TLS handshake (before sending HTTP)
// can supply a self-signed leaf. Trust exactly that leaf on this dial, not a
// CA, and only if the pinned link identity signed its key. TLS still checks
// the server name and validity. Do not follow redirects with this trust.
func dialWebSocket(ctx context.Context, socket, pin string) (*websocket.Conn, error) {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	opts := &websocket.DialOptions{HTTPClient: client}
	conn, _, err := websocket.Dial(ctx, socket, opts)
	failure, ok := errors.AsType[*tls.CertificateVerificationError](err)
	if !ok || len(failure.UnverifiedCertificates) != 1 || !strings.HasPrefix(socket, "wss://") {
		return conn, err
	}
	leaf := failure.UnverifiedCertificates[0]
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok || !remotelink.BoundCertificate(leaf, pin) {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	tr := transport.Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	client.Transport = tr
	defer tr.CloseIdleConnections()
	conn, _, err = websocket.Dial(ctx, socket, opts)
	return conn, err
}

// LinkCarrier dials a paired core: each carrier is a new link to the core
// pinned by fingerprint, so a session resumes over it after a network change.
func LinkCarrier(address string, identity *remotelink.Identity, fingerprint string) Dialer {
	return func(ctx context.Context) (corewire.Conn, error) {
		link, _, err := DialLink(ctx, address, remotelink.ClientConfig{Identity: identity, CoreFingerprint: fingerprint})
		if err != nil {
			return nil, err
		}
		return corewire.NewMux(link, corewire.CarrierWeb, true), nil
	}
}

// RemoteCertificates lists public certificate metadata on the local host.
func (c *Client) RemoteCertificates(ctx context.Context) (coreprotocol.RemoteCertificates, error) {
	var out coreprotocol.RemoteCertificates
	err := c.Call(ctx, "", coreprotocol.RemoteCertificatesRead, &coreprotocol.Empty{}, &out)
	return out, err
}

// RemoteAccess reads the core's remote access view: the web endpoint,
// the pairing window and the paired devices. These host operations do not
// require an attached workspace. The core enforces local-host authority: a
// paired device cannot administer admission.
func (c *Client) RemoteAccess(ctx context.Context) (coreprotocol.RemoteAccessView, error) {
	var out coreprotocol.RemoteAccessView
	err := c.Call(ctx, "", coreprotocol.RemoteAccessRead, &coreprotocol.Empty{}, &out)
	return out, err
}

// WatchRemoteAccess returns the view once its revision differs from revision.
func (c *Client) WatchRemoteAccess(ctx context.Context, revision uint64) (coreprotocol.RemoteAccessView, error) {
	var out coreprotocol.RemoteAccessView
	err := c.Call(ctx, "", coreprotocol.RemoteAccessWatch, &coreprotocol.RemoteAccessWatchRequest{Revision: revision}, &out)
	return out, err
}

// ShowRemotePairing shows the host's pairing link for this sidebar session.
func (c *Client) ShowRemotePairing(ctx context.Context) (coreprotocol.RemoteAccessView, error) {
	var out coreprotocol.RemoteAccessView
	err := c.Call(ctx, "", coreprotocol.RemotePairingShow, &coreprotocol.Empty{}, &out)
	return out, err
}

// HideRemotePairing releases only a window this sidebar started.
func (c *Client) HideRemotePairing(ctx context.Context) error {
	return c.Call(ctx, "", coreprotocol.RemotePairingHide, &coreprotocol.Empty{}, nil)
}

// OpenRemotePairing opens the pairing window for one new device.
func (c *Client) OpenRemotePairing(ctx context.Context) (coreprotocol.RemotePairing, error) {
	var out coreprotocol.RemotePairing
	err := c.Call(ctx, "", coreprotocol.RemotePairingOpen, &coreprotocol.Empty{}, &out)
	return out, err
}

// CloseRemotePairing closes the pairing window and refuses its request.
func (c *Client) CloseRemotePairing(ctx context.Context) error {
	var out coreprotocol.Empty
	return c.Call(ctx, "", coreprotocol.RemotePairingClose, &coreprotocol.Empty{}, &out)
}

// DecideRemotePairing accepts or refuses the pairing request id, after
// the owner compares the emoji on both screens.
func (c *Client) DecideRemotePairing(ctx context.Context, id string, accept bool) error {
	var out coreprotocol.Empty
	return c.Call(ctx, "", coreprotocol.RemotePairingDecide, &coreprotocol.RemotePairingDecision{RequestID: id, Accept: accept}, &out)
}

// RevokeRemoteDevice removes the paired device id and ends its links.
func (c *Client) RevokeRemoteDevice(ctx context.Context, id string) error {
	var out coreprotocol.Empty
	return c.Call(ctx, "", coreprotocol.RemoteDeviceRevoke, &coreprotocol.RemoteRevokeRequest{DeviceID: id}, &out)
}
