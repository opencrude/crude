package providersim

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httputil"
	"testing"

	"crude/internal/network"
)

type relayTransport struct{ http.RoundTripper }

// RoundTrip keeps each scripted exchange on its own connection. ReverseProxy
// clears Close before calling the transport, so set it on the outbound copy.
func (t relayTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	out := r.Clone(r.Context())
	out.Close = true
	return t.RoundTripper.RoundTrip(out)
}

// Relay serves proxy as one more HTTP hop in front of a simulator, such as a
// gateway that observes or rewrites traffic. It reads each complete request
// before it forwards it. With a streamed request body, the hop's server
// discards the unread body when the response starts; the transport's last
// read of that body then fails and closes the upstream connection, so the
// client gets a broken stream that the simulator never sent
// (golang/go#40747; ReverseProxy does not enable full duplex).
//
// Relay sets proxy.Transport to a transport that opens a new connection for
// each request and closes when t ends.
func Relay(t testing.TB, proxy *httputil.ReverseProxy) http.Handler {
	t.Helper()
	client := network.Application.Client(0)
	t.Cleanup(client.CloseIdleConnections)
	proxy.Transport = relayTransport{client.Transport}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			// An incomplete upload ends the exchange, as at the simulator.
			panic(http.ErrAbortHandler)
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		r.ContentLength = int64(len(raw))
		proxy.ServeHTTP(w, r)
	})
}
