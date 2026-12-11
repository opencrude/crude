package provider

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"

	"crude/internal/providersim"
)

// mountTestWire exposes an existing wire at a gateway base URL. The wrapper
// can observe the original request or answer an operation the wire lacks.
// Requests passed to next use paths relative to the simulator's account base.
func mountTestWire(t *testing.T, base string, wrap func(http.Handler) http.Handler) string {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(wrap(providersim.Relay(t, httputil.NewSingleHostReverseProxy(u))))
	t.Cleanup(server.Close)
	return server.URL
}
