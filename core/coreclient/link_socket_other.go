//go:build !js

package coreclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"strings"

	"github.com/coder/websocket"

	"crude/core/remotelink"
)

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
