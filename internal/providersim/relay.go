package providersim

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httputil"
	"testing"
)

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
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	t.Cleanup(transport.CloseIdleConnections)
	proxy.Transport = transport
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
